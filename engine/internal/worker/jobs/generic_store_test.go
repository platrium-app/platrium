package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"platrium/internal/api"
	"platrium/internal/apperr"
	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

func (s *setup) addGeneric(t *testing.T) string {
	t.Helper()
	id, err := s.b.Add(t.Context(), storage.Added{Type: storage.GenericStoreType, Settings: map[string]string{
		"endpoint": s.cloud.URL, "bucket": "files", "region": awstest.Region, "bucket_in": "path",
		"access_key": awstest.Keys.ID, "secret_key": awstest.Keys.Secret,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// allowWeb adds a CORS rule for the web app, as somebody does by hand.
func (s *setup) allowWeb(origin string) {
	s.cloud.Configure("files", "cors", `<CORSConfiguration><CORSRule><AllowedOrigin>`+origin+`</AllowedOrigin><AllowedMethod>GET</AllowedMethod><AllowedMethod>PUT</AllowedMethod>`+
		`<AllowedHeader>content-type</AllowedHeader><AllowedHeader>range</AllowedHeader><AllowedHeader>x-amz-checksum-sha256</AllowedHeader></CORSRule></CORSConfiguration>`)
}

// post sends something to the webhook, and returns the status of the answer.
func post(t *testing.T, url, token, body string) int {
	t.Helper()
	req := request(url, token, body)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func request(url, token, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.RequestURI = ""
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

// upload sends a chunk like a client does, and waits until it is recorded.
func (s *setup) upload(t *testing.T, id string, data []byte) {
	t.Helper()
	ctx := t.Context()
	hash := hashOf(data)
	ups, err := s.Storage.GenerateChunkUploadURLs(ctx, map[fsops.ChunkID]int64{chunkOf(hash): int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, ups[chunkOf(hash)].URL, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range ups[chunkOf(hash)].Headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%+v, %v", res, err)
	}
	res.Body.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		chunks, err := s.Chunks.GetChunks(ctx, []fsops.ChunkID{chunkOf(hash)})
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the chunk was never recorded: %v", err)
		}
		if c := chunks[chunkOf(hash)]; c != nil && c.StorageBackend == id {
			return
		}
	}
}

// This is the whole life of a storage that reports over HTTP, with a stand-in for one.
func TestAGenericStore(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	id := s.addGeneric(t)
	byHand := func(stepID string) storage.Status {
		return s.until(t, id, "at "+stepID, func(b storage.Status) bool { return step(b, stepID).State == storage.StepByHand })
	}
	got := byHand("events")
	address := s.url + storage.WebhookPath + id
	shown, _ := json.Marshal(step(got, "events").Instructions)
	if got.Webhook == nil || got.Webhook.URL != address || got.Webhook.TokenCreatedAt != nil ||
		strings.Count(string(shown), address) != 5 || strings.Count(string(shown), "{token}") != 5 || strings.Contains(string(shown), awstest.Keys.Secret) {
		t.Errorf("shows %+v and %s", got.Webhook, shown)
	}
	if err := s.b.CompleteStep(ctx, id, "events", nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("nobody can report without a token: %v", err)
	}
	lost, err := s.b.NewWebhookToken(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.b.NewWebhookToken(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s.cloud.Webhook(func(event string) *http.Request { return request(address, first, event) })
	if err := s.b.CompleteStep(ctx, id, "events", nil); err != nil {
		t.Fatal(err)
	}

	// The web app isn't allowed yet, which the server sees itself.
	byHand("cors")
	if err := s.b.CompleteStep(ctx, id, "cors", nil); !errors.Is(err, apperr.ErrInvalid) || !strings.Contains(err.Error(), "doesn't allow the web app") {
		t.Errorf("nothing was allowed: %v", err)
	}
	s.allowWeb("https://other.example")
	if err := s.b.CompleteStep(ctx, id, "cors", nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("another website was allowed: %v", err)
	}
	s.allowWeb(s.url)
	if err := s.b.CompleteStep(ctx, id, "cors", nil); err != nil {
		t.Fatal(err)
	}
	s.until(t, id, "connected", in(storage.StateConnected))
	if left := s.cloud.Objects("files"); len(left) != 0 {
		t.Errorf("the test left %q", left)
	}

	// Chunks go there, and are known by their events.
	if err := s.b.SetEnabled(ctx, "default", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	s.upload(t, id, []byte("one"))

	// Only the storage may report.
	event := `{"Records":[{"eventName":"s3:ObjectCreated:Put","s3":{"bucket":{"name":"other"},"object":{"key":"chunk/a"}}}]}`
	for what, c := range map[string]struct {
		url, token, body string
		want             int
	}{
		"no token":              {address, "", event, 401},
		"a wrong token":         {address, "plw_wrong", event, 401},
		"a token never used":    {address, lost, event, 401},
		"another backend":       {s.url + storage.WebhookPath + "default", first, event, 401},
		"a wrong token in it":   {address + "/plw_wrong", "", event, 401},
		"another bucket":        {address, first, event, 200},
		"a token in the path":   {address + "/" + first, "", event, 200},
		"many at once":          {address, first, `{"Records":[` + strings.Repeat(`{"eventName":"ObjectCreated:Put","requestParameters":{"sourceIPAddress":"`+strings.Repeat("1", 3000)+`"},"s3":{"bucket":{"name":"files"},"object":{"key":"test/x"}}},`, 99) + `{}]}`, 200},
		"a test event":          {address, first, `{"Service":"SeaweedFS","Event":"s3:TestEvent","Bucket":"files"}`, 200},
		"no event":              {address, first, "hello", 400},
		"something far too big": {address, first, strings.Repeat("a", api.MaxStorageEvents+1), 413},
	} {
		if status := post(t, c.url, c.token, c.body); status != c.want {
			t.Errorf("%s: %d, want %d", what, status, c.want)
		}
	}
	if log := s.logged(); !strings.Contains(log, address[len(s.url):]) || strings.Contains(log, "plw_") {
		t.Errorf("the log has %s", log)
	}

	// A new token replaces the old one once the storage has it.
	second, err := s.b.NewWebhookToken(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !s.get(t, id).Webhook.Replacing {
		t.Error("nobody can see that the old token is still used")
	}
	s.upload(t, id, []byte("two"))
	s.cloud.Webhook(func(event string) *http.Request { return request(address+"/"+second, "", event) })
	s.upload(t, id, []byte("three"))
	if status := post(t, address, first, event); status != 401 || s.get(t, id).Webhook.Replacing {
		t.Errorf("the old token still works: %d", status)
	}

	// If the queue can't take an event, the storage has to send it again.
	stopped, stop := context.WithCancel(ctx)
	stop()
	mine := strings.NewReplacer("other", "files", "chunk/a", "test/x").Replace(event)
	if err := s.b.Report(stopped, id, second, []byte(mine)); err == nil {
		t.Error("an event was lost")
	}

	// The queue goes with the backend.
	if err := errors.Join(s.b.SetEnabled(ctx, "default", true), s.b.SetEnabled(ctx, id, false)); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, id); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("files were lost: %v", err)
	}
	if err := s.DB.StorageBackend.UpdateOneID(id).SetUploadsUntil(time.Now().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"one", "two", "three"} {
		s.forgetChunk(t, id, hashOf([]byte(data)))
	}
	if err := s.b.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	s.untilGone(t, id)
	if status := post(t, address, second, event); status != 401 {
		t.Errorf("a backend that is gone answered %d", status)
	}
	if _, err := s.b.NewWebhookToken(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("a disk got a token: %v", err)
	}
}

// Such a product would let anybody who may upload break files, so it can't be used.
func TestAStoreThatTakesWrongBytes(t *testing.T) {
	s := newSetup(t)
	s.cloud.TakesWrongBytes = true
	s.allowWeb(s.url)
	id := s.addGeneric(t)
	s.until(t, id, "at events", func(b storage.Status) bool { return step(b, "events").State == storage.StepByHand })
	if _, err := s.b.NewWebhookToken(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := s.b.CompleteStep(t.Context(), id, "events", nil); err != nil {
		t.Fatal(err)
	}
	got := s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	if at := step(got, "test"); step(got, "cors").State != storage.StepDone || !strings.Contains(at.Message, "wrong content") {
		t.Errorf("failed as %+v", got.Steps)
	}
	if left := s.cloud.Objects("files"); len(left) != 0 {
		t.Errorf("the test left %q", left)
	}
}
