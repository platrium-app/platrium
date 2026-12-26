package jobs

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
)

func s3Values() map[string]string {
	return map[string]string{"bucket": "files", "region": awstest.Region, "access_key": awstest.Keys.ID, "secret_key": awstest.Keys.Secret}
}

func (s *setup) addS3(t *testing.T, byHand bool) string {
	t.Helper()
	id, err := s.b.Add(t.Context(), storage.Added{Type: storage.S3Type, Settings: s3Values(), ByHand: byHand})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// remove disables a backend and starts to remove it.
func (s *setup) remove(t *testing.T, id string) {
	t.Helper()
	if err := errors.Join(s.b.SetEnabled(t.Context(), id, false), s.b.Remove(t.Context(), id)); err != nil {
		t.Fatal(err)
	}
}

const (
	othersNotification = `<TopicConfiguration><Id>theirs</Id><Topic>arn:aws:sns:eu-central-1:123456789012:t</Topic><Event>s3:ObjectRemoved:*</Event></TopicConfiguration>`
	othersBridge       = `<EventBridgeConfiguration></EventBridgeConfiguration>`
	othersRule         = `<CORSRule><ID>theirs</ID><AllowedMethod>GET</AllowedMethod><AllowedOrigin>https://other.example</AllowedOrigin></CORSRule>`
)

// This is the whole life of a bucket, from the setup to the removal, next to what others
// have configured in it.
func TestABucketOfS3(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	s.cloud.Configure("files", "notification", `<NotificationConfiguration>`+othersNotification+othersBridge+`</NotificationConfiguration>`)
	s.cloud.Configure("files", "cors", `<CORSConfiguration>`+othersRule+`</CORSConfiguration>`)
	s.cloud.Configure("files", "versioning", `<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>`)
	id := s.addS3(t, false)
	got := s.until(t, id, "connected", in(storage.StateConnected))
	if w := step(got, "check").Warnings; len(w) != 1 || !strings.Contains(w[0], "Versioning") {
		t.Errorf("warned of %q", w)
	}
	if left := s.cloud.Objects("files"); len(left) != 0 {
		t.Errorf("the test left %q", left)
	}
	notification, cors := s.cloud.Configured("files", "notification"), s.cloud.Configured("files", "cors")
	for _, want := range []string{"theirs", "EventBridgeConfiguration", "platrium-" + id + "-chunk", "platrium-" + id + "-test", "chunk/"} {
		if !strings.Contains(notification, want) {
			t.Errorf("the notifications don't have %s: %s", want, notification)
		}
	}
	for _, want := range []string{"https://other.example", "https://files.example<", "x-amz-checksum-sha256"} {
		if !strings.Contains(cors, want) {
			t.Errorf("the CORS rules don't have %s: %s", want, cors)
		}
	}

	// A chunk goes there, and is known by its event.
	if err := s.b.SetEnabled(ctx, "default", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	data := []byte("in the bucket")
	ups, err := s.Storage.GenerateChunkUploadURLs(ctx, map[string]int64{hashOf(data): int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	up := ups[hashOf(data)]
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, up.URL, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range up.Headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%+v, %v", res, err)
	}
	res.Body.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		chunks, err := s.Chunks.GetChunks(ctx, []string{hashOf(data)})
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the chunk was never recorded: %v", err)
		}
		if c := chunks[hashOf(data)]; c != nil && c.StorageBackend == id {
			break
		}
	}

	// It can't go while something is in it, or may still arrive.
	if err := errors.Join(s.b.SetEnabled(ctx, "default", true), s.b.SetEnabled(ctx, id, false)); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, id); !errors.Is(err, apperr.ErrConflict) || !strings.Contains(err.Error(), "still files") {
		t.Errorf("files were lost: %v", err)
	}
	// A record that can't be read may be about a file in it.
	record := kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: hashOf(data)}
	if err := s.kv.WriteTx(ctx, func(tx kvstore.Tx) error { return tx.Set(record, []byte("broken")) }); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, id); err == nil {
		t.Error("removed, although nobody knows what is in it")
	}
	if err := s.kv.WriteTx(ctx, func(tx kvstore.Tx) error { return tx.Delete(record) }); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, id); !errors.Is(err, apperr.ErrConflict) || !strings.Contains(err.Error(), "hours") {
		t.Errorf("an upload could still come: %v", err)
	}
	if err := s.DB.StorageBackend.UpdateOneID(id).SetUploadsUntil(time.Now().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	// Without the permission, it says what would stay behind, and can go on later.
	s.cloud.Deny("DELETE cors", true)
	s.cloud.Deny("PUT cors", true)
	if err := s.b.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	got = s.until(t, id, "failed", in(storage.StateDeprovisioningFailed))
	if len(got.Teardown) != 3 || got.Teardown[0].State != storage.StepDone || got.Teardown[1].State != storage.StepFailed || got.Teardown[1].Message == "" {
		t.Errorf("failed as %+v", got.Teardown)
	}
	if len(got.Leaves) != 2 || !strings.Contains(got.Leaves[0], "CORS") || len(got.Stays) != 1 {
		t.Errorf("leaves %q, and %q stay", got.Leaves, got.Stays)
	}
	if err := s.b.SetEnabled(ctx, id, true); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("it was enabled: %v", err)
	}
	s.cloud.Deny("PUT cors", false)
	if err := s.b.Retry(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	s.untilGone(t, id)
	notification, cors = s.cloud.Configured("files", "notification"), s.cloud.Configured("files", "cors")
	if strings.Contains(notification+cors, "platrium") || !strings.Contains(notification, "theirs") || !strings.Contains(notification, "EventBridge") || !strings.Contains(cors, "other.example") {
		t.Errorf("left the bucket with %s and %s", notification, cors)
	}
	if q := s.cloud.Queues(); len(q) != 0 {
		t.Errorf("left the queues %q", q)
	}
	if o := s.cloud.Objects("files"); len(o) != 1 {
		t.Errorf("the bucket has %q", o)
	}
}

