package app

import (
	"context"
	"log"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"

	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/telemetry"
)

// lookEvery is how often a process looks at what belongs to the whole installation.
const lookEvery = time.Minute

// measureProcess reports about this process.
func (a *App) measureProcess() {
	one := func(value func() float64) func() []telemetry.Reading {
		return func() []telemetry.Reading { return []telemetry.Reading{{Value: value()}} }
	}
	telemetry.Goroutines.From(one(func() float64 { return runtimeValue("/sched/goroutines:goroutines") }))
	telemetry.Memory.From(one(func() float64 {
		return runtimeValue("/memory/classes/total:bytes") - runtimeValue("/memory/classes/heap/released:bytes")
	}))
	telemetry.CPU.From(one(func() float64 {
		return runtimeValue("/cpu/classes/total:cpu-seconds") - runtimeValue("/cpu/classes/idle:cpu-seconds")
	}))
	telemetry.Connections.From(func() []telemetry.Reading {
		used, idle, _ := a.DB.Connections()
		return []telemetry.Reading{{Value: float64(used), Values: []string{"used"}}, {Value: float64(idle), Values: []string{"idle"}}}
	})
	telemetry.MaxConns.From(one(func() float64 { _, _, limit := a.DB.Connections(); return float64(limit) }))
}

func runtimeValue(name string) float64 {
	s := []metrics.Sample{{Name: name}}
	metrics.Read(s)
	switch s[0].Value.Kind() {
	case metrics.KindUint64:
		return float64(s[0].Value.Uint64())
	case metrics.KindFloat64:
		return s[0].Value.Float64()
	}
	return 0
}

// installation is what was seen when somebody last looked at the whole installation. What
// couldn't be read is missing, so that nobody takes an old value for a new one.
type installation struct {
	queues, processing, oldest, jobs []telemetry.Reading
}

// MeasureInstallation reports what belongs to the whole installation until stop, such as
// how much waits in the queues. Every engine does that, and not a job: jobs need a queue
// themselves, so they stop when these values matter most.
func (a *App) MeasureInstallation() (stop func()) {
	if !telemetry.On() {
		return func() {}
	}
	var seen atomic.Pointer[installation]
	seen.Store(&installation{})
	telemetry.QueueDepth.From(func() []telemetry.Reading { return seen.Load().queues })
	telemetry.Processing.From(func() []telemetry.Reading { return seen.Load().processing })
	telemetry.OldestProcessing.From(func() []telemetry.Reading { return seen.Load().oldest })
	telemetry.JobAges.From(func() []telemetry.Reading { return seen.Load().jobs })

	ctx, cancel := context.WithCancel(context.Background())
	var looking sync.WaitGroup
	looking.Go(func() {
		ticker := time.NewTicker(lookEvery)
		defer ticker.Stop()
		said := false
		for {
			now, err := a.look(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil && !said {
				log.Printf("telemetry: could not look at the whole installation: %v", err)
			}
			said = err != nil
			seen.Store(now)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	return func() { cancel(); looking.Wait() }
}

func (a *App) look(ctx context.Context) (*installation, error) {
	ctx, cancel := context.WithTimeout(ctx, lookEvery/2)
	defer cancel()
	out := &installation{}
	var first error
	failed := func(err error) bool {
		if first == nil {
			first = err
		}
		return err != nil
	}

	if stats, err := a.Queues.Stats(ctx); !failed(err) || len(stats) > 0 {
		for kind, s := range stats {
			out.queues = append(out.queues,
				telemetry.Reading{Value: float64(s.Waiting), Values: []string{kind, "waiting"}},
				telemetry.Reading{Value: float64(s.Hidden), Values: []string{kind, "hidden"}})
		}
	}

	waiting := a.DB.FileVersion.Query().Where(fileversion.WaitsForNotNil())
	if n, err := waiting.Clone().Count(ctx); !failed(err) {
		out.processing = []telemetry.Reading{{Value: float64(n)}}
	}
	age := time.Duration(0)
	oldest, err := waiting.Order(ent.Asc(fileversion.FieldCreatedAt)).First(ctx)
	if err == nil {
		age = time.Since(oldest.CreatedAt)
	}
	if ent.IsNotFound(err) || !failed(err) {
		out.oldest = []telemetry.Reading{{Value: max(age, 0).Seconds()}}
	}

	if rows, err := a.DB.ScheduledJob.Query().All(ctx); !failed(err) {
		for _, r := range rows {
			if r.FinishedAt == nil {
				continue
			}
			outcome := "ok"
			if r.Error != nil {
				outcome = "error"
			}
			out.jobs = append(out.jobs, telemetry.Reading{Value: max(time.Since(*r.FinishedAt), 0).Seconds(), Values: []string{r.ID, outcome}})
		}
	}
	return out, first
}
