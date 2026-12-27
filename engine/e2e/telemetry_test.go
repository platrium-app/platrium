package e2e

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	metricscollector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	common "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	"platrium/internal/infra/db"
	"platrium/internal/infra/storage"
)

// An engine reports what happened to an OpenTelemetry collector, and neither who did it nor
// to which file.
func TestTelemetry(t *testing.T) {
	collector := newCollector(t)
	program := filepath.Join(t.TempDir(), "engine")
	if out, err := exec.Command("go", "build", "-o", program, "platrium/cmd/engine").CombinedOutput(); err != nil {
		t.Fatalf("building: %v\n%s", err, out)
	}
	disk := t.TempDir()
	e := &process{t: t, name: "engine", port: freePort(t), ended: make(chan struct{})}
	e.url = "http://127.0.0.1:" + e.port
	e.cmd = exec.Command(program)
	e.cmd.Dir = disk
	e.cmd.Env = append(e.cmd.Environ(), "PORT="+e.port, "APP_URL="+e.url, "PLATRIUM_SECRET_KEY=e2e",
		"DB_DRIVER=sqlite", "DB_DSN=file:"+filepath.Join(disk, "e2e.db"), "KV_BADGER_PATH="+filepath.Join(disk, "kv"),
		"OTEL_EXPORTER_OTLP_ENDPOINT="+collector.url, "OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20of-the-collector", "OTEL_TRACES_SAMPLER_ARG=1")
	e.cmd.Stdout, e.cmd.Stderr = &e.log, &e.log
	if err := e.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { e.err = e.cmd.Wait(); close(e.ended) }()
	t.Cleanup(func() {
		e.kill()
		if t.Failed() {
			t.Logf("engine:\n%s", e.log.String())
		}
	})
	e.waitUntil("it is ready", func() bool { return e.ready() == http.StatusOK })

	jar, _ := cookiejar.New(nil)
	c := &client{t: t, http: &http.Client{Jar: jar, Timeout: time.Minute}}
	const email, password, name = "admin@example.com", "correct horse battery", "the-secret-plan"
	c.post(e.url+"/api/setup", map[string]string{"organization_name": "E2E", "display_name": "Admin", "email": email, "password": password}, nil)
	database := must(db.Open(t.Context(), db.Config{Driver: "sqlite", DSN: "file:" + filepath.Join(disk, "e2e.db")}))
	provider := database.IdpProvider.Query().OnlyIDX(t.Context())
	database.Close()
	c.post(e.url+"/api/auth/login", map[string]string{"idp_id": provider, "email": email, "password": password}, nil)
	var me struct{ Drives []struct{ ID string } }
	c.graphql(e.url, `query SecretName { drives { id } }`, nil, &me)
	drive := me.Drives[0].ID

	content := bytes.Repeat([]byte("content"), chunkSize/7+100)
	up, err := c.plan(e.url, drive, name, len(content))
	if err != nil {
		t.Fatal(err)
	}
	chunk, address := up.ask(content, 0)
	broken := bytes.Clone(chunk)
	broken[0]++
	if err := up.put(address, bytes.NewReader(broken), len(broken)); err == nil {
		t.Error("a chunk with other content was taken")
	}
	up.send(content, 0)
	up.send(content, 1)
	file := up.commit()
	if got := c.download(e.url, file); !bytes.Equal(got, content) {
		t.Errorf("got %d other bytes", len(got))
	}
	c.try(e.url+storage.WebhookPath+"default/wrong-token", map[string]any{}, nil)
	if err := c.try(e.url+"/api/auth/login", map[string]string{"idp_id": provider, "email": email, "password": "wrong"}, nil); err == nil {
		t.Error("signed in with a wrong password")
	}

	e.cmd.Process.Signal(syscall.SIGTERM) // it reports the rest before it ends
	select {
	case <-e.ended:
	case <-time.After(30 * time.Second):
		t.Fatal("it doesn't stop")
	}

	metrics, spans := collector.read(t)
	for _, want := range []string{
		"http.server.request.duration http.request.method=POST http.response.status_code=200 http.route=/graphql",
		"platrium.graphql.duration field=drives outcome=ok",
		"platrium.upload.files outcome=ok",
		"platrium.upload.chunks result=confirmed storage=attachedfs",
		"platrium.upload.chunks result=link_given storage=attachedfs",
		"platrium.upload.chunks result=wrong_hash storage=attachedfs",
		"platrium.upload.bytes",
		"platrium.download.files outcome=ok",
		"platrium.download.chunks result=link_given",
		"platrium.storage.operation.duration operation=write outcome=ok storage=attachedfs",
		"platrium.storage.operation.duration operation=write outcome=error storage=attachedfs",
		"platrium.queue.messages queue=attachedfs result=done",
		"platrium.queue.wait_time queue=attachedfs",
		"platrium.queue.depth queue=attachedfs state=waiting",
		"platrium.job.duration job_name=storage_events outcome=ok",
		"platrium.auth.sign_ins method=password result=ok",
		"platrium.auth.sign_ins method=password result=refused",
		"db.client.operation.duration db.operation.name=INSERT db.system.name=sqlite outcome=ok",
		"db.client.operation.duration db.operation.name=write db.system.name=badger outcome=ok",
		"db.client.connection.count state=idle",
		"go.goroutine.count",
	} {
		if !slices.Contains(metrics, want) {
			t.Errorf("there is no %s", want)
		}
	}
	if t.Failed() {
		t.Logf("there are\n%s", strings.Join(metrics, "\n"))
	}
	if !slices.Contains(spans, "query drives") {
		t.Errorf("got the spans %v", spans)
	}
	if collector.header != "Bearer of-the-collector" {
		t.Errorf("the collector got %q", collector.header)
	}

	secrets := []string{email, "correct", name, file, drive, up.ticket, up.chunks[0]["hash"], "sig=", "expires=", "wrong-token", "SecretName", disk, "WHERE"}
	for _, u := range jar.Cookies(must(http.NewRequest("GET", e.url, nil)).URL) {
		secrets = append(secrets, u.Value)
	}
	for _, s := range secrets {
		if bytes.Contains(collector.all, []byte(s)) {
			t.Errorf("%q was reported", s)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// collector keeps what it gets.
type collector struct {
	url             string
	mu              sync.Mutex
	metrics, traces [][]byte
	all             []byte
	header          string
}

func newCollector(t *testing.T) *collector {
	c := &collector{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.header = r.Header.Get("Authorization")
		c.all = append(c.all, body...)
		switch r.URL.Path {
		case "/v1/metrics":
			c.metrics = append(c.metrics, body)
		case "/v1/traces":
			c.traces = append(c.traces, body)
		}
	}))
	t.Cleanup(s.Close)
	c.url = s.URL
	return c
}

// read returns the metrics with their attributes, and the names of the spans.
func (c *collector) read(t *testing.T) (metrics, spans []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	add := func(name string, attributes []*common.KeyValue) {
		var pairs []string
		for _, a := range attributes {
			pairs = append(pairs, fmt.Sprintf("%s=%s", a.Key, a.Value.GetStringValue()))
		}
		slices.Sort(pairs)
		metrics = append(metrics, strings.Join(append([]string{name}, pairs...), " "))
	}
	for _, body := range c.metrics {
		var r metricscollector.ExportMetricsServiceRequest
		if err := proto.Unmarshal(body, &r); err != nil {
			t.Fatal(err)
		}
		for _, rm := range r.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					for _, p := range m.GetSum().GetDataPoints() {
						add(m.Name, p.Attributes)
					}
					for _, p := range m.GetHistogram().GetDataPoints() {
						add(m.Name, p.Attributes)
					}
					for _, p := range m.GetGauge().GetDataPoints() {
						add(m.Name, p.Attributes)
					}
				}
			}
		}
	}
	for _, body := range c.traces {
		var r tracecollector.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &r); err != nil {
			t.Fatal(err)
		}
		for _, rs := range r.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				for _, s := range ss.Spans {
					spans = append(spans, s.Name)
				}
			}
		}
	}
	slices.Sort(metrics)
	return slices.Compact(metrics), spans
}
