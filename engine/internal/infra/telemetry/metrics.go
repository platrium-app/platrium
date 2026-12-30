package telemetry

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"platrium/internal/apperr"
)

// Every metric there is. Each answers a question, and what failed is the same metric with
// another outcome. An attribute has few values, and never says who or which file.
var (
	Requests = timer("http.server.request.duration", "How long requests took, until the end of the answer.",
		open("http.route"), of("http.request.method", methods...), open("http.response.status_code"))
	GraphQL = timer("platrium.graphql.duration", "How long queries and mutations took, by their first field.",
		open("field"), outcome)

	UploadFiles = counter("platrium.upload.files", "{file}", "Files that clients asked to save.", outcome)
	// With storage that takes uploads itself, a chunk that it refused was only ever given a link.
	UploadChunks = counter("platrium.upload.chunks", "{chunk}", "What happened to chunks.", open("storage"),
		of("result", LinkGiven, Reused, Confirmed, WrongHash, WrongSize, CutShort, Failed))
	UploadBytes    = counter("platrium.upload.bytes", "By", "The size of the chunks that links to upload were given for.")
	ProcessingTime = timer("platrium.upload.processing_time", "How long files took from being saved until storage had all of them, if it hadn't at once.")
	// Files that are processing, in the whole installation.
	Processing       = gauge("platrium.upload.files_processing", "{file}", "Files that wait for storage to have all of them. The same from every engine.")
	OldestProcessing = gauge("platrium.upload.oldest_processing_age", "s", "How long the oldest of those files has waited. The same from every engine.")

	DownloadFiles  = counter("platrium.download.files", "{file}", "Files that clients asked to download.", outcome)
	DownloadChunks = counter("platrium.download.chunks", "{chunk}", "Chunks that clients asked to download.", of("result", LinkGiven, StillProcessing))
	DownloadBytes  = counter("platrium.download.bytes", "By", "The size of the chunks that links to download were given for.")

	Storage  = timer("platrium.storage.operation.duration", "How long storage took. Making links is no request to it.", open("storage"), open("operation"), outcome)
	Webhooks = counter("platrium.storage.webhook.events", "{event}", "What storage reported to the webhook.", of("result", "accepted", "wrong_token", "unreadable", "not_queued"))

	QueueDepth = gauge("platrium.queue.depth", "{message}", "Messages in a queue. The same from every engine.", open("queue"), of("state", "waiting", "hidden"))
	QueueWait  = timer("platrium.queue.wait_time", "How long messages waited before a worker first got them.", open("queue"))
	// Not every driver knows what it gave up on. SQS does that by itself.
	QueueMessages = counter("platrium.queue.messages", "{message}", "What became of messages that workers got.", open("queue"), of("result", "done", "again", "given_up"))

	Jobs    = timer("platrium.job.duration", "How long jobs took.", open("job_name"), outcome)
	JobAges = gauge("platrium.job.last_run_age", "s", "How long ago the latest run of a job with set times ended, and whether it worked. The same from every engine.", open("job_name"), of("outcome", "ok", "error"))

	Stores      = timer("db.client.operation.duration", "How long the database, the key-value store and Redis took.", open("db.system.name"), open("db.operation.name"), outcome)
	Connections = gauge("db.client.connection.count", "{connection}", "Connections of this process to the database.", of("state", "used", "idle"))
	MaxConns    = gauge("db.client.connection.max", "{connection}", "How many connections this process may have to the database. It is 0 without a limit.")

	SignIns = counter("platrium.auth.sign_ins", "{sign_in}", "Attempts to sign in on the web.", of("method", "password", "oidc", "saml"), of("result", "ok", "refused", "error"))

	AuditEvents = counter("platrium.audit.events", "{event}", "What became of the events of audit logs. Those that were dropped are lost.", of("result", "sent", "dropped"))

	Goroutines = gauge("go.goroutine.count", "{goroutine}", "Goroutines of this process.")
	Memory     = gauge("go.memory.used", "By", "Memory that the Go runtime of this process uses.")
	CPU        = gauge("platrium.process.cpu_time", "s", "CPU time that this process has used since it started, about.")
)

// What happened to a chunk.
const (
	LinkGiven       = "link_given"
	Reused          = "reused"    // the storage had it already
	Confirmed       = "confirmed" // it arrived, and its hash was right
	WrongHash       = "wrong_hash"
	WrongSize       = "wrong_size"
	CutShort        = "cut_short"
	Failed          = "error"
	StillProcessing = "processing"
)

var methods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

var outcome = of("outcome", "ok", "retried", "unauthenticated", "forbidden", "not_found", "invalid", "conflict", "storage_full", "canceled", "timeout", "error")

