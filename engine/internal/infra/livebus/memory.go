package livebus

import (
	"bytes"
	"context"
	"fmt"
	"sync"
)

type memoryDriver struct{}

// Shareable is false: no other process hears anything.
func (memoryDriver) Shareable() bool { return false }

func (memoryDriver) Check() []string { return nil }

func (memoryDriver) Open(context.Context) (Bus, error) { return NewMemory(), nil }

// Memory is a Bus within this process.
type Memory struct {
	mu        sync.Mutex
	listeners map[*Listener]context.Context
}

// NewMemory returns a Memory that nobody listens to.
func NewMemory() *Memory { return &Memory{listeners: map[*Listener]context.Context{}} }

// Publish implements Bus.
func (m *Memory) Publish(ctx context.Context, msg []byte) error {
	if len(msg) > MaxMessage {
		return fmt.Errorf("a live message has %d bytes, and may have %d", len(msg), MaxMessage)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for l, listening := range m.listeners {
		if listening.Err() == nil {
			l.Hear(bytes.Clone(msg))
		}
	}
	return ctx.Err()
}

// Listen implements Bus.
func (m *Memory) Listen(ctx context.Context, l Listener) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners[&l] = ctx
	context.AfterFunc(ctx, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.listeners, &l)
	})
	return nil
}
