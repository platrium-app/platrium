package queue_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/awscloud"
	"platrium/internal/infra/awscloud/awstest"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/driver"
	"platrium/internal/infra/queue"
	"platrium/internal/secrets"
)

var theirKeys = map[string]string{"access_key": awstest.Keys.ID, "secret_key": awstest.Keys.Secret}

// newAWS returns a controller whose own queues are in memory, and an account of AWS.
func newAWS(t *testing.T) (*queue.Controller, *awstest.Cloud, func() *queue.Controller) {
	t.Helper()
	cloud, d := awstest.New(t, "files"), dbtest.New(t)
	open := func() *queue.Controller {
		b := queue.Config{Broker: "memory"}.Backends(false)
		b.Drivers[queue.SQS] = queue.SQSDriver{Account: awscloud.Account{Endpoint: cloud.URL}}
		c, err := queue.NewController(t.Context(), d, secrets.New("test"), "c1", b)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return open(), cloud, open
}

// bucketQueue is a queue of ours for the events of a bucket.
func bucketQueue(id string) queue.Registration {
	return queue.Registration{
		Owner: queue.Owner{Kind: "s3", ID: id}, Purpose: "events", JobGroup: "events", Driver: queue.SQS, Keys: theirKeys,
		Attributes: queue.Attributes{queue.SQSRegion: awstest.Region, queue.SQSSourceBucket: "files"},
	}
}

func only(t *testing.T, c *queue.Controller) queue.Registered {
	t.Helper()
	all, err := c.List(t.Context())
	if err != nil || len(all) != 1 {
		t.Fatalf("%d queues, %v", len(all), err)
	}
	return all[0]
}

// A server whose own queues are in memory still has one in SQS for each bucket. Its row
// is all that another server needs.
func TestAQueueForABucket(t *testing.T) {
	c, cloud, another := newAWS(t)
	for range 2 {
		if err := c.Register(t.Context(), bucketQueue("b1")); err != nil {
			t.Fatal(err)
		}
	}
	const name = "platrium-c1-s3_b1_events"
	if got := cloud.Queues(); len(got) != 1 || got[0] != name {
		t.Fatalf("queues %q", got)
	}
	if got := cloud.QueueAttribute(name, "MessageRetentionPeriod"); got != "1209600" {
		t.Errorf("messages are kept for %s seconds", got)
	}
	var policy struct {
		Statement []struct {
			Principal, Action, Resource any
			Condition                   map[string]map[string]string
		}
	}
	if err := json.Unmarshal([]byte(cloud.QueueAttribute(name, "Policy")), &policy); err != nil || len(policy.Statement) != 1 {
		t.Fatalf("policy %+v, %v", policy, err)
	}
	if s := policy.Statement[0]; s.Action != "sqs:SendMessage" || s.Condition["ArnEquals"]["aws:SourceArn"] != "arn:aws:s3:::files" || s.Condition["StringEquals"]["aws:SourceAccount"] != "123456789012" {
		t.Errorf("policy %+v", s)
	}

	other := another()
	r := only(t, other)
	if !r.OwnKeys() || r.Keys != nil || strings.Contains(strings.Join([]string{r.Attributes["url"], r.Attributes["region"], r.Attributes["source_bucket"]}, " "), awstest.Keys.Secret) {
		t.Errorf("registered %+v", r)
	}
	q, err := other.Open(t.Context(), r.Registration)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Check(t.Context(), r.Registration); err != nil {
		t.Errorf("checking: %v", err)
	}

	// Nobody would send an event again, so it is never given up on.
	mine, err := queue.SQSDriver{Account: cloud.Account()}.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := mine.Queue(name).Publish(t.Context(), []byte("event")); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		msgs, err := q.Receive(ctx, 1, time.Minute)
		cancel()
		if err != nil {
			t.Fatalf("after %d attempts: %v", i, err)
		}
		if err := q.Hide(t.Context(), msgs, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Publish(t.Context(), bucketQueue("b1"), []byte("x")); err == nil {
		t.Error("published to the queue of a bucket")
	}
}

func TestADeletedQueueIsMadeAgain(t *testing.T) {
	c, cloud, _ := newAWS(t)
	if err := c.Register(t.Context(), bucketQueue("b1")); err != nil {
		t.Fatal(err)
	}
	r := only(t, c)
	q, err := c.Open(t.Context(), r.Registration)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, func() { cloud.DeleteQueue("platrium-c1-s3_b1_events") })
	if _, err := q.Receive(t.Context(), 1, time.Minute); !errors.Is(err, queue.ErrGone) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Open(t.Context(), r.Registration); err != nil || cloud.QueueAttribute("platrium-c1-s3_b1_events", "Policy") == "" {
		t.Errorf("not made again with its policy: %v", err)
	}
}

func TestChangingTheKeysOfAQueue(t *testing.T) {
	c, cloud, another := newAWS(t)
	if err := c.Register(t.Context(), bucketQueue("b1")); err != nil {
		t.Fatal(err)
	}
	before := only(t, c)
	cloud.AllowKey(awstest.Keys.ID, false)
	if err := c.Check(t.Context(), before.Registration); err == nil || !strings.Contains(err.Error(), "AWS doesn't know this access key") {
		t.Errorf("checking with old keys: %v", err)
	}
	for _, keys := range []map[string]string{
		{"access_key": "AKIANEW"}, {"access_key": "AKIAWRONG", "secret_key": "x"}, {"access_key": "AKIANEW", "secret_key": "x", "url": "y"},
	} {
		if _, err := c.ChangeKeys(t.Context(), before.ID, keys); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%v: %v", keys, err)
		}
	}
	if !only(t, c).Equal(before.Registration) {
		t.Error("keys that don't work were saved")
	}
	cloud.AllowKey("AKIANEW", true)
	changed := c.Changed()
	if _, err := c.ChangeKeys(t.Context(), before.ID, map[string]string{"access_key": "AKIANEW", "secret_key": "x"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Error("workers weren't told")
	}
	after := only(t, another())
	if after.Equal(before.Registration) {
		t.Error("other workers can't notice the new keys")
	}
	if err := c.Check(t.Context(), after.Registration); err != nil {
		t.Errorf("checking with the new keys: %v", err)
	}

	ours := queue.Registration{Owner: queue.Owner{Kind: "job_group", ID: "g"}, Purpose: "runs"}
	if err := c.Register(t.Context(), ours); err != nil {
		t.Fatal(err)
	}
	r, _, err := c.Find(t.Context(), ours.Owner, ours.Purpose)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ChangeKeys(t.Context(), r.ID, theirKeys); !errors.Is(err, apperr.ErrConflict) || c.KeyFields(r.Registration) != nil {
		t.Errorf("a queue without its own keys: %v", err)
	}
}

func TestDeletingAQueue(t *testing.T) {
	c, cloud, _ := newAWS(t)
	r := bucketQueue("b1")
	if err := c.Register(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	cloud.Deny("DeleteQueue", true)
	if err := c.Delete(t.Context(), r.Owner, r.Purpose); err == nil {
		t.Error("it can't have been deleted")
	}
	if left := only(t, c); left.JobGroup != "" {
		t.Error("workers still read it, and would make it again")
	}
	cloud.Deny("DeleteQueue", false)
	for range 2 {
		if err := c.Delete(t.Context(), r.Owner, r.Purpose); err != nil {
			t.Error(err)
		}
	}
	if left, _ := c.List(t.Context()); len(left) != 0 || len(cloud.Queues()) != 0 {
		t.Errorf("left %+v, %q", left, cloud.Queues())
	}

	// One that an administrator made is only forgotten.
	r.External, r.Attributes = true, queue.Attributes{"url": cloud.MakeQueue("by-hand", ""), "region": awstest.Region}
	if err := c.Register(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), r.Owner, r.Purpose); err != nil || len(cloud.Queues()) != 1 {
		t.Errorf("%v, left %q", err, cloud.Queues())
	}
}

func TestSQSRefuses(t *testing.T) {
	b, err := queue.SQSDriver{Account: awstest.New(t).Account()}.For(nil, nil).(queue.SQSDriver).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	real := queue.SQSDriver{}
	real.Account.Region, real.Account.Keys = awstest.Region, awstest.Keys
	r, err := real.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for want, url := range map[string]string{
		"needs the URL": "", "is not the URL": "my-queue", "region eu-central-1": "https://sqs.us-east-1.amazonaws.com/123456789012/q",
		"not a FIFO": "https://sqs.eu-central-1.amazonaws.com/123456789012/q.fifo",
	} {
		if _, err := r.External(queue.Attributes{"url": url, "region": awstest.Region}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", url, err)
		}
	}
	if _, err := r.External(queue.Attributes{"url": "https://sqs.eu-central-1.amazonaws.com/123456789012/q", "region": awstest.Region}); err != nil {
		t.Error(err)
	}
	if err := b.Queue("missing").Check(t.Context()); err == nil {
		t.Error("a queue that isn't there can be reached")
	}
	for want, c := range map[string]queue.Config{
		"QUEUE_SQS_REGION is not set": {Broker: "sqs"}, "not a region": {Broker: "sqs", SQSRegion: "Frankfurt"},
		"belong together": {Broker: "sqs", SQSRegion: "eu-central-1", SQSAccessKey: "a"},
	} {
		if got := strings.Join(c.Check(), " "); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

var _ driver.Driver[queue.Broker] = queue.SQSDriver{}
