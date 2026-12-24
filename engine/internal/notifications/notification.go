// Package notifications tells apps that something happened.
//
// Whoever has news calls Broker.Publish, and never has to know who is listening. An
// app that is open hears of it over the live bus.
package notifications

import (
	"encoding/json"
	"fmt"
)

// Type names a kind of notification.
type Type string

// Notification is something to tell. Each type has a file of its own.
type Notification interface {
	Type() Type
	// Subject says what it is about. Of several with the same type and subject, only the
	// one with the highest version has to arrive.
	Subject() (id string, version int64)
}

// types makes an empty notification of every type, to read one into.
var types = map[Type]func() Notification{
	TypeDriveChanged: func() Notification { return &DriveChanged{} },
}

// Message is a notification on its way.
type Message struct {
	Type Type            `json:"type"`
	Data json.RawMessage `json:"data"`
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
