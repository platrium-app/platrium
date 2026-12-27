package queue_test

import (
	"crypto/rand"
	"testing"

	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/connectors/redis/redistest"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/queue/queuetest"
)

// brokers opens every driver for queuetest.
var brokers = map[string]func(t *testing.T) queue.Broker{
	"memory": func(*testing.T) queue.Broker { return queue.NewMemory() },
	queue.Redis: func(t *testing.T) queue.Broker {
		c := queue.Config{Broker: queue.Redis, RedisURL: redistest.URL(t)}
		b, err := c.Backends(true).Drivers[queue.Redis].Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return apart{b, rand.Text()}
	},
	queue.SQS: func(t *testing.T) queue.Broker {
		b, err := queue.SQSDriver{Account: awstest.New(t).Account()}.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return b
	},
}

// apart gives the queues of a test names of their own, in a store that others use too.
type apart struct {
	queue.Broker
	prefix string
}

func (a apart) Queue(name string) queue.Queue { return a.Broker.Queue(a.prefix + name) }

func TestDrivers(t *testing.T) {
	for name := range queue.Drivers() {
		open := brokers[name]
		if open == nil {
			t.Errorf("the driver %s isn't tested: add it to brokers", name)
			continue
		}
		t.Run(name, func(t *testing.T) { queuetest.Run(t, open) })
	}
}
