package worker

import (
	"context"
	"log"
	"time"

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

// StreamJob is a job that messages of a queue start, not a time.
type StreamJob interface {
	// JobName is the name of the job, with the rules of Args.JobName.
	JobName() string
	// Handle works on messages that arrived together. After an error all of them come
	// back later, so it must be safe to handle a message again, and to handle it twice
	// at once. A message that can never be handled should be logged, and is no error.
	Handle(ctx context.Context, msgs []queue.Message) error
}

// Stream starts a job for the messages of a queue.
type Stream struct {
	job    StreamJob
	source queue.Source
	batch  int
}

// OnMessages runs a job whenever a queue has messages, with up to batch of them.
//
// It takes what is there and doesn't wait for more. While one batch is worked on,
// the next one collects.
func OnMessages(source queue.Source, batch int, job StreamJob) Stream {
	return Stream{job: job, source: source, batch: batch}
}

// Name is the name of the job.
func (s Stream) Name() string { return s.job.JobName() }

// read works on the messages of one queue until ctx is done.
func (w *Worker) read(ctx context.Context, s Stream) {
	for ctx.Err() == nil {
		msgs, err := s.source.Receive(ctx, s.batch, w.messageLease)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("worker: %s could not read its queue, trying again soon: %v", s.Name(), err)
			select {
			case <-ctx.Done():
			case <-time.After(w.minRetry):
			}
			continue
		}
		w.handle(ctx, s, msgs)
	}
}

// handle works on one batch, and either finishes it or has it come back.
func (w *Worker) handle(ctx context.Context, s Stream, msgs []queue.Message) {
	// What was started gets a little time to finish when the worker stops.
	ctx, cancel := finishing(ctx)
	defer cancel()

	jobCtx, stop := context.WithCancel(ctx)
	hidden := make(chan struct{})
	go func() {
		defer close(hidden)
		ticker := time.NewTicker(w.messageLease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-jobCtx.Done():
				return
			case <-ticker.C:
				if err := s.source.Hide(jobCtx, msgs, w.messageLease); err != nil && jobCtx.Err() == nil {
					log.Printf("worker: could not say that %s is still running: %v", s.Name(), err)
				}
			}
		}
	}()
	_, err := protect(jobCtx, s.Name(), func(ctx context.Context) (string, error) { return "", s.job.Handle(ctx, msgs) })
	stop()
	<-hidden

	if err == nil {
		// If this fails, the messages come back and are handled once more.
		if err := s.source.Done(ctx, msgs); err != nil {
			log.Printf("worker: %s could not finish %d messages: %v", s.Name(), len(msgs), err)
		}
		return
	}
	attempt := 0
	for _, m := range msgs {
		attempt = max(attempt, m.Attempt)
	}
	wait := w.minRetry
	for i := 1; i < attempt && wait < maxRetry; i++ {
		wait *= 2
	}
	wait = min(wait, maxRetry)
	log.Printf("worker: %s failed for %d messages, trying again in %s: %v", s.Name(), len(msgs), wait, err)
	if err := s.source.Hide(ctx, msgs, wait); err != nil {
		log.Printf("worker: %s could not put %d messages back: %v", s.Name(), len(msgs), err)
	}
}

// finishing returns a context that ends a little after ctx does.
func finishing(ctx context.Context) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-out.Done():
		case <-time.After(finishTimeout):
			cancel()
		}
	})
	return out, func() { stop(); cancel() }
}
