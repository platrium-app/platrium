package livebus_test

import (
	"testing"

	"platrium/internal/infra/livebus"
	"platrium/internal/infra/livebus/livebustest"
)

// buses opens every driver for livebustest.
var buses = map[string]func(t *testing.T) (a, b livebus.Bus){
	"memory": func(*testing.T) (livebus.Bus, livebus.Bus) {
		m := livebus.NewMemory()
		return m, m
	},
}

func TestDrivers(t *testing.T) {
	for name := range livebus.Drivers() {
		open := buses[name]
		if open == nil {
			t.Errorf("the driver %s isn't tested: add it to buses", name)
			continue
		}
		t.Run(name, func(t *testing.T) { livebustest.Run(t, open) })
	}
}
