// Package telemetry reports how a process is doing to an OpenTelemetry collector: metrics,
// which are all listed in metrics.go, and traces.
//
// Nothing else knows about OpenTelemetry. Until Start, and in a process without a
// collector, everything here does nothing and costs nothing.
//
// Names of files, IDs of anybody or anything but the installation, addresses, tokens, and the texts of errors
// never go into either.
package telemetry

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace"

	"platrium/internal/build"
)

// Config says where to report to. The variables are those of OpenTelemetry, which has more
// that work here too, such as OTEL_RESOURCE_ATTRIBUTES and OTEL_METRIC_EXPORT_INTERVAL.
type Config struct {
	Collector         string  `env:"OTEL_EXPORTER_OTLP_ENDPOINT" help:"The OpenTelemetry collector that gets metrics and traces, over HTTP, such as http://collector:4318. Nothing is sent without it."`
	CollectorHeaders  string  `env:"OTEL_EXPORTER_OTLP_HEADERS" help:"What the collector wants to have in every request, such as Authorization=Bearer%20abc."`
	CollectorProtocol string  `env:"OTEL_EXPORTER_OTLP_PROTOCOL" envDefault:"http/protobuf" help:"How to talk to the collector. Only http/protobuf works."`
	TracedPart        float64 `env:"OTEL_TRACES_SAMPLER_ARG" envDefault:"0.1" help:"Which part of the requests and jobs is traced, from 0 to 1."`
	NoTelemetry       bool    `env:"OTEL_SDK_DISABLED" help:"true turns all of this off."`
}

// Check returns what is wrong with the settings.
func (c Config) Check() []string {
	if !c.on() {
		return nil
	}
	var problems []string
	// The address may hold a password, so it isn't repeated.
	if u, err := url.Parse(c.Collector); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		problems = append(problems, "OTEL_EXPORTER_OTLP_ENDPOINT has to look like http://collector:4318.")
	}
	if c.CollectorProtocol != "http/protobuf" {
		problems = append(problems, fmt.Sprintf("OTEL_EXPORTER_OTLP_PROTOCOL=%s doesn't work, only http/protobuf does. Collectors take that on port 4318.", c.CollectorProtocol))
	}
	if !(c.TracedPart >= 0 && c.TracedPart <= 1) {
		problems = append(problems, fmt.Sprintf("OTEL_TRACES_SAMPLER_ARG=%v has to be from 0 to 1.", c.TracedPart))
	}
	return problems
}

func (c Config) on() bool { return c.Collector != "" && !c.NoTelemetry }

// reporting is what a process reports with, or nil while it doesn't.
var reporting atomic.Pointer[reporter]

// On says whether this process reports anything.
func On() bool { return reporting.Load() != nil }

// closeTimeout is how long the last report may take when the process stops.
const closeTimeout = 3 * time.Second

// Start begins to report. service is what kind of process this is, and installation the ID
// of the one that it belongs to. A collector that is down is no error, and holds up nothing.
func Start(ctx context.Context, c Config, service, installation string) (stop func(), err error) {
	if !c.on() {
		return func() {}, nil
	}
	base := strings.TrimSuffix(c.Collector, "/")
	// The headers are read by the exporters themselves.
	traces, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(base+"/v1/traces"))
	if err != nil {
		return nil, err
	}
	metrics, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(base+"/v1/metrics"))
	if err != nil {
		return nil, err
	}
	res, err := resource.New(ctx, resource.WithAttributes(
		attribute.String("service.name", service),
		attribute.String("service.version", build.Version),
		attribute.String("service.instance.id", rand.Text()),
		attribute.String("platrium.edition", build.Edition),
		attribute.String("platrium.installation", installation),
	), resource.WithFromEnv())
	if err != nil {
		return nil, fmt.Errorf("OTEL_RESOURCE_ATTRIBUTES can't be used: %w", err)
	}
	otel.SetErrorHandler(&complaints{})
	return begin(
		metric.NewMeterProvider(metric.WithResource(res), metric.WithReader(metric.NewPeriodicReader(metrics))),
		trace.NewTracerProvider(trace.WithResource(res), trace.WithBatcher(traces), trace.WithSampler(sampler(c.TracedPart))),
	)
}

// begin reports to these providers until stop.
func begin(metrics *metric.MeterProvider, traces *trace.TracerProvider) (stop func(), err error) {
	r, err := newReporter(metrics.Meter("platrium"), traces.Tracer("platrium"))
	if err != nil {
		return nil, err
	}
	reporting.Store(r)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()
		var both sync.WaitGroup // so that one can't use up the time of the other
		both.Go(func() { metrics.Shutdown(ctx) })
		both.Go(func() { traces.Shutdown(ctx) })
		both.Wait()
		reporting.CompareAndSwap(r, nil)
	}, nil
}

// complaints logs what goes wrong while reporting, but not the same every few seconds.
type complaints struct {
	mu   sync.Mutex
	last time.Time
}

func (c *complaints) Handle(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.last) < time.Hour {
		return
	}
	c.last = time.Now()
	var u *url.Error // which would repeat the address
	if errors.As(err, &u) {
		err = u.Err
	}
	log.Printf("telemetry: the collector doesn't get everything (said once an hour at most): %v", err)
}
