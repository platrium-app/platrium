// Package e2e runs the real programs together.
package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"platrium/internal/infra/db/dbtest"
)

const chunkSize = 4 << 20

// Two engines and two workers start at once on empty stores, and are one installation from
// then on: whatever one of them knows, the others do, and the work goes on without one that
// is gone.
func TestCluster(t *testing.T) {
	redis, dynamo := os.Getenv("PLATRIUM_TEST_REDIS_URL"), os.Getenv("PLATRIUM_TEST_DYNAMODB_URL")
	driver := os.Getenv("TEST_DB_DRIVER")
	if redis == "" || dynamo == "" || driver == "" || driver == "sqlite" {
		t.Skip("needs PLATRIUM_TEST_REDIS_URL, PLATRIUM_TEST_DYNAMODB_URL and a database in TEST_DB_DRIVER and TEST_DB_DSN")
	}
	if strings.Contains(redis, "addr=") {
		t.Skip("needs a single Redis, whose connection can be cut")
	}
	database := dbtest.New(t) // empty

	programs := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", programs, "platrium/cmd/engine", "platrium/cmd/worker").CombinedOutput(); err != nil {
		t.Fatalf("building: %v\n%s", err, out)
	}
	cable, balancer := newCable(t, redis), newBalancer(t)
	disk := t.TempDir()
	env := append(os.Environ(),
		"PLATRIUM_DEPLOYMENT_TYPE=cluster", "PLATRIUM_SECRET_KEY=e2e", "APP_URL="+balancer.url,
		"DB_DRIVER="+driver, "DB_DSN="+os.Getenv("TEST_DB_DSN"), "DB_MAX_OPEN_CONNS=10",
		"KV_BACKEND=dynamodb", "KV_DYNAMODB_TABLE=e2e-"+rand.Text(), "KV_DYNAMODB_REGION=eu-central-1", "KV_DYNAMODB_ENDPOINT="+dynamo,
		"AWS_ACCESS_KEY_ID=test", "AWS_SECRET_ACCESS_KEY=test",
		"REDIS_URL="+cable.url, "QUEUE_BACKEND=redis", "LIVE_BUS=redis",
	)
	start := func(name string) *process {
		p := &process{t: t, name: name, port: freePort(t), ended: make(chan struct{})}
		p.url = "http://127.0.0.1:" + p.port
		program, _, _ := strings.Cut(name, " ")
		p.cmd = exec.Command(filepath.Join(programs, program))
		p.cmd.Dir, p.cmd.Env = t.TempDir(), append(slices.Clone(env), "PORT="+p.port)
		p.cmd.Stdout, p.cmd.Stderr = &p.log, &p.log
		if err := p.cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { p.err = p.cmd.Wait(); close(p.ended) }()
		t.Cleanup(func() {
			p.kill()
			if t.Failed() {
				t.Logf("%s:\n%s", p.name, p.log.String())
			}
		})
		return p
	}
	one, two, firstWorker, _ := start("engine 1"), start("engine 2"), start("worker 1"), start("worker 2")
	for _, e := range []*process{one, two} {
		e.waitUntil("it is ready", func() bool { return e.ready() == http.StatusOK })
	}
	balancer.use(one, two)

	// What one engine did, the other one knows.
	jar, _ := cookiejar.New(nil)
	c := &client{t: t, http: &http.Client{Jar: jar, Timeout: time.Minute}}
	const email, password = "admin@example.com", "correct horse battery"
	c.post(one.url+"/api/setup", map[string]string{"organization_name": "E2E", "display_name": "Admin", "email": email, "password": password}, nil)
	c.post(two.url+"/api/auth/login", map[string]string{"idp_id": database.IdpProvider.Query().OnlyIDX(t.Context()), "email": email, "password": password}, nil)
	var me struct{ Drives []struct{ ID string } }
	c.graphql(one.url, `{ drives { id } }`, nil, &me)
	drive := me.Drives[0].ID

	// There is no storage until somebody adds it, and then both engines have it.
	if _, err := c.plan(one.url, drive, "early", 1); err == nil || !strings.Contains(err.Error(), "storage") {
		t.Fatalf("uploading without storage: %v", err)
	}
	c.graphql(two.url, `mutation($path: String!) { addStorageBackend(input: {name: "Disk", type: "attachedfs", settings: [{name: "mount_path", value: $path}], byHand: false}) { id } }`,
		map[string]any{"path": disk}, nil)
	for _, e := range []*process{one, two} {
		e.waitUntil("it takes uploads", func() bool {
			_, err := c.plan(e.url, drive, "probe", 1)
			return err == nil
		})
	}

	t.Run("a new storage is usable at once", func(t *testing.T) {
		first := []byte("first")
		up, err := c.plan(balancer.url, drive, "first", len(first))
		if err != nil {
			t.Fatal(err)
		}
		up.send(first, 0)
		begun := time.Now()
		if got := c.download(balancer.url, up.commit()); !bytes.Equal(got, first) {
			t.Errorf("got %q", got)
		}
		if took := time.Since(begun); took > 10*time.Second {
			t.Errorf("no worker noticed the file for %s", took)
		}
	})

	t.Run("changes show on the other engine", func(t *testing.T) {
		changes := c.follow(t, two.url, drive)
		changes() // the first message has everything
		c.graphql(one.url, `mutation($id: ID!) { createFolder(parentId: $id, name: "New") { id } }`, map[string]any{"id": drive}, nil)
		if got := changes(); !slices.Contains(got, drive) {
			t.Errorf("got %v", got)
		}
	})

	content := make([]byte, 3*chunkSize+1000)
	rand.Read(content)

	t.Run("an engine and a worker die during an upload", func(t *testing.T) {
		balancer.use(one)
		up, err := c.plan(balancer.url, drive, "big", len(content))
		if err != nil {
			t.Fatal(err)
		}
		up.send(content, 0)
		resume, result := up.sendSlowly(content, 1)
		one.kill()
		firstWorker.kill()
		balancer.use(two)
		resume()
		if err := <-result; err == nil {
			t.Error("the chunk arrived at an engine that is gone")
		}
		for i := range 4 { // as apps do it: ask again, and send what is missing
			up.send(content, i)
		}
		if got := c.download(balancer.url, up.commit()); !bytes.Equal(got, content) {
			t.Errorf("got %d other bytes", len(got))
		}
	})

	t.Run("an engine that is told to stop finishes first", func(t *testing.T) {
		one = start("engine 1 again")
		one.waitUntil("it is ready", func() bool { return one.ready() == http.StatusOK })
		small := content[:chunkSize/2]
		up, err := c.plan(two.url, drive, "small", len(small))
		if err != nil {
			t.Fatal(err)
		}
		resume, result := up.sendSlowly(small, 0)
		if err := two.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		two.waitUntil("it takes no new requests", func() bool { return two.ready() == 0 })
		balancer.use(one)
		resume()
		if err := <-result; err != nil {
			t.Error(err)
		}
		select {
		case <-two.ended:
			if two.err != nil {
				t.Errorf("it ended with %v", two.err)
			}
		case <-time.After(20 * time.Second):
			t.Error("it is still running")
		}
		up.base = one.url
		if got := c.download(one.url, up.commit()); !bytes.Equal(got, small) {
			t.Errorf("got %d other bytes", len(got))
		}
	})

	t.Run("an engine without Redis is alive but not ready", func(t *testing.T) {
		cable.cut()
		one.waitUntil("it isn't ready", func() bool { return one.ready() == http.StatusServiceUnavailable })
		if status := one.get("/api/health"); status != http.StatusOK {
			t.Errorf("alive: %d", status)
		}
		cable.mend()
		one.waitUntil("it is ready", func() bool { return one.ready() == http.StatusOK })
		c.graphql(one.url, `{ me { userId } }`, nil, nil) // still signed in
	})
}

