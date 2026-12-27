// Package notifications tells apps that something happened.
//
// Whoever has news calls Broker.Publish, and never has to know who is listening. An
// app that is open hears of it over the live bus, and one that isn't gets a push from the
// worker.
package notifications

import (
	"context"
	"encoding/json"
	"fmt"

	"platrium/internal/infra/devicepush"
)

// Type names a kind of notification.
type Type string

// Notification is something to tell. Each type has a file of its own.
type Notification interface {
	Type() Type
	// Subject says what it is about. Of several with the same type and subject, only the
	// one with the highest version has to arrive.
	Subject() (id string, version int64)
	// Live says whether open apps are told over the live bus.
	Live() bool
}

// Pushable is a Notification that also reaches apps that aren't open.
type Pushable interface {
	Notification
	// Recipients lists the devices that a push has to reach now.
	Recipients(ctx context.Context, d *Devices) ([]Recipient, error)
	// Push is what one of their targets is sent, or nil for nothing.
	Push(r Recipient, to devicepush.Target) *devicepush.Push
	// Pushed is called with the devices that a push was sent to.
	Pushed(ctx context.Context, d *Devices, deviceIDs []string) error
}

// types makes an empty notification of every type, to read one into.
var types = map[Type]func() Notification{
	TypeDriveChanged:    func() Notification { return &DriveChanged{} },
	TypeStorageChanged:  func() Notification { return &StorageChanged{} },
	TypeAuditLogChanged: func() Notification { return &AuditLogChanged{} },
	TypeTest:            func() Notification { return &Test{} },
}

// Message is a notification on its way. It is also what the job push_notifications is
// given.
type Message struct {
	Type Type            `json:"type" help:"The kind of notification, such as DRIVE_CHANGED."`
	Data json.RawMessage `json:"data" help:"What that kind needs to know."`
}

func (Message) JobName() string { return "push_notifications" }

// Check returns why no such notification can be pushed.
func (m Message) Check() error {
	_, err := m.pushable()
	return err
}

func (m Message) pushable() (Pushable, error) {
	n, err := m.Unpack()
	if err != nil {
		return nil, err
	}
	p, ok := n.(Pushable)
	if !ok {
		return nil, fmt.Errorf("a notification of type %q is never pushed", m.Type)
	}
	return p, nil
}

// Pack makes a notification ready to be sent.
func Pack(n Notification) (Message, error) {
	data, err := json.Marshal(n)
	return Message{Type: n.Type(), Data: data}, err
}

// Unpack is the reverse of Pack.
func (m Message) Unpack() (Notification, error) {
	build, ok := types[m.Type]
	if !ok {
		return nil, fmt.Errorf("there is no notification of type %q", m.Type)
	}
	n := build()
	if err := json.Unmarshal(m.Data, n); err != nil {
		return nil, fmt.Errorf("a notification of type %s can't be read: %w", m.Type, err)
	}
	return n, nil
}

// Latest reads messages and leaves out those that a later one replaces.
func Latest(messages []Message) ([]Pushable, error) {
	var out []Pushable
	at := map[subject]int{}
	for _, m := range messages {
		n, err := m.pushable()
		if err != nil {
			return nil, err
		}
		id, version := n.Subject()
		key := subject{n.Type(), id}
		i, known := at[key]
		if !known {
			at[key] = len(out)
			out = append(out, n)
		} else if _, have := out[i].Subject(); version > have {
			out[i] = n
		}
	}
	return out, nil
}
