package worker

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/queue"
)

const (
	// messageLease is how long messages stay hidden after the last sign of life of
	// the worker that has them. It gives one three times in that period.
	messageLease = 30 * time.Second
	// The wait before a failed message comes back doubles from the first to the last.
	minRetry = time.Second
	maxRetry = time.Minute
)

// follow reads every registered queue that a job of this worker handles, until ctx
// is done. It looks which ones there are now and then, and as soon as this process
// registers one.
func (w *Worker) follow(ctx context.Context) {
	queues := w.jobs.queues
	if queues == nil {
		return
	}
	f := follower{w: w, queues: queues, reading: map[string]reading{}, ignored: map[string]bool{}}
	defer f.readers.Wait()
	ticker := time.NewTicker(w.check)
	defer ticker.Stop()
	for {
		changed := queues.Changed() // before looking, so that nothing is missed
		// If this fails, it goes on with the queues it knows.
		if err := f.look(ctx); err != nil && ctx.Err() == nil {
			log.Printf("worker: could not look for queues, trying again soon: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-changed:
		}
	}
}

type follower struct {
	w       *Worker
	queues  *queue.Controller
	readers sync.WaitGroup
	// reading has the queues that are read, by the ID of their row.
	reading map[string]reading
	// ignored has the queues that this worker said it can't read.
	ignored map[string]bool
}

type reading struct {
	as   queue.Registration
	stop context.CancelFunc
}

// look starts and stops readers, so that they match what is registered.
func (f *follower) look(ctx context.Context) error {
	list, err := f.queues.List(ctx)
	if err != nil {
		return err
	}
	registered := make(map[string]queue.Registration, len(list))
	own := map[string]bool{}
	for _, r := range list {
		registered[r.ID] = r.Registration
		if !r.External && r.Driver == f.queues.Own() {
			own[r.Name()] = true
		}
	}
	for id, r := range f.reading {
		if now, ok := registered[id]; !ok || !now.Equal(r.as) {
			log.Printf("worker: the queue %s was removed or changed", r.as.Name())
			r.stop()
			delete(f.reading, id)
		}
	}

	var failed []error
	for _, r := range list {
		if _, ok := f.reading[r.ID]; !ok && r.Job != "" {
			failed = append(failed, f.read(ctx, r))
		}
	}
	// Jobs have their queue before the first request, so that every worker reads it by
	// then. A new one is read after the look that this causes.
	for _, h := range f.w.jobs.handlers {
		if !h.timed && h.from == nil && !own[h.queue().Name()] {
			failed = append(failed, f.queues.Register(ctx, h.queue()))
		}
	}
	return errors.Join(failed...)
}

// read starts the readers of a queue.
func (f *follower) read(ctx context.Context, r queue.Registered) error {
	h, err := f.w.jobs.handler(r.Job)
	if err != nil || h.timed {
		// An engine of another version registered it, and its worker will read it.
		if !f.ignored[r.ID] {
			f.ignored[r.ID] = true
			log.Printf("worker: not reading the queue %s, because no job called %s reads one here", r.Name(), r.Job)
		}
		return nil
	}
	q, err := f.queues.Open(ctx, r.Registration)
	if err != nil {
		return err
	}
	receiving, stop := context.WithCancel(ctx)
	f.reading[r.ID] = reading{r.Registration, stop}
	for range h.limit {
		f.readers.Go(func() { reader{Worker: f.w, job: h, from: r.Registration, queue: q}.read(ctx, receiving) })
	}
	return nil
}

// reader works on the messages of one queue.
type reader struct {
	*Worker
	job   Handler
	from  queue.Registration
	queue queue.Queue
}

// read takes messages until receiving is done. What it has then is finished, unless
// ctx is done too.
func (r reader) read(ctx, receiving context.Context) {
	for receiving.Err() == nil {
		msgs, err := r.queue.Receive(receiving, r.job.batch, r.messageLease)
		if err != nil {
			if receiving.Err() != nil {
				return
			}
			log.Printf("worker: could not read the queue %s, trying again soon: %v", r.from.Name(), err)
			select {
			case <-receiving.Done():
			case <-time.After(r.minRetry):
			}
			continue
		}
		r.handle(ctx, msgs)
	}
}

// handle works on what arrived together, and either finishes it or has it come back.
func (r reader) handle(ctx context.Context, msgs []queue.Message) {
	// What was started gets a little time to finish when the worker stops.
	ctx, cancel := finishing(ctx, r.finish)
	defer cancel()

	msgs, args := r.sort(ctx, msgs)
	if len(msgs) == 0 {
		return
	}

	jobCtx, stop := context.WithCancel(ctx)
	hidden := make(chan struct{})
	go func() {
		defer close(hidden)
		ticker := time.NewTicker(r.messageLease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return
			case <-ticker.C:
				if err := r.queue.Hide(jobCtx, msgs, r.messageLease); err != nil && jobCtx.Err() == nil {
					log.Printf("worker: could not say that %s is still running: %v", r.job.name, err)
				}
			}
		}
	}()
	_, err := protect(jobCtx, r.job.name, func(ctx context.Context) (string, error) { return "", r.run(ctx, args) })
	stop()
	<-hidden

	if err != nil {
		r.putBack(ctx, msgs, err)
		return
	}
	r.done(ctx, msgs)
}

