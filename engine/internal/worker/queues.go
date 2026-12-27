package worker

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/telemetry"
)

const (
	// messageLease is how long messages stay hidden after the last sign of life of
	// the worker that has them. It gives one three times in that period.
	messageLease = 30 * time.Second
	// The wait before a failed message comes back doubles from the first to the last.
	minRetry = time.Second
	maxRetry = time.Minute
)

// follow reads every registered queue that jobs of this worker handle, until ctx
// is done. It looks which ones there are now and then, and as soon as this process
// registers one.
func (w *Worker) follow(ctx context.Context) {
	queues := w.jobs.queues
	if queues == nil {
		return
	}
	f := follower{w: w, queues: queues, reading: map[string]reading{}, ignored: map[string]bool{}, lost: make(chan struct{}, 1)}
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
		case <-f.lost:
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
	// lost receives when the queue of a reader is gone.
	lost chan struct{}
}

type reading struct {
	as   queue.Registration
	stop context.CancelFunc
	// gone is set once somebody deleted the queue.
	gone *atomic.Bool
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
		} else if r.gone.Load() {
			log.Printf("worker: somebody deleted the queue %s, so it is made again", r.as.Name())
			r.stop()
			delete(f.reading, id) // opening it does that
		}
	}

	var failed []error
	for _, r := range list {
		if _, ok := f.reading[r.ID]; !ok && r.JobGroup != "" {
			failed = append(failed, f.read(ctx, r))
		}
	}
	// Groups have their queue before the first request, so that every worker reads it by
	// then. A new one is read after the look that this causes.
	for _, g := range f.w.jobs.groups {
		if g.reads() == nil && !own[g.queue().Name()] {
			failed = append(failed, f.queues.Register(ctx, g.queue()))
		}
	}
	return errors.Join(failed...)
}

// read starts the reader of a queue.
func (f *follower) read(ctx context.Context, r queue.Registered) error {
	g, known := f.w.jobs.group(r.JobGroup)
	own := r.Owner.Kind == GroupQueues
	if !own && (!known || g.reads() == nil) {
		// An engine of another version registered it, and its worker will read it.
		if !f.ignored[r.ID] {
			f.ignored[r.ID] = true
			log.Printf("worker: not reading the queue %s, because no job group called %s reads one here", r.Name(), r.JobGroup)
		}
		return nil
	}
	if !known {
		// The group was renamed or removed, or belongs to a newer version. Its messages
		// name their jobs, so those that are known here are done.
		g.Limit = 1
	}
	q, err := f.queues.Open(ctx, r.Registration)
	if err != nil {
		return err
	}
	receiving, stop := context.WithCancel(ctx)
	gone := new(atomic.Bool)
	lost := func() {
		gone.Store(true)
		select {
		case f.lost <- struct{}{}:
		default:
		}
	}
	f.reading[r.ID] = reading{r.Registration, stop, gone}
	rd := reader{Worker: f.w, lost: lost, from: r.Registration, queue: q, batch: g.batch(), room: make(chan struct{}, g.Limit), attempts: g.attempts()}
	if !own {
		rd.reads = &listed{*g.reads(), g}
	}
	f.readers.Go(func() { rd.read(ctx, receiving) })
	return nil
}

// reader works on the messages of one queue.
type reader struct {
	*Worker
	lost  func()
	from  queue.Registration
	queue queue.Queue
	batch int
	// reads is the job for all messages, in a queue whose messages don't name one.
	reads *listed
	// room has something in it for each run that goes on.
	room chan struct{}
	// attempts is how often a message is tried, or 0 for any number of times.
	attempts int
}

// batch is messages for one job that are done together.
type batch struct {
	job  listed
	msgs []queue.Message
	args []Args
	run  string // of a job that runs at set times, which has just one message
	// trace is that of the first message.
	trace string
}

