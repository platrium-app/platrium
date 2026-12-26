package queue_test

import (
	"testing"

	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/queue/queuetest"
)

// brokers opens every driver for queuetest.
var brokers = map[string]func(t *testing.T) queue.Broker{
	"memory": func(*testing.T) queue.Broker { return queue.NewMemory() },
	queue.SQS: func(t *testing.T) queue.Broker {
		b, err := queue.SQSDriver{Account: awstest.New(t).Account()}.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return b
	},
}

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
