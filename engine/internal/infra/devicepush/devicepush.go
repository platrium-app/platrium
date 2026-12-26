// Package devicepush reaches devices whose app isn't open, through the services of those who
// make the devices.
//
// A driver talks to one such service, and several can be used at once. What to send is
// said in terms of what it should do. Only the driver knows how its service words that.
package devicepush

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"platrium/internal/framework/driver"
)

// Transport is the service that a token belongs to.
type Transport string

const (
	APNS Transport = "APNS" // Apple's
	FCM  Transport = "FCM"  // Google's
)

// Purpose says what on a device a token reaches.
type Purpose string

const (
	App Purpose = "APP"
	// FileProvider is the part of Apple's system that shows our files in Finder and Files.
	FileProvider Purpose = "FILE_PROVIDER"
)

// Target is something on a device that can be reached.
type Target struct {
	Transport Transport
	Purpose   Purpose
	Token     string
	// Domain is what the device calls the account there. Only a FileProvider has one.
	Domain string
}

// Kind is what a push makes a device do.
type Kind int

const (
	// Wake has the target look for changes, unseen by the user.
	Wake Kind = iota
	// Show shows the title and the body.
	Show
)

// Push is something to send.
type Push struct {
	Kind        Kind
	Title, Body string
	// Data is for the app. Whoever runs the service can read it.
	Data map[string]string
	// Replaces is the same for pushes of which a device only needs the latest. At most
	// 64 bytes.
	Replaces string
}

// ErrGone means that a token doesn't work any more and never will again.
var ErrGone = errors.New("devicepush: the token is no longer valid")

// Sender is what a driver opens.
type Sender interface {
	// Transports says which tokens it can send to.
	Transports() []Transport
	// Send returns once the service took the push. That doesn't say that it arrives.
	// After ErrGone the token should be forgotten.
	Send(ctx context.Context, to Target, p Push) error
}

// Config chooses how devices are reached.
type Config struct {
	Drivers []string `env:"DEVICEPUSH_DRIVERS" help:"How to reach apps that aren't open: apns, fcm or both, with a comma between them. Without it no push notifications are sent."`

	APNs APNsConfig
	FCM  FCMConfig
}

var drivers = driver.Registry[Config, Sender]{
	"apns": func(c Config) driver.Driver[Sender] { return apnsDriver{c.APNs} },
	"fcm":  func(c Config) driver.Driver[Sender] { return fcmDriver{c.FCM} },
}

func (c Config) names() []string {
	var names []string
	for _, n := range c.Drivers {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	return names
}

// Enabled says whether anything can be sent.
func (c Config) Enabled() bool { return len(c.names()) > 0 }

// Check returns what is wrong with the settings of the chosen drivers.
func (c Config) Check() []string {
	var problems []string
	for _, n := range c.names() {
		if drivers[n] == nil {
			problems = append(problems, fmt.Sprintf("DEVICEPUSH_DRIVERS=%s isn't known. Use apns, fcm or both.", n))
		}
		problems = append(problems, drivers.Check(n, c)...)
	}
	return problems
}

// Open opens the chosen drivers as one Sender, which is nil if there are none.
func Open(ctx context.Context, c Config) (Sender, error) {
	all := router{}
	for _, n := range c.names() {
		build, ok := drivers[n]
		if !ok {
			return nil, fmt.Errorf("unknown push driver: %q", n)
		}
		s, err := build(c).Open(ctx)
		if err != nil {
			return nil, fmt.Errorf("push driver %s: %w", n, err)
		}
		for _, t := range s.Transports() {
			if all[t] != nil {
				return nil, fmt.Errorf("two push drivers send to %s", t)
			}
			all[t] = s
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	return all, nil
}

// router picks the driver for a target.
type router map[Transport]Sender

func (r router) Transports() []Transport {
	var out []Transport
	for t := range r {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

func (r router) Send(ctx context.Context, to Target, p Push) error {
	s := r[to.Transport]
	if s == nil {
		return fmt.Errorf("no push driver sends to %s", to.Transport)
	}
	return s.Send(ctx, to, p)
}