// read takes messages whenever there is room for a run, until receiving is done. What
// it has then is finished, unless ctx is done too.
func (r reader) read(ctx, receiving context.Context) {
	var working sync.WaitGroup
	defer working.Wait()
	wait, said := r.minRetry, ""
	for {
		select {
		case <-receiving.Done():
			return
		case r.room <- struct{}{}:
		}
		msgs, err := r.queue.Receive(receiving, r.batch, r.messageLease, r.attempts)
		if err != nil {
			<-r.room
			if receiving.Err() != nil {
				return
			}
			if errors.Is(err, queue.ErrGone) {
				r.lost()
				return
			}
			if said != err.Error() { // such as that the keys don't work any more
				said = err.Error()
				log.Printf("worker: could not read the queue %s, trying again until it works: %s", r.from.Name(), said)
			}
			select {
			case <-receiving.Done():
			case <-time.After(wait):
			}
			wait = min(2*wait, maxRetry)
			continue
		}
		wait, said = r.minRetry, ""
		for _, m := range msgs {
			if m.Attempt == 1 && !m.Sent.IsZero() {
				telemetry.QueueWait.Since(ctx, m.Sent, r.from.Kind())
			}
		}
		room := true
		for _, b := range r.sort(ctx, msgs) {
			if !room {
				select {
				case r.room <- struct{}{}:
					room = true
				default:
					// Another worker may have room, or this one before long.
					if err := r.queue.Hide(ctx, b.msgs, 0); err != nil {
						log.Printf("worker: %s could not put %d messages back: %v", b.job.name, len(b.msgs), err)
					}
					continue
				}
			}
			work := r.begin(ctx, b)
			if work == nil {
				continue
			}
			room = false
			working.Go(func() {
				defer func() { <-r.room }()
				work()
			})
		}
		if room {
			<-r.room
		}
	}
}

// begin returns the work that a batch asks for, or nothing if there is none.
func (r reader) begin(ctx context.Context, b batch) func() {
	ctx = telemetry.Follow(ctx, b.trace)
	if b.run == "" {
		return func() { r.handle(ctx, b) }
	}
	ok, err := r.Worker.begin(ctx, b.job.name, b.run)
	if err != nil {
		r.putBack(ctx, b, err)
		return nil
	}
	// From here on the database knows about the run, and a second message would find it
	// taken. So how long it takes doesn't matter to the queue.
	r.done(ctx, b)
	if !ok {
		return nil
	}
	return func() { r.Worker.run(ctx, b.job, b.run, b.args[0]) }
}

// handle works on what arrived together, and either finishes it or has it come back.
func (r reader) handle(ctx context.Context, b batch) {
	// What was started gets a little time to finish when the worker stops.
	ctx, cancel := finishing(ctx, r.finish)
	defer cancel()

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
				if err := r.queue.Hide(jobCtx, b.msgs, r.messageLease); err != nil && jobCtx.Err() == nil {
					log.Printf("worker: could not say that %s is still running: %v", b.job.name, err)
				}
			}
		}
	}()
	_, err := protect(jobCtx, b.job.name, func(ctx context.Context) (string, error) { return "", b.do(ctx) })
	stop()
	<-hidden

	var later *Later
	switch {
	case errors.As(err, &later) && len(b.msgs) == len(b.args):
		r.putSomeBack(ctx, b, later)
	case err != nil:
		r.putBack(ctx, b, err)
	default:
		r.done(ctx, b)
	}
}

// putSomeBack finishes the messages that are done, and has the others come back.
func (r reader) putSomeBack(ctx context.Context, b batch, later *Later) {
	done := batch{job: b.job}
	after := map[time.Duration][]queue.Message{}
	for i, m := range b.msgs {
		if wait, failed := later.Which[i]; failed {
			after[wait] = append(after[wait], m)
		} else {
			done.msgs = append(done.msgs, m)
		}
	}
	if len(done.msgs) > 0 {
		r.done(ctx, done)
	}
	for wait, msgs := range after {
		r.hide(ctx, batch{job: b.job, msgs: msgs}, wait)
	}
}

