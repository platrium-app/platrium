package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"platrium/internal/connectors/awscloud"
	"platrium/internal/framework/driver"
	"platrium/internal/framework/form"
)

// SQS is the name of the driver for Amazon SQS.
const SQS = "sqs"

// What a queue in SQS is registered with.
const (
	SQSURL    = "url"
	SQSRegion = "region"
	// SQSARN is how other services of AWS name the queue.
	SQSARN = "arn"
	// SQSSourceBucket is the S3 bucket that may send to a queue of ours, if there is one.
	SQSSourceBucket = "source_bucket"
)

const (
	// sqsRetention is the longest that SQS keeps a message.
	sqsRetention = 14 * 24 * time.Hour
	// sqsPoll is how long one request waits for messages, which is the longest there is.
	sqsPoll = 20 * time.Second
	// sqsMaxHide is the longest that SQS hides a message.
	sqsMaxHide = 12 * time.Hour
	// sqsBatch is how many messages fit in one request.
	sqsBatch = 10
	// sqsParallel is how many requests at most collect the messages for one Receive.
	sqsParallel = 10
)

// SQSDriver keeps queues in Amazon SQS. The zero value of everything but Account is that
// of a queue of our own.
type SQSDriver struct {
	Account awscloud.Account
	// SourceBucket may send to the queues that are made.
	SourceBucket string
}

// Shareable implements driver.Kind.
func (SQSDriver) Shareable() bool { return true }

// Check implements driver.Driver.
func (d SQSDriver) Check() []string {
	if d.Account.Region == "" {
		return []string{"QUEUE_SQS_REGION is not set."}
	}
	if err := d.Account.Check(); err != nil {
		return []string{"The settings of SQS can't be used: " + err.Error() + "."}
	}
	return nil
}

// KeyFields implements Keyed.
func (SQSDriver) KeyFields() []form.Field { return sqsKeyFields }

var sqsKeyFields = form.Of[awscloud.Keys]()

// For implements Keyed.
func (d SQSDriver) For(a Attributes, keys map[string]string) driver.Driver[Broker] {
	if region := a[SQSRegion]; region != "" {
		d.Account.Region = region
	}
	if len(keys) > 0 {
		d.Account.Keys = form.Into[awscloud.Keys](keys)
	}
	d.SourceBucket = a[SQSSourceBucket]
	return d
}

// Open implements driver.Driver.
func (d SQSDriver) Open(ctx context.Context) (Broker, error) {
	c, err := d.Account.Config(ctx)
	if err != nil {
		return nil, err
	}
	return &sqsBroker{client: sqs.NewFromConfig(c), driver: d}, nil
}

type sqsBroker struct {
	client *sqs.Client
	driver SQSDriver
	urls   sync.Map // of our queues, by name
}

// Queue implements Broker.
func (b *sqsBroker) Queue(name string) Queue { return &sqsQueue{sqsBroker: b, name: name} }

// External implements Broker. It needs the URL of the queue and its region.
func (b *sqsBroker) External(a Attributes) (Queue, error) {
	for name := range a {
		if name != SQSURL && name != SQSRegion {
			return nil, fmt.Errorf("a queue in SQS has no attribute %q", name)
		}
	}
	region := b.driver.Account.Region
	u, err := url.Parse(a[SQSURL])
	switch {
	case a[SQSURL] == "" || a[SQSRegion] == "":
		return nil, errors.New("it needs the URL and the region of the queue")
	case err != nil || u.Host == "" || strings.Count(strings.Trim(u.Path, "/"), "/") != 1:
		return nil, fmt.Errorf("%q is not the URL of a queue. One looks like https://sqs.%s.amazonaws.com/123456789012/my-queue", a[SQSURL], region)
	case b.driver.Account.Endpoint == "" && !strings.HasPrefix(u.Host, "sqs."+region+"."):
		return nil, fmt.Errorf("the queue must be in the region %s, and its URL says otherwise", region)
	case strings.HasSuffix(u.Path, ".fifo"):
		return nil, errors.New("it must be a standard queue, and not a FIFO queue")
	}
	return &sqsQueue{sqsBroker: b, external: a[SQSURL]}, nil
}