// process is a running program.
type process struct {
	t               *testing.T
	name, port, url string
	cmd             *exec.Cmd
	log             output
	ended           chan struct{}
	err             error
}

// output is what a program printed.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// kill ends it without any warning.
func (p *process) kill() {
	p.cmd.Process.Kill()
	<-p.ended
}

func (p *process) ready() int { return p.get("/api/health/ready") }

// get returns the status of an answer, or 0 if there is none.
func (p *process) get(path string) int {
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := c.Get(p.url + path)
	if err != nil {
		return 0
	}
	res.Body.Close()
	return res.StatusCode
}

func (p *process) waitUntil(what string, ok func() bool) {
	p.t.Helper()
	for deadline := time.Now().Add(time.Minute); !ok(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.t.Fatalf("%s: waited too long until %s", p.name, what)
		}
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// balancer is what browsers and apps talk to. It hands requests to the engines in turn.
type balancer struct {
	url     string
	engines atomic.Pointer[[]*process]
	next    atomic.Int64
}

func newBalancer(t *testing.T) *balancer {
	b := &balancer{}
	s := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		engines := *b.engines.Load()
		to, _ := url.Parse(engines[int(b.next.Add(1))%len(engines)].url)
		r.SetURL(to)
	}})
	t.Cleanup(s.Close)
	b.url = s.URL
	return b
}