// do starts the job. One message can ask for more runs than the job wants at once.
func (b batch) do(ctx context.Context) error {
	for args := range slices.Chunk(b.args, b.job.batch) {
		var err error
		if b.job.runBatch != nil {
			err = b.job.runBatch(ctx, args)
		} else {
			_, err = b.job.run(ctx, args[0])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sort puts the messages that can be read into batches, so that no job has to wait for
// another, or do its work again because another failed.
func (r reader) sort(ctx context.Context, msgs []queue.Message) []batch {
	var out []batch
	open := map[string]int{} // the batch of each job that still takes messages
	for _, m := range msgs {
		b, err := r.understand(ctx, m)
		switch {
		case err == nil && b.run != "":
			out = append(out, b)
		case err == nil:
			i, ok := open[b.job.name]
			if ok && len(out[i].args) < b.job.batch {
				out[i].msgs, out[i].args = append(out[i].msgs, m), append(out[i].args, b.args...)
				continue
			}
			open[b.job.name] = len(out)
			out = append(out, b)
		case r.from.External && errors.Is(err, apperr.ErrInvalid):
			log.Printf("worker: skipping a message in the queue %s that can't be read: %v", r.from.Name(), err)
			r.done(ctx, b)
		default:
			// We wrote it ourselves, or could read it later. Maybe a newer engine did, and
			// its worker gets the message next.
			r.putBack(ctx, b, err)
		}
	}
	return out
}

// understand reads what a message asks for. The batch has the message in any case.
func (r reader) understand(ctx context.Context, m queue.Message) (b batch, err error) {
	b.msgs = []queue.Message{m}
	if r.reads != nil {
		b.job = *r.reads
		b.args, err = b.job.from.read(ctx, r.from.Owner, m.Body)
		return b, err
	}
	asked, err := readMessage(m.Body)
	if err != nil {
		return b, err
	}
	if b.job, err = r.jobs.job(asked.Job); err != nil {
		b.job.name = asked.Job
		return b, err
	}
	args, err := b.job.parse(asked.Args)
	b.args, b.run, b.trace = []Args{args}, asked.Run, asked.Trace
	return b, err
}

func (r reader) done(ctx context.Context, b batch) {
	// If this fails, the messages come back and are handled once more.
	if err := r.queue.Done(ctx, b.msgs); err != nil {
		log.Printf("worker: %s could not finish %d messages: %v", b.job.name, len(b.msgs), err)
		return
	}
	telemetry.QueueMessages.Add(ctx, len(b.msgs), r.from.Kind(), "done")
}

// putBack has messages come back after a while, a longer one after each attempt.
func (r reader) putBack(ctx context.Context, b batch, reason error) {
	attempt := 0
	for _, m := range b.msgs {
		attempt = max(attempt, m.Attempt)
	}
	wait := r.minRetry
	for i := 1; i < attempt && wait < maxRetry; i++ {
		wait *= 2
	}
	wait = min(wait, maxRetry)
	log.Printf("worker: %s failed for %d messages of the queue %s, trying again in %s: %v", b.job.name, len(b.msgs), r.from.Name(), wait, reason)
	r.hide(ctx, b, wait)
}

// hide has messages come back after a while.
func (r reader) hide(ctx context.Context, b batch, wait time.Duration) {
	for _, m := range b.msgs {
		result := "again"
		if r.attempts > 0 && m.Attempt >= r.attempts {
			result = "given_up"
		}
		telemetry.QueueMessages.Add(ctx, 1, r.from.Kind(), result)
	}
	if err := r.queue.Hide(ctx, b.msgs, wait); err != nil {
		log.Printf("worker: %s could not put %d messages back: %v", b.job.name, len(b.msgs), err)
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