type sqsQueue struct {
	*sqsBroker
	name     string
	external string // the URL of a queue of somebody else
}

// feeds says whether somebody else sends the messages. They are never given up on, since
// nobody would send them again. SQS deletes them after 14 days.
func (q *sqsQueue) feeds() bool { return q.external != "" || q.driver.SourceBucket != "" }

// address returns the URL.
func (q *sqsQueue) address(ctx context.Context) (*string, error) {
	if q.external != "" {
		return &q.external, nil
	}
	if u, ok := q.urls.Load(q.name); ok {
		return u.(*string), nil
	}
	out, err := q.client.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: &q.name})
	if err != nil {
		return nil, err
	}
	q.urls.Store(q.name, out.QueueUrl)
	return out.QueueUrl, nil
}

func gone(err error) bool {
	var missing *types.QueueDoesNotExist
	return errors.As(err, &missing)
}

// Create implements Queue.
func (q *sqsQueue) Create(ctx context.Context) (Attributes, error) {
	if q.external != "" {
		return nil, errors.New("somebody else made it")
	}
	q.urls.Delete(q.name) // it may have been deleted
	address, err := q.address(ctx)
	if gone(err) {
		var made *sqs.CreateQueueOutput
		made, err = q.client.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: &q.name, Attributes: map[string]string{
			string(types.QueueAttributeNameMessageRetentionPeriod): seconds(sqsRetention),
		}})
		if err == nil {
			address = made.QueueUrl
			// AWS wants that before the first use.
			if err = sleep(ctx, time.Second); err == nil {
				q.urls.Store(q.name, address)
			}
		}
	}
	if err != nil {
		return nil, awscloud.Explain(err)
	}
	arn, err := q.settle(ctx, address)
	if err != nil {
		return nil, awscloud.Explain(err)
	}
	a := Attributes{SQSURL: *address, SQSRegion: q.driver.Account.Region, SQSARN: arn}
	if q.driver.SourceBucket != "" {
		a[SQSSourceBucket] = q.driver.SourceBucket
	}
	return a, nil
}

func seconds(d time.Duration) string { return strconv.Itoa(int(d / time.Second)) }

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// settle returns the ARN of the queue, and lets the bucket send to it, if it has one.
func (q *sqsQueue) settle(ctx context.Context, address *string) (arn string, err error) {
	out, err := q.client.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: address, AttributeNames: []types.QueueAttributeName{types.QueueAttributeNameQueueArn, types.QueueAttributeNamePolicy},
	})
	if err != nil {
		return "", err
	}
	arn = out.Attributes[string(types.QueueAttributeNameQueueArn)]
	if q.driver.SourceBucket == "" {
		return arn, nil
	}
	policy, err := SQSPolicy(arn, q.driver.SourceBucket)
	if err != nil {
		return "", err
	}
	var has, wants any
	if json.Unmarshal([]byte(out.Attributes[string(types.QueueAttributeNamePolicy)]), &has) == nil &&
		json.Unmarshal([]byte(policy), &wants) == nil && reflect.DeepEqual(has, wants) {
		return arn, nil
	}
	_, err = q.client.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{
		QueueUrl: address, Attributes: map[string]string{string(types.QueueAttributeNamePolicy): policy},
	})
	return arn, err
}

// SQSPolicy lets a bucket send to a queue. The bucket has to be in the account of the
// queue: if it was deleted, somebody else could take its name.
func SQSPolicy(queueARN, bucket string) (string, error) {
	parts := strings.Split(queueARN, ":") // arn:aws:sqs:region:account:name
	if len(parts) != 6 {
		return "", fmt.Errorf("%q is not the ARN of a queue", queueARN)
	}
	raw, err := json.MarshalIndent(map[string]any{
		"Version": "2012-10-17",
		"Statement": []any{map[string]any{
			"Effect": "Allow", "Principal": map[string]string{"Service": "s3.amazonaws.com"},
			"Action": "sqs:SendMessage", "Resource": queueARN,
			"Condition": map[string]any{
				"ArnEquals":    map[string]string{"aws:SourceArn": "arn:" + parts[1] + ":s3:::" + bucket},
				"StringEquals": map[string]string{"aws:SourceAccount": parts[4]},
			},
		}},
	}, "", "  ")
	return string(raw), err
}

