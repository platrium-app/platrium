package worker

import (
	"context"
	"time"
)

// Args is what a run of a job is given. It also says which job that is, so
// whoever wants to start a job needs only its args, and not the code that does the
// work with everything that code imports.
//
// Args are a struct of strings, numbers and booleans that is stored as JSON. Its
// fields have a json tag for their name and a help tag, which is all the jobs page
// needs to ask for them. They hold IDs, never the text of a message or the name of
// a file.
type Args interface {
	// JobName is the name of the job, the same for all of its args. It is stored
	// and names a queue: lowercase letters, digits and underscores.
	JobName() string
}

// Job is what every job is. Each has a file of its own in the jobs package, named
// after the job. The fields of a Job are what it works with, such as the database,
// and its args say what to do.
type Job[A Args] interface {
	// Description says what the job does, for administrators.
	Description() string
	// Run does the work, and returns what it did in a sentence or two, or nothing if
	// that isn't worth telling. It must be safe to stop halfway, to run again, and to run
	// twice at once. It should return soon after ctx is done.
	Run(ctx context.Context, args A) (result string, err error)
}

// Schedule is a job that runs at set times.
type Schedule struct {
	args        Args
	description string
	every       time.Duration
	run         func(context.Context, Args) (string, error)
	// parse reads args from JSON and refuses those that don't fit the job.
	parse func([]byte) (Args, error)
}

// Every plans a job at every multiple of an interval, counted in UTC: with an
// hour that is on the hour, and with 24 hours at midnight.
func Every[A Args](interval time.Duration, job Job[A], args A) Schedule {
	return Schedule{
		args:        args,
		description: job.Description(),
		every:       interval,
		run:         func(ctx context.Context, args Args) (string, error) { return job.Run(ctx, args.(A)) },
		parse:       parseArgs[A],
	}
}

// Name is the name of the job.
func (s Schedule) Name() string { return s.args.JobName() }

// planned is the latest planned time at now.
func (s Schedule) planned(now time.Time) time.Time { return now.UTC().Truncate(s.every) }