func (b *balancer) use(engines ...*process) { b.engines.Store(&engines) }

// cable is a connection to Redis that can be cut.
type cable struct {
	url, to string
	off     atomic.Bool
	mu      sync.Mutex
	conns   []net.Conn
}

func newCable(t *testing.T, redis string) *cable {
	u, err := url.Parse(redis)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{to: u.Host}
	u.Host = l.Addr().String()
	c.url = u.String()
	go func() {
		for {
			from, err := l.Accept()
			if err != nil {
				return
			}
			to, err := net.Dial("tcp", c.to)
			if err != nil || c.off.Load() {
				from.Close()
				continue
			}
			c.mu.Lock()
			c.conns = append(c.conns, from, to)
			c.mu.Unlock()
			for _, pair := range [][2]net.Conn{{from, to}, {to, from}} {
				go func() {
					io.Copy(pair[0], pair[1])
					from.Close()
					to.Close()
				}()
			}
		}
	}()
	t.Cleanup(func() { l.Close(); c.cut() })
	return c
}

func (c *cable) cut() {
	c.off.Store(true)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, conn := range c.conns {
		conn.Close()
	}
	c.conns = nil
}

func (c *cable) mend() { c.off.Store(false) }

// client is a browser that is signed in.
type client struct {
	t    *testing.T
	http *http.Client
}

func (c *client) try(address string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	res, err := c.http.Post(address, "application/json", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("%s: %s: %s", address, res.Status, answer)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer, out)
}

func (c *client) post(address string, body, out any) {
	c.t.Helper()
	if err := c.try(address, body, out); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) graphql(base, query string, variables map[string]any, out any) {
	c.t.Helper()
	var answer struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	c.post(base+"/graphql", map[string]any{"query": query, "variables": variables}, &answer)
	if len(answer.Errors) > 0 {
		c.t.Fatalf("%s: %v", query, answer.Errors)
	}
	if out != nil {
		if err := json.Unmarshal(answer.Data, out); err != nil {
			c.t.Fatal(err)
		}
	}
}

// follow subscribes to a drive. The function it returns waits for the next message.
func (c *client) follow(t *testing.T, base, drive string) func() []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, base+"/graphql", &websocket.DialOptions{HTTPClient: &http.Client{Jar: c.http.Jar}, Subprotocols: []string{"graphql-transport-ws"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	send := func(message map[string]any) {
		t.Helper()
		if err := wsjson.Write(ctx, conn, message); err != nil {
			t.Fatal(err)
		}
	}
	next := func(kind string) (payload json.RawMessage) {
		t.Helper()
		for {
			var m struct {
				Type    string
				Payload json.RawMessage
			}
			if err := wsjson.Read(ctx, conn, &m); err != nil {
				t.Fatal(err)
			}
			switch m.Type {
			case kind:
				return m.Payload
			case "ping":
				send(map[string]any{"type": "pong"})
			default:
				t.Fatalf("got %s: %s", m.Type, m.Payload)
			}
		}
	}
	send(map[string]any{"type": "connection_init"})
	next("connection_ack")
	send(map[string]any{"id": "1", "type": "subscribe", "payload": map[string]any{
		"query": `subscription($ids: [ID!]!) { rootsChanged(rootIds: $ids) }`, "variables": map[string]any{"ids": []string{drive}},
	}})
	return func() []string {
		t.Helper()
		var m struct {
			Data struct{ RootsChanged []string }
		}
		if err := json.Unmarshal(next("next"), &m); err != nil {
			t.Fatal(err)
		}
		return m.Data.RootsChanged
	}
}

// upload is a file on its way.
type upload struct {
	c            *client
	base, ticket string
	chunks       []map[string]string // as the commit wants them
}

func (c *client) plan(base, drive, name string, size int) (*upload, error) {
	var plan struct {
		Entries []struct{ Status, Ticket, Error string }
	}
	entry := map[string]any{"ref": "1", "kind": "file", "parent_id": drive, "name": name, "file_size": size}
	if err := c.try(base+"/api/files/uploadsession/init", map[string]any{"entries": []any{entry}}, &plan); err != nil {
		return nil, err
	}
	if e := plan.Entries[0]; e.Ticket == "" {
		return nil, errors.New(e.Error)
	}
	return &upload{c: c, base: base, ticket: plan.Entries[0].Ticket, chunks: make([]map[string]string, (size+chunkSize-1)/chunkSize)}, nil
}

// ask gets permission for a chunk. The URL is empty if the server has it already.
func (u *upload) ask(content []byte, i int) (chunk []byte, address string) {
	u.c.t.Helper()
	chunk = content[i*chunkSize : min((i+1)*chunkSize, len(content))]
	sum := sha256.Sum256(chunk)
	hash := hex.EncodeToString(sum[:])
	var answer struct {
		Uploads map[string]struct{ URL string }
		Items   []struct{ Receipts map[string]string }
	}
	u.c.post(u.base+"/api/files/uploadsession/chunks", map[string]any{"items": []any{
		map[string]any{"ticket": u.ticket, "hashes": []string{hash}, "contains_eof_chunk": i == len(u.chunks)-1},
	}}, &answer)
	u.chunks[i] = map[string]string{"hash": hash, "receipt": answer.Items[0].Receipts[hash]}
	return chunk, answer.Uploads[hash].URL
}

func (u *upload) put(address string, body io.Reader, size int) error {
	req, err := http.NewRequest(http.MethodPut, address, body)
	if err != nil {
		return err
	}
	req.ContentLength = int64(size)
	res, err := u.c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		answer, _ := io.ReadAll(res.Body)
		return fmt.Errorf("sending a chunk: %s: %s", res.Status, answer)
	}
	return nil
}