// Stats implements Queue.
func (q *sqsQueue) Stats(ctx context.Context) (Stats, error) {
	address, err := q.address(ctx)
	var out *sqs.GetQueueAttributesOutput
	if err == nil {
		out, err = q.client.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{QueueUrl: address, AttributeNames: []types.QueueAttributeName{
			types.QueueAttributeNameApproximateNumberOfMessages, types.QueueAttributeNameApproximateNumberOfMessagesNotVisible,
			types.QueueAttributeNameApproximateNumberOfMessagesDelayed,
		}})
	}
	if gone(err) {
		return Stats{}, nil
	}
	if err != nil {
		return Stats{}, awscloud.Explain(err)
	}
	var s Stats
	for name, value := range out.Attributes {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return Stats{}, fmt.Errorf("SQS says that %s is %q", name, value)
		}
		if name == string(types.QueueAttributeNameApproximateNumberOfMessages) {
			s.Waiting += n
		} else {
			s.Hidden += n
		}
	}
	return s, nil
}

// Delete implements Queue.
func (q *sqsQueue) Delete(ctx context.Context) error {
	if q.external != "" {
		return errors.New("somebody else made it")
	}
	address, err := q.address(ctx)
	if err == nil {
		_, err = q.client.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: address})
	}
	q.urls.Delete(q.name)
	if gone(err) {
		return nil
	}
	return awscloud.Explain(err)
}

// Check implements Queue.
func (q *sqsQueue) Check(ctx context.Context) error {
	address, err := q.address(ctx)
	if err == nil {
		_, err = q.client.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
			QueueUrl: address, AttributeNames: []types.QueueAttributeName{types.QueueAttributeNameQueueArn},
		})
	}
	if err == nil && q.feeds() {
		// Messages stay visible, but this counts as an attempt. So it is only done where
		// attempts don't matter.
		_, err = q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: address, MaxNumberOfMessages: 1, VisibilityTimeout: 0})
	}
	return awscloud.Explain(err)
}

// Publish implements Queue.
func (q *sqsQueue) Publish(ctx context.Context, body []byte) error {
	if q.external != "" {
		return errors.New("somebody else made it, so nothing is published there")
	}
	send := func() error {
		address, err := q.address(ctx)
		if err == nil {
			_, err = q.client.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: address, MessageBody: aws.String(string(body))})
		}
		return err
	}
	err := send()
	if gone(err) {
		if _, err = q.Create(ctx); err == nil {
			err = send()
		}
	}
	return awscloud.Explain(err)
}

// PublishAndWait implements Queue. SQS has a message once it said so.
func (q *sqsQueue) PublishAndWait(ctx context.Context, body []byte) error {
	return q.Publish(ctx, body)
}

// Receive implements Queue.
func (q *sqsQueue) Receive(ctx context.Context, limit int, hide time.Duration, attempts int) ([]Message, error) {
	for {
		msgs, err := q.receive(ctx, limit, hide, sqsPoll)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if gone(err) && q.external == "" {
			q.urls.Delete(q.name)
			return nil, ErrGone
		}
		if err != nil {
			return nil, awscloud.Explain(err)
		}
		// A full answer says that there is more.
		if more := min((limit-len(msgs)+sqsBatch-1)/sqsBatch, sqsParallel); len(msgs) == sqsBatch && more > 0 {
			msgs = append(msgs, q.collect(ctx, more, limit-len(msgs), hide)...)
		}
		if msgs = q.giveUp(ctx, msgs, attempts); len(msgs) > 0 {
			return msgs, nil
		}
	}
}

