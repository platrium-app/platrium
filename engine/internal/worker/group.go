package worker

import (
	"encoding/json"
	"errors"
	"fmt"

	"platrium/internal/infra/queue"
)

// GroupQueues is the kind of owner that the queue of a Group has.
const GroupQueues = "job_group"

// Group is jobs that share a queue, named after what they are for. Every run of
// them goes through that queue, also those at set times. A worker takes from it only
// what it has room for, which is what spreads the work.
//
// Messages name their job, so a job can move to another group, and a group can get
// another name: whatever waits in an old queue is still done.
type Group struct {
	// Name is stored and names the queue: lowercase letters, digits and underscores.
	Name string
	// Limit is how many runs, or batches, one worker works on at once for each queue
	// of the group. A job that takes long holds up the others if this is 1.
	Limit int
	// Endless says that requests are tried until they succeed, and not queue.MaxAttempts
	// times. Its jobs give up by themselves, on what is too old for example.
	Endless bool
	Jobs    []Handler
}

// attempts is how often a request is tried, or 0 for any number of times.
func (g Group) attempts() int {
	if g.Endless {
		return 0
	}
	return queue.MaxAttempts
}

// check returns why a group can't be used like this.
func (g Group) check() error {
	switch {
	case !validName.MatchString(g.Name):
		return fmt.Errorf("%q can't be the name of a job group: use up to 33 lowercase letters, digits and underscores", g.Name)
	case g.Limit < 1:
		return fmt.Errorf("the limit of the job group %s must be at least 1", g.Name)
	case g.reads() == nil:
		return nil
	case len(g.Jobs) > 1:
		return fmt.Errorf("the job group %s reads messages of others, which don't name a job, so it can only have one", g.Name)
	}
	return nil
}

// reads is the job for the messages of others, or nil if the group has none.
func (g Group) reads() *Handler {
	for i := range g.Jobs {
		if g.Jobs[i].from != nil {
			return &g.Jobs[i]
		}
	}
	return nil
}

// batch is how many messages are worth receiving at once.
func (g Group) batch() int {
	n := 1
	for _, h := range g.Jobs {
		n = max(n, h.batch)
	}
	return n
}

// queue is where the runs of a group wait.
func (g Group) queue() queue.Registration {
	return queue.Registration{Owner: queue.Owner{Kind: GroupQueues, ID: g.Name}, JobGroup: g.Name}
}

// message asks for one run of a job.
type message struct {
	Job  string          `json:"job"`
	Args json.RawMessage `json:"args"`
	// Run is the ID that the run has in the database, if the job runs at set times.
	Run string `json:"run,omitempty"`
	// Trace links the run to what asked for it.
	Trace string `json:"trace,omitempty"`
}

// group returns the group with this name, if there still is one.
func (c *JobController) group(name string) (Group, bool) {
	for _, g := range c.groups {
		if g.Name == name {
			return g, true
		}
	}
	return Group{Name: name}, false
}

func readMessage(body []byte) (message, error) {
	var m message
	if err := json.Unmarshal(body, &m); err != nil {
		return m, fmt.Errorf("it can't be read: %w", err)
	}
	if m.Job == "" {
		return m, errors.New("it names no job")
	}
	return m, nil
}