func TestABucketSetUpByHand(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	id := s.addS3(t, true)
	at := func(stepID string) storage.StepStatus {
		return step(s.until(t, id, "at "+stepID, func(b storage.Status) bool { return step(b, stepID).State == storage.StepByHand }), stepID)
	}
	asked := at("queue")
	for _, i := range asked.Instructions {
		if strings.Contains(i.Text+i.Code, awstest.Keys.Secret) {
			t.Error("the instructions have the secret")
		}
	}
	complete := func(stepID string, entered map[string]string) error {
		return s.b.CompleteStep(ctx, id, stepID, entered)
	}
	if err := complete("queue", map[string]string{"queue_url": s.cloud.URL + "/1/none", "queue_keys": "same"}); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("there is no such queue: %v", err)
	}
	address := s.cloud.MakeQueue("by-hand", asked.Instructions[1].Code)
	other := map[string]string{"queue_url": address, "queue_keys": "other", "queue_access_key": "AKIAQUEUE", "queue_secret_key": secretKey}
	if err := complete("queue", other); !errors.Is(err, apperr.ErrInvalid) || strings.Contains(err.Error(), secretKey) {
		t.Errorf("keys that AWS doesn't know: %v", err)
	}
	s.cloud.AllowKey("AKIAQUEUE", true)
	if err := complete("queue", other); err != nil {
		t.Fatal(err)
	}
	if got := at("notify"); got.Instructions[1].Code != address {
		t.Errorf("the queue is %q", got.Instructions[1].Code)
	}
	s.cloud.Configure("files", "notification", `<NotificationConfiguration><QueueConfiguration><Id>mine</Id><Queue>`+awstest.ARN("by-hand")+
		`</Queue><Event>s3:ObjectCreated:*</Event><Filter><S3Key><FilterRule><Name>prefix</Name><Value></Value></FilterRule></S3Key></Filter></QueueConfiguration></NotificationConfiguration>`)
	if err := complete("notify", nil); err != nil {
		t.Fatal(err)
	}
	at("cors")
	if err := complete("cors", nil); err != nil {
		t.Fatal(err)
	}
	s.until(t, id, "connected", in(storage.StateConnected))

	// Its queue has keys of its own from then on.
	list, err := s.queues.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var queueID string
	for _, q := range list {
		if q.Owner.ID == id {
			queueID = q.ID
			if !q.External || !q.OwnKeys() {
				t.Errorf("registered %+v", q)
			}
		}
	}
	s.cloud.AllowKey("AKIANEW", true)
	if _, err := s.queues.ChangeKeys(ctx, queueID, map[string]string{"access_key": "AKIANEW", "secret_key": "x"}); err != nil {
		t.Fatal(err)
	}
	s.cloud.AllowKey("AKIAQUEUE", false)
	if err := s.b.ChangeKeys(ctx, id, map[string]string{"access_key": "AKIANEW", "secret_key": awstest.Keys.Secret}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range list {
		if q.Owner.ID == id {
			now, _, err := s.queues.Find(ctx, q.Owner)
			if err != nil || s.queues.Check(ctx, now.Registration) != nil {
				t.Errorf("opening the storage again put back the old keys of the queue: %v", err)
			}
		}
	}

	// Nothing of it was made by the server, so all of it stays.
	s.remove(t, id)
	s.untilGone(t, id)
	if q := s.cloud.Queues(); len(q) != 1 || !strings.Contains(s.cloud.Configured("files", "notification"), "mine") {
		t.Errorf("queues %q", q)
	}
}