func (u *upload) send(content []byte, i int) {
	u.c.t.Helper()
	chunk, address := u.ask(content, i)
	if address == "" {
		return
	}
	if err := u.put(address, bytes.NewReader(chunk), len(chunk)); err != nil {
		u.c.t.Fatal(err)
	}
}

// sendSlowly returns once half of a chunk is sent. The other half follows after resume.
func (u *upload) sendSlowly(content []byte, i int) (resume func(), result chan error) {
	u.c.t.Helper()
	chunk, address := u.ask(content, i)
	if address == "" {
		u.c.t.Fatal("the chunk is there already")
	}
	// Straight to the engine, which the test may stop or kill.
	to, _ := url.Parse(address)
	address = u.base + to.RequestURI()
	r, w := io.Pipe()
	result = make(chan error, 1)
	go func() {
		err := u.put(address, r, len(chunk))
		r.CloseWithError(errors.New("the request is over"))
		result <- err
	}()
	if _, err := w.Write(chunk[:len(chunk)/2]); err != nil {
		u.c.t.Fatal(err)
	}
	return func() {
		w.Write(chunk[len(chunk)/2:])
		w.Close()
	}, result
}

// commit returns the ID of the file.
func (u *upload) commit() string {
	u.c.t.Helper()
	var answer struct {
		Results []struct {
			OK     bool
			FileID string `json:"file_id"`
			Error  string
		}
	}
	u.c.post(u.base+"/api/files/uploadsession/commit", map[string]any{"files": []any{map[string]any{"ticket": u.ticket, "chunks": u.chunks}}}, &answer)
	if !answer.Results[0].OK {
		u.c.t.Fatal(answer.Results[0].Error)
	}
	return answer.Results[0].FileID
}

func (c *client) download(base, file string) (content []byte) {
	c.t.Helper()
	var list struct {
		Entries []struct {
			Ticket string
			Size   int
		}
	}
	c.post(base+"/api/files/downloadsession/init", map[string]any{"items": []any{map[string]string{"id": file}}}, &list)
	for i, deadline := 0, time.Now().Add(time.Minute); len(content) < list.Entries[0].Size; {
		var answer struct {
			Items []struct {
				Chunks map[string]struct {
					URL string `json:"download_url"`
				}
			}
		}
		c.post(base+"/api/files/downloadsession/chunks", map[string]any{"items": []any{map[string]any{"ticket": list.Entries[0].Ticket, "indices": []int{i}}}}, &answer)
		chunk, ok := answer.Items[0].Chunks[fmt.Sprint(i)]
		if !ok { // a worker has to say that it arrived
			if time.Now().After(deadline) {
				c.t.Fatalf("chunk %d is still processing", i)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		res, err := c.http.Get(chunk.URL)
		if err != nil {
			c.t.Fatal(err)
		}
		part, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || len(part) == 0 {
			c.t.Fatalf("reading chunk %d: %s, %v", i, res.Status, err)
		}
		content = append(content, part...)
		i++
	}
	return content
}
