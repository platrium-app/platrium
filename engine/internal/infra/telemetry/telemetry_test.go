package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"platrium/internal/apperr"
)

// report starts to report to the test. The first function returns the metrics, one per
// line, and the second one the spans.
func report(t *testing.T, part float64) (metrics func() string, spans func() tracetest.SpanStubs) {
	t.Helper()
	reader, traces := metric.NewManualReader(), tracetest.NewInMemoryExporter()
	stop, err := begin(metric.NewMeterProvider(metric.WithReader(reader)), trace.NewTracerProvider(trace.WithSyncer(traces), trace.WithSampler(sampler(part))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return func() string {
		var got metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &got); err != nil {
			t.Fatal(err)
		}
		var lines []string
		add := func(name string, set attribute.Set, value any) {
			line := name
			for _, a := range set.ToSlice() {
				line += fmt.Sprintf(" %s=%s", a.Key, a.Value.String())
			}
			if value != int64(0) { // counters start with those
				lines = append(lines, fmt.Sprintf("%s: %v", line, value))
			}
		}
		for _, s := range got.ScopeMetrics {
			for _, m := range s.Metrics {
				switch d := m.Data.(type) {
				case metricdata.Sum[int64]:
					for _, p := range d.DataPoints {
						add(m.Name, p.Attributes, p.Value)
					}
				case metricdata.Histogram[float64]:
					for _, p := range d.DataPoints {
						add(m.Name, p.Attributes, p.Count)
					}
				case metricdata.Gauge[float64]:
					for _, p := range d.DataPoints {
						add(m.Name, p.Attributes, p.Value)
					}
				}
			}
		}
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}, traces.GetSpans
}

func TestAttributesHaveOnlyTheValuesInTheList(t *testing.T) {
	metrics, _ := report(t, 1)
	UploadChunks.Add(t.Context(), 2, "s3", Confirmed)
	UploadChunks.Add(t.Context(), 1, "s3", "plan.pdf")
	UploadChunks.Add(t.Context(), 1, "s3") // forgotten
	UploadChunks.Add(t.Context(), 0, "s3", WrongHash)
	Storage.Since(t.Context(), time.Now(), "s3", "find", Outcome(errors.New("plan.pdf is gone")))
	Goroutines.From(func() []Reading { return []Reading{{Value: 3}} })
	t.Cleanup(func() { sources[Goroutines.index].Store(nil) })
	want := strings.Join([]string{
		"go.goroutine.count: 3",
		"platrium.storage.operation.duration operation=find outcome=error storage=s3: 1",
		"platrium.upload.chunks result=confirmed storage=s3: 2",
		"platrium.upload.chunks result=other storage=s3: 2",
	}, "\n")
	if got := metrics(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestCountersStartAtZero(t *testing.T) {
	reader := metric.NewManualReader()
	if _, err := newReporter(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"), nil); err != nil {
		t.Fatal(err)
	}
	var got metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &got); err != nil {
		t.Fatal(err)
	}
	points := map[string]int{}
	for _, m := range got.ScopeMetrics[0].Metrics {
		points[m.Name] = len(m.Data.(metricdata.Sum[int64]).DataPoints)
	}
	if points[SignIns.Name] != 3*3 || points[UploadBytes.Name] != 1 || points[UploadChunks.Name] != 0 {
		t.Errorf("got %v", points)
	}
}

// instrumentsOf returns what a process reports with, by the index of the metric.
func instrumentsOf(t *testing.T) *instruments {
	t.Helper()
	r, err := newReporter(metric.NewMeterProvider().Meter("test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return &r.instruments
}

func TestTheListIsSound(t *testing.T) {
	names := map[string]bool{}
	for _, m := range all {
		if names[m.Name] || m.Unit == "" || !strings.HasSuffix(m.Help, ".") || !regexp.MustCompile(`^(platrium|http|db|go)\.[a-z_.]+$`).MatchString(m.Name) {
			t.Errorf("%s is there twice, or not complete", m.Name)
		}
		names[m.Name] = true
		for _, a := range m.attrs {
			if a.key == "job" || a.key == "instance" {
				t.Errorf("%s has an attribute that Prometheus replaces", m.Name)
			}
		}
	}
	if len(all) > len(sources) {
		t.Error("there is no room for all metrics in sources")
	}
	for _, err := range []error{nil, apperr.ErrForbidden, apperr.ErrNotFound, apperr.ErrConflict, apperr.ErrStorageFull, apperr.ErrInvalid, context.Canceled, context.DeadlineExceeded, errors.New("?")} {
		if o := Outcome(err); !slices.Contains(outcome.values, o) {
			t.Errorf("no metric takes %q", o)
		}
	}
}

func TestRequestsAreReportedByTheirRoute(t *testing.T) {
	metrics, spans := report(t, 1)
	r := chi.NewRouter()
	r.Use(HTTP)
	r.Get("/webhook/{token}", func(w http.ResponseWriter, r *http.Request) {
		_, end := Trace(r.Context(), "inside")
		end("error")
		w.WriteHeader(http.StatusTeapot)
	})
	do := func(method, address string) {
		req := httptest.NewRequest(method, address, nil)
		req.Header.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	do("GET", "/webhook/secret?name=plan.pdf")
	do("BREW", "/plan.pdf")

	got := metrics()
	for _, line := range []string{
		"http.server.request.duration http.request.method=GET http.response.status_code=418 http.route=/webhook/{token}: 1",
		"http.server.request.duration http.request.method=other http.response.status_code=405 http.route=other: 1",
	} {
		if !strings.Contains(got, line) {
			t.Errorf("%s is missing in\n%s", line, got)
		}
	}
	for _, s := range spans() {
		if s.SpanContext.TraceID().String() != "0af7651916cd43dd8448eb211c80319c" {
			t.Errorf("%s has a trace of its own", s.Name)
		}
		got += fmt.Sprintf("%+v", s)
	}
	if strings.Contains(got, "secret") || strings.Contains(got, "plan.pdf") {
		t.Errorf("the address is in\n%s", got)
	}
}

// A trace goes on in another process, which decides by itself whether to report it. So a
// client can't have everything traced by saying so.
func TestClientsDoNotChooseWhatIsTraced(t *testing.T) {
	_, spans := report(t, 0)
	ctx := Follow(t.Context(), "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	ctx, end := Trace(ctx, "asked for")
	if !strings.HasPrefix(Link(ctx), "00-0af7651916cd43dd8448eb211c80319c-") {
		t.Errorf("got %q", Link(ctx))
	}
	end("ok")
	if len(spans()) != 0 {
		t.Error("it was traced")
	}
}

func TestNothingIsReportedWithoutACollector(t *testing.T) {
	for _, c := range []Config{{}, {Collector: "http://localhost:4318", NoTelemetry: true}} {
		stop, err := Start(t.Context(), c, "test", "1")
		if err != nil || On() {
			t.Fatalf("%+v: %v, on: %v", c, err, On())
		}
		stop()
	}
	UploadFiles.Add(t.Context(), 1, "ok") // and nothing breaks
	ctx, end := Trace(t.Context(), "nothing")
	end("ok")
	if Link(ctx) != "" {
		t.Error("there is a trace")
	}
}

func TestACollectorThatIsDownHoldsUpNothing(t *testing.T) {
	begun := time.Now()
	c := Config{Collector: "http://127.0.0.1:1", CollectorProtocol: "http/protobuf", TracedPart: 1}
	stop, err := Start(t.Context(), c, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	UploadFiles.Add(t.Context(), 1, "ok")
	stop()
	if took := time.Since(begun); took > closeTimeout+time.Second {
		t.Errorf("it took %s", took)
	}
}

func TestCheck(t *testing.T) {
	ok := Config{Collector: "https://user:secret@collector", CollectorProtocol: "http/protobuf", TracedPart: 0.5}
	if p := ok.Check(); len(p) != 0 {
		t.Error(p)
	}
	bad := Config{Collector: "user:secret@collector:4317", CollectorProtocol: "grpc", TracedPart: 2}
	if p := bad.Check(); len(p) != 3 || strings.Contains(strings.Join(p, ""), "secret") {
		t.Error(p)
	}
}