// receive does one request.
func (q *sqsQueue) receive(ctx context.Context, limit int, hide, wait time.Duration) ([]Message, error) {
	// A connection that died must not keep a reader for good.
	ctx, cancel := context.WithTimeout(ctx, wait+15*time.Second)
	defer cancel()
	address, err := q.address(ctx)
	if err != nil {
		return nil, err
	}
	out, err := q.client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl: address, MaxNumberOfMessages: int32(min(limit, sqsBatch)), WaitTimeSeconds: int32(wait / time.Second),
		VisibilityTimeout:           max(hideSeconds(hide), 1),
		MessageSystemAttributeNames: []types.MessageSystemAttributeName{types.MessageSystemAttributeNameApproximateReceiveCount, types.MessageSystemAttributeNameSentTimestamp},
	})
	if err != nil {
		return nil, err
	}
	msgs := make([]Message, len(out.Messages))
	for i, m := range out.Messages {
		attempt, _ := strconv.Atoi(m.Attributes[string(types.MessageSystemAttributeNameApproximateReceiveCount)])
		msgs[i] = Message{ID: aws.ToString(m.MessageId), Body: []byte(aws.ToString(m.Body)), Attempt: max(attempt, 1), receipt: aws.ToString(m.ReceiptHandle)}
		if ms, err := strconv.ParseInt(m.Attributes[string(types.MessageSystemAttributeNameSentTimestamp)], 10, 64); err == nil {
			msgs[i].Sent = time.UnixMilli(ms)
		}
	}
	return msgs, nil
}

func hideSeconds(d time.Duration) int32 {
	return int32((min(d, sqsMaxHide) + time.Second - 1) / time.Second)
}

// collect takes what is there right now, with several requests at once.
func (q *sqsQueue) collect(ctx context.Context, requests, limit int, hide time.Duration) []Message {
	var (
		mu  sync.Mutex
		all []Message
		wg  sync.WaitGroup
	)
	for i := range requests {
		wg.Go(func() {
			// If one fails, the next Receive finds out.
			msgs, err := q.receive(ctx, min(limit-i*sqsBatch, sqsBatch), hide, 0)
			if err == nil {
				mu.Lock()
				all = append(all, msgs...)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return all
}

// giveUp removes messages of ours that failed too often.
func (q *sqsQueue) giveUp(ctx context.Context, msgs []Message, attempts int) []Message {
	if attempts == 0 || q.feeds() {
		return msgs
	}
	var bad []Message
	msgs = slices.DeleteFunc(msgs, func(m Message) bool {
		if m.Attempt <= attempts {
			return false
		}
		bad = append(bad, m)
		return true
	})
	if len(bad) > 0 {
		log.Printf("queue: giving up on %d messages in %s after %d attempts", len(bad), q.name, attempts)
		if err := q.Done(ctx, bad); err != nil {
			log.Printf("queue: %v", err)
		}
	}
	return msgs
}

// Hide implements Queue.
func (q *sqsQueue) Hide(ctx context.Context, msgs []Message, d time.Duration) error {
	address, err := q.address(ctx)
	if err != nil {
		return awscloud.Explain(err)
	}
	return inBatches(msgs, func(batch []Message) error {
		in := &sqs.ChangeMessageVisibilityBatchInput{QueueUrl: address}
		for i, m := range batch {
			in.Entries = append(in.Entries, types.ChangeMessageVisibilityBatchRequestEntry{
				Id: aws.String(strconv.Itoa(i)), ReceiptHandle: &m.receipt, VisibilityTimeout: hideSeconds(d),
			})
		}
		out, err := q.client.ChangeMessageVisibilityBatch(ctx, in)
		if err != nil {
			return err
		}
		return refused(out.Failed)
	})
}

// Done implements Queue.
func (q *sqsQueue) Done(ctx context.Context, msgs []Message) error {
	address, err := q.address(ctx)
	if err != nil {
		return awscloud.Explain(err)
	}
	return inBatches(msgs, func(batch []Message) error {
		in := &sqs.DeleteMessageBatchInput{QueueUrl: address}
		for i, m := range batch {
			in.Entries = append(in.Entries, types.DeleteMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), ReceiptHandle: &m.receipt})
		}
		out, err := q.client.DeleteMessageBatch(ctx, in)
		if err != nil {
			return err
		}
		return refused(out.Failed)
	})
}

// inBatches does something with all messages, and goes on after a failure.
func inBatches(msgs []Message, do func([]Message) error) error {
	var failed []error
	for batch := range slices.Chunk(msgs, sqsBatch) {
		failed = append(failed, awscloud.Explain(do(batch)))
	}
	return errors.Join(failed...)
}

func refused(failed []types.BatchResultErrorEntry) error {
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("SQS refused %d messages: %s", len(failed), aws.ToString(failed[0].Message))
}