// Outcome is how something ended, in one of the words that metrics have for it.
func Outcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, apperr.ErrForbidden):
		return "forbidden"
	case errors.Is(err, apperr.ErrNotFound):
		return "not_found"
	case errors.Is(err, apperr.ErrConflict):
		return "conflict"
	case errors.Is(err, apperr.ErrStorageFull):
		return "storage_full"
	case errors.Is(err, apperr.ErrInvalid):
		return "invalid"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "error"
}

// attr is an attribute of a metric.
type attr struct {
	key string
	// values are all that it can have. Nil means that they come from the code, such as the
	// names of jobs, and never from a request.
	values []string
}

// open is an attribute whose values come from the code. It must not be called job or
// instance: Prometheus has its own labels with these names.
func open(key string) attr                 { return attr{key: key} }
func of(key string, values ...string) attr { return attr{key, values} }

// other stands for a value that an attribute can't have.
const other = "other"

// Metric is one that this package lists.
type Metric struct {
	Name, Unit, Help string
	attrs            []attr
	make             func(metric.Meter, *instruments) error
	index            int
}

var all []*Metric

// sources has where the values of each gauge come from, by the index of the metric.
var sources [64]atomic.Pointer[func() []Reading]

func list(name, unit, help string, attrs []attr) *Metric {
	m := &Metric{Name: name, Unit: unit, Help: help, attrs: attrs, index: len(all)}
	all = append(all, m)
	return m
}

// with is the attributes with these values, which are in the order of the list.
func (m *Metric) with(values []string) metric.MeasurementOption {
	kvs := make([]attribute.KeyValue, 0, len(m.attrs))
	for i, a := range m.attrs {
		value := other
		if i < len(values) && (a.values == nil || slices.Contains(a.values, values[i])) {
			value = values[i]
		}
		kvs = append(kvs, attribute.String(a.key, value))
	}
	return metric.WithAttributes(kvs...)
}

// instruments are what a process reports with, by the index of their metric.
type instruments struct {
	counters []metric.Int64Counter
	timers   []metric.Float64Histogram
}

// Counter counts things that happen.
type Counter struct{ *Metric }

func counter(name, unit, help string, attrs ...attr) Counter {
	m := list(name, unit, help, attrs)
	m.make = func(meter metric.Meter, in *instruments) error {
		c, err := meter.Int64Counter(name, metric.WithUnit(unit), metric.WithDescription(help))
		if err != nil {
			return err
		}
		in.counters[m.index] = c
		// Start at 0, so that the first failure of its kind shows as a change.
		for _, values := range combinations(attrs) {
			c.Add(context.Background(), 0, m.with(values))
		}
		return nil
	}
	return Counter{m}
}

// combinations are all values that the attributes can have together, or none if that isn't
// known.
func combinations(attrs []attr) [][]string {
	out := [][]string{nil}
	for _, a := range attrs {
		var longer [][]string
		for _, values := range out {
			for _, v := range a.values {
				longer = append(longer, append(slices.Clip(values), v))
			}
		}
		out = longer
	}
	return out
}

// Add counts n more. values are those of the attributes, in their order.
func (c Counter) Add(ctx context.Context, n int, values ...string) {
	if r := reporting.Load(); r != nil && n > 0 {
		r.counters[c.index].Add(ctx, int64(n), c.with(values))
	}
}

// Timer says how long things take, in seconds.
type Timer struct{ *Metric }

// The limits between which durations are counted, from 1 ms to 1 hour.
var limits = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300, 900, 3600}

func timer(name, help string, attrs ...attr) Timer {
	m := list(name, "s", help, attrs)
	m.make = func(meter metric.Meter, in *instruments) (err error) {
		in.timers[m.index], err = meter.Float64Histogram(name, metric.WithUnit("s"), metric.WithDescription(help), metric.WithExplicitBucketBoundaries(limits...))
		return err
	}
	return Timer{m}
}

// Since records how long something took that began at start.
func (t Timer) Since(ctx context.Context, start time.Time, values ...string) {
	if r := reporting.Load(); r != nil {
		r.timers[t.index].Record(ctx, max(time.Since(start), 0).Seconds(), t.with(values))
	}
}

// Gauge says how much of something there is.
type Gauge struct{ *Metric }

// Reading is one value of a Gauge.
type Reading struct {
	Value  float64
	Values []string // of the attributes, in their order
}

func gauge(name, unit, help string, attrs ...attr) Gauge {
	m := list(name, unit, help, attrs)
	m.make = func(meter metric.Meter, _ *instruments) error {
		_, err := meter.Float64ObservableGauge(name, metric.WithUnit(unit), metric.WithDescription(help),
			metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
				if read := sources[m.index].Load(); read != nil {
					for _, r := range (*read)() {
						o.Observe(r.Value, m.with(r.Values))
					}
				}
				return nil
			}))
		return err
	}
	return Gauge{m}
}

// From says where the values come from. read is called for every report, so it must not ask
// anybody else: a report is also made when the stores are closed already.
func (g Gauge) From(read func() []Reading) { sources[g.index].Store(&read) }