// run starts the job. One message can ask for more runs than the job wants at once.
func (r reader) run(ctx context.Context, args []Args) error {
	for len(args) > 0 {
		n := min(len(args), r.job.batch)
		var err error
		if r.job.runBatch != nil {
			err = r.job.runBatch(ctx, args[:n])
		} else {
			_, err = r.job.run(ctx, args[0])
		}
		if err != nil {
			return err
		}
		args = args[n:]
	}
	return nil
}

// sort returns the messages that can be read, with what they ask for.
func (r reader) sort(ctx context.Context, msgs []queue.Message) (readable []queue.Message, args []Args) {
	for _, m := range msgs {
		one := []queue.Message{m}
		a, err := r.args(ctx, m.Body)
		switch {
		case err == nil:
			readable, args = append(readable, m), append(args, a...)
		case r.from.External && errors.Is(err, apperr.ErrInvalid):
			log.Printf("worker: skipping a message in the queue %s that can't be read: %v", r.from.Name(), err)
			r.done(ctx, one)
		default:
			// We wrote it ourselves, or could read it later. Maybe a newer engine did, and
			// its worker gets the message next.
			r.putBack(ctx, one, err)
		}
	}
	return readable, args
}

// args reads what a message asks for.
func (r reader) args(ctx context.Context, body []byte) ([]Args, error) {
	if r.job.from != nil {
		return r.job.from.read(ctx, r.from.Owner, body)
	}
	a, err := r.job.parse(body)
	return []Args{a}, err
}

func (r reader) done(ctx context.Context, msgs []queue.Message) {
	// If this fails, the messages come back and are handled once more.
	if err := r.queue.Done(ctx, msgs); err != nil {
		log.Printf("worker: %s could not finish %d messages: %v", r.job.name, len(msgs), err)
	}
}

// putBack has messages come back after a while, a longer one after each attempt.
func (r reader) putBack(ctx context.Context, msgs []queue.Message, reason error) {
	attempt := 0
	for _, m := range msgs {
		attempt = max(attempt, m.Attempt)
	}
	wait := r.minRetry
	for i := 1; i < attempt && wait < maxRetry; i++ {
		wait *= 2
	}
	wait = min(wait, maxRetry)
	log.Printf("worker: %s failed for %d messages, trying again in %s: %v", r.job.name, len(msgs), wait, reason)
	if err := r.queue.Hide(ctx, msgs, wait); err != nil {
		log.Printf("worker: %s could not put %d messages back: %v", r.job.name, len(msgs), err)
	}
}

// finishing returns a context that ends that long after ctx does.
func finishing(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-out.Done():
		case <-time.After(d):
			cancel()
		}
	})
	return out, func() { stop(); cancel() }
}