func TestTheSetupOfABucketFails(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	s.cloud.AllowKey(awstest.Keys.ID, false)
	id := s.addS3(t, false)
	failed := func(stepID, why string) {
		t.Helper()
		s.until(t, id, "failed with "+why, func(b storage.Status) bool {
			return b.State == storage.StateProvisioningFailed && strings.Contains(step(b, stepID).Message, why)
		})
	}
	failed("check", "AWS doesn't know this access key")
	s.cloud.AllowKey(awstest.Keys.ID, true)
	values := s3Values()
	values["bucket"] = "nowhere"
	if err := s.b.Reconfigure(ctx, id, values, false); err != nil {
		t.Fatal(err)
	}
	failed("check", "there is no bucket called nowhere")
	s.cloud.Deny("CreateQueue", true)
	if err := s.b.Reconfigure(ctx, id, s3Values(), false); err != nil {
		t.Fatal(err)
	}
	failed("queue", "sqs:CreateQueue")
	s.cloud.Deny("CreateQueue", false)
	s.cloud.Deny("PUT cors", true)
	if err := s.b.Retry(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	failed("cors", "PUT cors")

	// Removed half way, only what was made is undone.
	if err := s.b.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	s.untilGone(t, id)
	if q := s.cloud.Queues(); len(q) != 0 || strings.Contains(s.cloud.Configured("files", "notification"), "platrium") {
		t.Errorf("left %q", q)
	}
}

func TestRemovingAnyway(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	id := s.add(t, "removing", false)
	s.until(t, id, "connected", in(storage.StateConnected))
	if err := s.b.RemoveAnyway(ctx, id); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("nobody tried to clean up: %v", err)
	}
	s.remove(t, id)
	got := s.until(t, id, "failed", in(storage.StateDeprovisioningFailed))
	if len(got.Leaves) != 1 || !strings.Contains(got.Leaves[0], "queue") {
		t.Errorf("leaves %q", got.Leaves)
	}
	for _, do := range []error{s.b.Remove(ctx, id), s.b.Reconfigure(ctx, id, fakeValues("nothing"), false)} {
		if !errors.Is(do, apperr.ErrConflict) {
			t.Errorf("it is being removed: %v", do)
		}
	}
	if err := s.b.RemoveAnyway(ctx, id); err != nil {
		t.Fatal(err)
	}
	s.untilGone(t, id)
}

// A server that died in the middle of a removal left the backend like this.
func TestTheRemovalSurvivesACrash(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "nothing", false)
	s.until(t, id, "connected", in(storage.StateConnected))
	old := time.Now().UTC().Add(-time.Hour)
	if err := s.DB.StorageBackend.UpdateOneID(id).SetState(string(storage.StateDeprovisioning)).SetRunID("dead").
		SetRunningUntil(old).SetUpdatedAt(old).AddVersion(1).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.untilGone(t, id)
}

func TestChangingTheKeysOfStorage(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	id := s.addS3(t, false)
	s.until(t, id, "connected", in(storage.StateConnected))
	before, err := s.DB.StorageBackend.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for what, keys := range map[string]map[string]string{
		"unknown to AWS": {"access_key": "AKIAWRONG", "secret_key": "x"}, "half": {"access_key": "AKIANEW"},
		"more than keys": {"access_key": awstest.Keys.ID, "secret_key": "x", "bucket": "b"},
	} {
		if err := s.b.ChangeKeys(ctx, id, keys); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if row, err := s.DB.StorageBackend.Get(ctx, id); err != nil || row.Secrets != before.Secrets {
		t.Errorf("keys that don't work were saved: %v", err)
	}
	s.cloud.AllowKey("AKIANEW", true)
	if err := s.b.ChangeKeys(ctx, id, map[string]string{"access_key": "AKIANEW", "secret_key": awstest.Keys.Secret}); err != nil {
		t.Fatal(err)
	}
	if got := s.get(t, id); got.Settings["access_key"] != "AKIANEW" || got.Settings["bucket"] != "files" {
		t.Errorf("changed to %+v", got.Settings)
	}
	if left := s.cloud.Objects("files"); len(left) != 0 {
		t.Errorf("trying the keys left %q", left)
	}
	if err := s.b.ChangeKeys(ctx, "default", nil); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("a folder has no keys: %v", err)
	}
}

// Somebody deleted the queue at AWS. Its name stays the same, so the bucket still sends
// there once it is back.
func TestADeletedQueueOfABucketComesBack(t *testing.T) {
	s := newSetup(t)
	id := s.addS3(t, false)
	s.until(t, id, "connected", in(storage.StateConnected))
	name := s.cloud.Queues()[0]
	s.cloud.DeleteQueue(name)
	for deadline := time.Now().Add(20 * time.Second); len(s.cloud.Queues()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it was never made again")
		}
	}
	b, _ := s.Storage.GetActiveBackend(id)
	s.waitRecorded(t, putChunk(t, b, id, []byte("after that")))
}
