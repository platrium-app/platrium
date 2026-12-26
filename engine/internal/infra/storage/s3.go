package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"platrium/internal/connectors/awscloud"
	"platrium/internal/framework/form"
	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
)

// S3Type is the name of this type of backend.
const S3Type = "s3"

const (
	// s3UploadsLast is how long an upload URL works. It is long because a client asks for
	// many at once, and may have a slow connection. A URL is only good for the bytes that
	// it was made for.
	s3UploadsLast = 12 * time.Hour
	// s3TestLasts is how long the event about the test object may take.
	s3TestLasts = 5 * time.Minute
	// s3Settles is how long AWS may take until a new queue can be used everywhere.
	s3Settles = time.Minute
	// s3Parallel is how many requests about objects run at once.
	s3Parallel = 16
	// s3DeleteBatch is how many objects one request can delete.
	s3DeleteBatch = 1000
)

// S3Config is the settings of one such backend.
type S3Config struct {
	Bucket string `json:"bucket" label:"Bucket" help:"The name of a bucket that you created. Only Platrium should use it." example:"my-company-files" role:"place"`
	Region string `json:"region" label:"Region" help:"The AWS region of the bucket." example:"eu-central-1" role:"place"`
	KeyID  string `json:"access_key,omitempty" label:"Access key ID" help:"Leave both keys empty to use the AWS role of this server." example:"AKIAIOSFODNN7EXAMPLE" role:"key"`
	Secret string `json:"secret_key,omitempty" label:"Secret access key" help:"AWS shows it once, when the access key is created." kind:"secret" role:"key"`
}

// s3Queue is what somebody enters who made the queue themselves.
type s3Queue struct {
	URL    string `json:"queue_url" label:"Queue URL" help:"It is on the page of the queue at AWS." example:"https://sqs.eu-central-1.amazonaws.com/123456789012/my-queue"`
	Keys   string `json:"queue_keys" label:"Keys for the queue" help:"Storage and queue are separate from then on. If you replace the keys later, do it for both." kind:"choice" choices:"same=Use the same keys as for the bucket,other=Use other keys"`
	KeyID  string `json:"queue_access_key" label:"Access key ID" help:"The ID of an access key that may read the queue." example:"AKIAIOSFODNN7EXAMPLE" if:"queue_keys=other"`
	Secret string `json:"queue_secret_key" label:"Secret access key" help:"AWS shows it once, when the access key is created." kind:"secret" if:"queue_keys=other"`
}

// S3 is storage in a bucket of Amazon S3. Clients upload and download there directly, and
// the bucket reports in a queue of Amazon SQS what arrived.
type S3 struct {
	Queues Queues
	// AppURL is where the web app is, which the bucket has to allow.
	AppURL string
	// Endpoint replaces the address of AWS. Only tests have one.
	Endpoint string
	// settles is how long to wait for AWS at most, if it isn't s3Settles.
	settles time.Duration
}

var (
	_ Driver[S3Config]   = S3{}
	_ KeyTrier[S3Config] = S3{}
)

// Type describes this kind of storage.
func (s S3) Type() Type { return Describe[S3Config](s) }

// About implements Driver.
func (S3) About() About {
	const text = "In AWS, create an IAM user whose keys the server uses. It needs no more than these permissions."
	return About{
		Name: S3Type, Title: "Amazon S3", UploadsLast: s3UploadsLast,
		Description:  "A bucket in Amazon S3. Files go there directly, without passing through this server.",
		Before:       []Instruction{{Text: text, Code: s3Permissions(true)}},
		BeforeByHand: []Instruction{{Text: text, Code: s3Permissions(false)}},
	}
}

// What the server does with a queue that it reads.
var sqsRead = []string{"sqs:GetQueueAttributes", "sqs:ReceiveMessage", "sqs:DeleteMessage", "sqs:ChangeMessageVisibility"}

// s3Permissions is the smallest policy that works. setUp says that the server sets the
// bucket up itself.
func s3Permissions(setUp bool) string {
	bucket := []string{"s3:ListBucket", "s3:GetBucketPublicAccessBlock", "s3:GetBucketVersioning", "s3:GetLifecycleConfiguration"}
	statements := []any{}
	allow := func(actions []string, resources ...string) {
		statements = append(statements, map[string]any{"Effect": "Allow", "Action": actions, "Resource": resources})
	}
	if setUp {
		bucket = append(bucket, "s3:GetBucketNotification", "s3:PutBucketNotification", "s3:GetBucketCORS", "s3:PutBucketCORS")
	}
	allow(bucket, "arn:aws:s3:::{bucket}")
	allow([]string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject"}, "arn:aws:s3:::{bucket}/*")
	if setUp {
		allow(append([]string{"sqs:CreateQueue", "sqs:DeleteQueue", "sqs:GetQueueUrl", "sqs:SetQueueAttributes"}, sqsRead...), "arn:aws:sqs:{region}:*:platrium-*")
	} else {
		allow(sqsRead, "arn:aws:sqs:{region}:*:platrium-*")
	}
	return pretty(map[string]any{"Version": "2012-10-17", "Statement": statements})
}

func pretty(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		panic(err) // only text and lists get here
	}
	return strings.TrimSpace(b.String())
}

// Setup implements Driver.
func (s S3) Setup() []StepOf[S3Config] {
	return []StepOf[S3Config]{
		{Step: Step{ID: "check", Title: "Check the keys and the bucket"}, Do: s.checkBucket},
		{
			Step: Step{
				ID: "queue", Title: "Create a queue for the events of the bucket", Enter: form.Of[s3Queue](),
				Warnings: []string{"Don't delete the queue in Amazon SQS. Without it, new files can't be opened."},
			},
			Do: s.makeQueue, ByHand: s.queueByHand, Entered: s.useQueue,
		},
		{
			Step: Step{
				ID: "notify", Title: "Have the bucket report new files to the queue",
				Warnings: []string{"Keep the event notification of the bucket that goes to this queue."},
			},
			Do: s.notify, ByHand: s.notifyByHand,
		},
		{
			Step: Step{ID: "cors", Title: "Allow uploads and downloads from the web app"},
			Do:   s.allowWebApp, ByHand: s.webAppByHand,
		},
		{Step: Step{ID: "test", Title: "Upload a test file and wait for its event"}, Do: s.test},
	}
}

// Teardown implements Driver.
func (s S3) Teardown() Teardown[S3Config] {
	return Teardown[S3Config]{
		Steps: []UndoOf[S3Config]{
			{
				Undo: Undo{ID: "notify", Title: "Remove the event notification from the bucket", Undoes: "notify"},
				Do:   s.stopNotifying,
				Leaves: func(on On[S3Config]) string {
					return fmt.Sprintf("The event notifications of the bucket %s whose names start with %s", on.Settings.Bucket, ruleID(on.ID))
				},
			},
			{
				Undo: Undo{ID: "cors", Title: "Remove the web app from the bucket's CORS rules", Undoes: "cors"},
				Do:   s.forgetWebApp,
				Leaves: func(on On[S3Config]) string {
					return fmt.Sprintf("The CORS rule %s of the bucket %s", ruleID(on.ID), on.Settings.Bucket)
				},
			},
			{
				Undo: Undo{ID: "queue", Title: "Delete the queue", Undoes: "queue"},
				Do: func(ctx context.Context, on On[S3Config]) error {
					return s.Queues.Delete(ctx, queue.Owner{Kind: S3Type, ID: on.ID})
				},
				Leaves: func(on On[S3Config]) string {
					return "The queue in Amazon SQS whose name contains " + on.ID
				},
			},
		},
		Stays: func(on On[S3Config]) []string {
			stays := []string{fmt.Sprintf("The bucket %s, with whatever is still in it", on.Settings.Bucket)}
			if on.ByHand {
				if on.Results["queue_url"] != "" {
					stays = append(stays, "The queue that you created: "+on.Results["queue_url"])
				}
				stays = append(stays, "The event notification and the CORS rule that you added to the bucket")
			}
			return stays
		},
	}
}

// ruleID names what we add to a bucket, so that it can be told from what others added.
func ruleID(backendID string) string { return "platrium-" + backendID }

var validBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// client opens the bucket of a backend.
func (s S3) client(ctx context.Context, c S3Config) (*s3.Client, error) {
	if !validBucket.MatchString(c.Bucket) {
		return nil, fmt.Errorf("%q can't be the name of a bucket. Enter only the name, without an address", c.Bucket)
	}
	account := awscloud.Account{Region: c.Region, Keys: awscloud.Keys{ID: c.KeyID, Secret: c.Secret}, Endpoint: s.Endpoint}
	config, err := account.Config(ctx)
	if err != nil {
		return nil, err
	}
	return s3.NewFromConfig(config, func(o *s3.Options) {
		// The certificate of AWS doesn't cover names with a dot.
		o.UsePathStyle = s.Endpoint != "" || strings.Contains(c.Bucket, ".")
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	}), nil
}

// reach returns why a bucket can't be reached. A HEAD request would be simpler, but its
// answer never says what is wrong.
func reach(ctx context.Context, client *s3.Client, c S3Config) error {
	_, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &c.Bucket, MaxKeys: aws.Int32(1)})
	var res *awshttp.ResponseError
	if errors.As(err, &res) && res.Response != nil {
		if region := res.Response.Header.Get("X-Amz-Bucket-Region"); region != "" && region != c.Region {
			return fmt.Errorf("the bucket %s is in the region %s, and not in %s", c.Bucket, region, c.Region)
		}
	}
	if awscloud.Code(err) == "NoSuchBucket" {
		return fmt.Errorf("there is no bucket called %s. Create it in AWS first", c.Bucket)
	}
	return awscloud.Explain(err)
}

// Check implements Driver.
func (s S3) Check(ctx context.Context, on On[S3Config]) error {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return err
	}
	return reach(ctx, client, on.Settings)
}

// Open implements Driver.
func (s S3) Open(ctx context.Context, on On[S3Config]) (Backend, error) {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return nil, err
	}
	return newS3Backend(client, on.ID, on.Settings.Bucket), nil
}

// TryKeys implements KeyTrier.
func (s S3) TryKeys(ctx context.Context, on On[S3Config]) error {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return err
	}
	if err := reach(ctx, client, on.Settings); err != nil {
		return err
	}
	b, p := newS3Backend(client, on.ID, on.Settings.Bucket), TestPath()
	if err := b.putTest(ctx, p); err != nil {
		return err
	}
	return b.readTest(ctx, p)
}

// checkBucket also looks for settings of the bucket that would do harm. The bucket may be
// meant like that, so they stop nothing.
func (s S3) checkBucket(ctx context.Context, w *Work[S3Config]) error {
	client, err := s.client(ctx, w.Settings)
	if err != nil {
		return err
	}
	if err := reach(ctx, client, w.Settings); err != nil {
		return err
	}
	bucket := &w.Settings.Bucket

	access, err := client.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: bucket})
	switch c := access; {
	case err != nil && awscloud.Code(err) != "NoSuchPublicAccessBlockConfiguration":
		w.Warn("The server may not see whether public access to the bucket is blocked. Check in AWS that it is.")
	case err != nil || c.PublicAccessBlockConfiguration == nil || !aws.ToBool(c.PublicAccessBlockConfiguration.BlockPublicPolicy) || !aws.ToBool(c.PublicAccessBlockConfiguration.RestrictPublicBuckets):
		w.Warn("Public access to the bucket isn't blocked. Turn on “Block all public access” in AWS. Platrium doesn't need it.")
	}

	versioning, err := client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: bucket})
	switch {
	case err != nil:
		w.Warn("The server may not see whether versioning is on for the bucket. If it is, deleted files keep taking up space.")
	case versioning.Status == types.BucketVersioningStatusEnabled:
		w.Warn("Versioning is on for the bucket, so deleted files keep taking up space there. Platrium has versions of its own and doesn't need it.")
	}

	lifecycle, err := client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: bucket})
	switch {
	case awscloud.Code(err) == "NoSuchLifecycleConfiguration":
	case err != nil:
		w.Warn("The server may not see the lifecycle rules of the bucket. Check in AWS that none of them deletes or archives files.")
	case slices.ContainsFunc(lifecycle.Rules, harmful):
		w.Warn("A lifecycle rule of the bucket deletes or archives files. Files in Platrium would be lost or stop opening. Turn it off for this bucket.")
	}
	return nil
}

// harmful says whether a lifecycle rule takes files away that are still needed. Rules for
// other folders and for uploads that never ended are fine.
func harmful(r types.LifecycleRule) bool {
	prefix := aws.ToString(r.Prefix)
	if r.Filter != nil {
		prefix = aws.ToString(r.Filter.Prefix)
		if r.Filter.And != nil {
			prefix = aws.ToString(r.Filter.And.Prefix)
		}
	}
	ours := string(ObjectTypeChunk) + "/"
	archives := slices.ContainsFunc(r.Transitions, func(t types.Transition) bool {
		return t.StorageClass == types.TransitionStorageClassGlacier || t.StorageClass == types.TransitionStorageClassDeepArchive
	})
	return r.Status == types.ExpirationStatusEnabled && (strings.HasPrefix(ours, prefix) || strings.HasPrefix(prefix, ours)) &&
		(archives || r.Expiration != nil && (r.Expiration.Days != nil || r.Expiration.Date != nil))
}

// eventQueue is the queue of a backend, without saying where it is.
func (s S3) eventQueue(on On[S3Config]) queue.Registration {
	return queue.Registration{Owner: queue.Owner{Kind: S3Type, ID: on.ID}, Driver: queue.SQS, JobGroup: EventsGroup}
}

func keysOf(id, secret string) map[string]string {
	if id == "" {
		return nil // the role of the server
	}
	return map[string]string{"access_key": id, "secret_key": secret}
}

func (s S3) makeQueue(ctx context.Context, w *Work[S3Config]) error {
	r := s.eventQueue(w.On)
	r.Attributes = queue.Attributes{queue.SQSRegion: w.Settings.Region, queue.SQSSourceBucket: w.Settings.Bucket}
	r.Keys = keysOf(w.Settings.KeyID, w.Settings.Secret)
	if err := s.Queues.Register(ctx, r); err != nil {
		return err
	}
	made, ok, err := s.Queues.Find(ctx, r.Owner)
	if err != nil || !ok {
		return errors.Join(errors.New("the queue was created, but isn't registered"), err)
	}
	w.Set("queue_url", made.Attributes[queue.SQSURL])
	w.Set("queue_arn", made.Attributes[queue.SQSARN])
	return nil
}

func (s S3) queueByHand(on On[S3Config]) []Instruction {
	name := ruleID(on.ID)
	arn := fmt.Sprintf("arn:aws:sqs:%s:ACCOUNT-ID:%s", on.Settings.Region, name)
	policy, err := queue.SQSPolicy(arn, on.Settings.Bucket)
	if err != nil {
		panic(err) // the ARN is ours
	}
	return []Instruction{
		{Text: fmt.Sprintf("In Amazon SQS, create a standard queue in the region %s, with this name. Set its message retention period to 14 days.", on.Settings.Region), Code: name},
		{Text: "Give it this access policy, which lets only the bucket send to it. Replace ACCOUNT-ID with the number of your AWS account.", Code: policy},
		{Text: "If the queue gets keys of its own, they need these permissions.", Code: strings.ReplaceAll(pretty(map[string]any{
			"Version": "2012-10-17", "Statement": []any{map[string]any{"Effect": "Allow", "Action": sqsRead, "Resource": arn}},
		}), "ACCOUNT-ID", "*")},
	}
}

// useQueue registers a queue that somebody made by hand, with its keys.
func (s S3) useQueue(ctx context.Context, w *Work[S3Config]) error {
	entered := form.Into[s3Queue](w.Entered)
	r := s.eventQueue(w.On)
	r.External = true
	r.Attributes = queue.Attributes{queue.SQSRegion: w.Settings.Region, queue.SQSURL: strings.TrimSpace(entered.URL)}
	r.Keys = keysOf(w.Settings.KeyID, w.Settings.Secret)
	if entered.Keys == "other" {
		r.Keys = keysOf(entered.KeyID, entered.Secret)
	}
	if err := s.Queues.Check(ctx, r); err != nil {
		return err
	}
	return s.Queues.Register(ctx, r)
}

// notifications returns what a bucket reports, and to whom.
func notifications(ctx context.Context, client *s3.Client, bucket string) (*types.NotificationConfiguration, error) {
	out, err := client.GetBucketNotificationConfiguration(ctx, &s3.GetBucketNotificationConfigurationInput{Bucket: &bucket})
	if err != nil {
		return nil, err
	}
	return &types.NotificationConfiguration{
		EventBridgeConfiguration:     out.EventBridgeConfiguration,
		LambdaFunctionConfigurations: out.LambdaFunctionConfigurations,
		QueueConfigurations:          out.QueueConfigurations,
		TopicConfigurations:          out.TopicConfigurations,
	}, nil
}

// withoutOurs returns the notifications of others.
func withoutOurs(all []types.QueueConfiguration, backendID string) []types.QueueConfiguration {
	return slices.DeleteFunc(slices.Clone(all), func(q types.QueueConfiguration) bool {
		return strings.HasPrefix(aws.ToString(q.Id), ruleID(backendID))
	})
}

// notify adds our notifications to those that the bucket has. AWS can only replace all of
// them at once.
func (s S3) notify(ctx context.Context, w *Work[S3Config]) error {
	client, err := s.client(ctx, w.Settings)
	if err != nil {
		return err
	}
	all, err := notifications(ctx, client, w.Settings.Bucket)
	if err != nil {
		return awscloud.Explain(err)
	}
	all.QueueConfigurations = withoutOurs(all.QueueConfigurations, w.ID)
	for _, q := range all.QueueConfigurations {
		if id := aws.ToString(q.Id); strings.HasPrefix(id, ruleID("")) {
			return fmt.Errorf("another storage backend of Platrium already uses this bucket. If it doesn't exist any more, remove the event notification %s from the bucket", id)
		}
	}
	for _, kind := range []ObjectType{ObjectTypeChunk, ObjectTypeTest} {
		all.QueueConfigurations = append(all.QueueConfigurations, types.QueueConfiguration{
			Id: aws.String(ruleID(w.ID) + "-" + string(kind)), QueueArn: aws.String(w.Results["queue_arn"]),
			Events: []types.Event{types.EventS3ObjectCreated},
			Filter: &types.NotificationConfigurationFilter{Key: &types.S3KeyFilter{FilterRules: []types.FilterRule{
				{Name: types.FilterRuleNamePrefix, Value: aws.String(string(kind) + "/")},
			}}},
		})
	}
	patience := s.settles
	if patience == 0 {
		patience = s3Settles
	}
	// S3 tries the queue, whose policy may not be known everywhere yet.
	err = awscloud.Eventually(ctx, patience, func(err error) bool { return awscloud.Code(err) == "InvalidArgument" }, func() error {
		_, err := client.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{Bucket: &w.Settings.Bucket, NotificationConfiguration: all})
		return err
	})
	return awscloud.Explain(err)
}

func (s S3) notifyByHand(on On[S3Config]) []Instruction {
	return []Instruction{
		{Text: fmt.Sprintf("In Amazon S3, open the bucket %s, go to Properties and create an event notification. Leave the prefix and the suffix empty, and choose “All object create events”.", on.Settings.Bucket)},
		{Text: "As the destination, choose this SQS queue.", Code: on.Results["queue_url"]},
	}
}

// stopNotifying undoes notify. A bucket that is gone has nothing left to undo.
func (s S3) stopNotifying(ctx context.Context, on On[S3Config]) error {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return err
	}
	all, err := notifications(ctx, client, on.Settings.Bucket)
	if err == nil {
		others := withoutOurs(all.QueueConfigurations, on.ID)
		if len(others) == len(all.QueueConfigurations) {
			return nil
		}
		all.QueueConfigurations = others
		_, err = client.PutBucketNotificationConfiguration(ctx, &s3.PutBucketNotificationConfigurationInput{
			Bucket: &on.Settings.Bucket, NotificationConfiguration: all,
			// It isn't up to us whether those of others still work.
			SkipDestinationValidation: aws.Bool(true),
		})
	}
	if awscloud.Code(err) == "NoSuchBucket" {
		return nil
	}
	return awscloud.Explain(err)
}

// webRule lets the web app reach the bucket from the browser.
func (s S3) webRule(backendID string) (types.CORSRule, error) {
	u, err := url.Parse(s.AppURL)
	if err != nil || u.Host == "" {
		return types.CORSRule{}, fmt.Errorf("APP_URL is not the address of a website: %q", s.AppURL)
	}
	return types.CORSRule{
		ID: aws.String(ruleID(backendID)), AllowedOrigins: []string{u.Scheme + "://" + u.Host},
		AllowedMethods: []string{http.MethodGet, http.MethodHead, http.MethodPut},
		AllowedHeaders: []string{"content-type", "range", checksumHeader},
		ExposeHeaders:  []string{"Content-Length", "Content-Range", "ETag"}, MaxAgeSeconds: aws.Int32(3600),
	}, nil
}

// checksumHeader has S3 refuse other bytes than those with this hash.
const checksumHeader = "x-amz-checksum-sha256"

func (s S3) webAppByHand(on On[S3Config]) []Instruction {
	rule, err := s.webRule(on.ID)
	if err != nil {
		return []Instruction{{Text: err.Error()}}
	}
	return []Instruction{{
		Text: fmt.Sprintf("In Amazon S3, open the bucket %s, go to Permissions and edit the cross-origin resource sharing (CORS). If there are rules already, add this one to the list.", on.Settings.Bucket),
		Code: pretty([]any{map[string]any{
			"ID": rule.ID, "AllowedOrigins": rule.AllowedOrigins, "AllowedMethods": rule.AllowedMethods,
			"AllowedHeaders": rule.AllowedHeaders, "ExposeHeaders": rule.ExposeHeaders, "MaxAgeSeconds": rule.MaxAgeSeconds,
		}}),
	}}
}

// corsOfOthers returns the CORS rules of a bucket without ours, and whether ours is there.
func corsOfOthers(ctx context.Context, client *s3.Client, on On[S3Config]) (others []types.CORSRule, ours bool, err error) {
	out, err := client.GetBucketCors(ctx, &s3.GetBucketCorsInput{Bucket: &on.Settings.Bucket})
	if awscloud.Code(err) == "NoSuchCORSConfiguration" {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	for _, r := range out.CORSRules {
		if aws.ToString(r.ID) == ruleID(on.ID) {
			ours = true
		} else {
			others = append(others, r)
		}
	}
	return others, ours, nil
}

// allowWebApp adds our CORS rule. Like the notifications, all are replaced at once.
func (s S3) allowWebApp(ctx context.Context, w *Work[S3Config]) error {
	rule, err := s.webRule(w.ID)
	if err != nil {
		return err
	}
	client, err := s.client(ctx, w.Settings)
	if err != nil {
		return err
	}
	others, _, err := corsOfOthers(ctx, client, w.On)
	if err == nil {
		_, err = client.PutBucketCors(ctx, &s3.PutBucketCorsInput{Bucket: &w.Settings.Bucket, CORSConfiguration: &types.CORSConfiguration{CORSRules: append(others, rule)}})
	}
	return awscloud.Explain(err)
}

func (s S3) forgetWebApp(ctx context.Context, on On[S3Config]) error {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return err
	}
	others, ours, err := corsOfOthers(ctx, client, on)
	switch {
	case err != nil || !ours:
	case len(others) == 0:
		_, err = client.DeleteBucketCors(ctx, &s3.DeleteBucketCorsInput{Bucket: &on.Settings.Bucket})
	default:
		_, err = client.PutBucketCors(ctx, &s3.PutBucketCorsInput{Bucket: &on.Settings.Bucket, CORSConfiguration: &types.CORSConfiguration{CORSRules: others}})
	}
	if awscloud.Code(err) == "NoSuchBucket" {
		return nil
	}
	return awscloud.Explain(err)
}

// test does what a client does, and is done once the event about it came through the
// queue and the worker.
func (s S3) test(ctx context.Context, w *Work[S3Config]) error {
	client, err := s.client(ctx, w.Settings)
	if err != nil {
		return err
	}
	b := newS3Backend(client, w.ID, w.Settings.Bucket)
	if p := w.Results["test_path"]; p != "" && w.Arrived(p) {
		return b.readTest(ctx, p)
	}
	p := TestPath()
	w.Set("test_path", p)
	if err := b.putTest(ctx, p); err != nil {
		return err
	}
	return Wait{
		For: "The test file is stored. Now its event has to arrive in the queue, which usually takes a few seconds.", AtMost: s3TestLasts,
		Otherwise: "The event about the test file never arrived. Check that the bucket has an event notification for the queue, and that nothing else reads the queue.",
	}
}

// s3Backend implements Backend.
type s3Backend struct {
	id, bucket string
	client     *s3.Client
	presign    *s3.PresignClient
	events     UploadEvents
}

var _ Backend = (*s3Backend)(nil)

func newS3Backend(client *s3.Client, id, bucket string) *s3Backend {
	return &s3Backend{id: id, bucket: bucket, client: client, events: s3Events(bucket), presign: s3.NewPresignClient(client, func(o *s3.PresignOptions) {
		o.Presigner = v4.NewSigner(func(o *v4.SignerOptions) {
			o.DisableURIPathEscaping = true // as S3 wants it
			// Otherwise the hash would be in the URL, where S3 doesn't check it.
			o.DisableHeaderHoisting = true
		})
	})}
}

// upload returns where to send an object with this hash and size.
func (b *s3Backend) upload(ctx context.Context, key string, hash []byte, size int64) (Upload, error) {
	req, err := b.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: &b.bucket, Key: &key, ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(hash)),
		ContentLength: &size,
	}, s3.WithPresignExpires(s3UploadsLast))
	if err != nil {
		return Upload{}, awscloud.Explain(err)
	}
	out := Upload{URL: req.URL, Headers: map[string]string{}}
	for name, values := range req.SignedHeader {
		// Every client sets these two itself.
		if name = strings.ToLower(name); name != "host" && name != "content-length" {
			out.Headers[name] = strings.Join(values, ",")
		}
	}
	if out.Headers[checksumHeader] == "" || req.SignedHeader.Get("Content-Length") == "" {
		return Upload{}, errors.New("the upload URL doesn't have the hash and the size signed")
	}
	return out, nil
}

// GenerateChunkUploadURLs implements Backend.
func (b *s3Backend) GenerateChunkUploadURLs(ctx context.Context, chunks map[string]ChunkUploadInfo) (map[string]Upload, error) {
	out := make(map[string]Upload, len(chunks))
	for hash, info := range chunks {
		raw, err := hex.DecodeString(hash)
		if err != nil {
			return nil, fmt.Errorf("%q is not a hash", hash)
		}
		if out[hash], err = b.upload(ctx, info.Path, raw, info.Size); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (b *s3Backend) download(ctx context.Context, key string) (DownloadURL, error) {
	expires := time.Now().Add(downloadURLLifetime)
	req, err := b.presign.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &b.bucket, Key: &key}, s3.WithPresignExpires(downloadURLLifetime))
	if err != nil {
		return DownloadURL{}, awscloud.Explain(err)
	}
	return DownloadURL{URL: req.URL, ExpiresAt: expires}, nil
}

// GenerateChunkDownloadURLs implements Backend.
func (b *s3Backend) GenerateChunkDownloadURLs(ctx context.Context, copies []fsops.ChunkCopy) (map[string]DownloadURL, error) {
	out := make(map[string]DownloadURL, len(copies))
	for _, c := range copies {
		u, err := b.download(ctx, chunkKey(c))
		if err != nil {
			return nil, err
		}
		out[c.Hash] = u
	}
	return out, nil
}

func chunkKey(c fsops.ChunkCopy) string { return GetShardedPath(ObjectTypeChunk, ChunkName(c)) }

// DeleteChunks implements Backend.
func (b *s3Backend) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	var failed []error
	for batch := range slices.Chunk(copies, s3DeleteBatch) {
		in := &types.Delete{Quiet: aws.Bool(true)}
		for _, c := range batch {
			in.Objects = append(in.Objects, types.ObjectIdentifier{Key: aws.String(chunkKey(c))})
		}
		out, err := b.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &b.bucket, Delete: in})
		if err != nil {
			failed = append(failed, awscloud.Explain(err))
			continue
		}
		if len(out.Errors) > 0 {
			failed = append(failed, fmt.Errorf("%d objects can't be deleted: %s", len(out.Errors), aws.ToString(out.Errors[0].Message)))
		}
	}
	return errors.Join(failed...)
}

// parallel calls do for all items, a few at once, until one fails.
func parallel[T any](ctx context.Context, items []T, do func(context.Context, T) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	room := make(chan struct{}, s3Parallel)
	for _, item := range items {
		room <- struct{}{}
		wg.Go(func() {
			defer func() { <-room }()
			if err := do(ctx, item); err != nil {
				cancel(err)
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

// ChunkSizes implements Backend.
func (b *s3Backend) ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	var mu sync.Mutex
	sizes := make(map[fsops.ChunkCopy]int64, len(copies))
	err := parallel(ctx, copies, func(ctx context.Context, c fsops.ChunkCopy) error {
		out, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &b.bucket, Key: aws.String(chunkKey(c))})
		if awscloud.Status(err) == http.StatusNotFound {
			return nil
		}
		if err != nil {
			return awscloud.Explain(err)
		}
		mu.Lock()
		defer mu.Unlock()
		sizes[c] = aws.ToInt64(out.ContentLength)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

// FindChunks implements Backend. More copies of one chunk than an answer can list don't
// matter: any of them will do.
func (b *s3Backend) FindChunks(ctx context.Context, hashes []string) ([]fsops.ChunkCopy, error) {
	var mu sync.Mutex
	var copies []fsops.ChunkCopy
	err := parallel(ctx, hashes, func(ctx context.Context, hash string) error {
		out, err := b.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &b.bucket, Prefix: aws.String(chunkPathPrefix(hash))})
		if err != nil {
			return awscloud.Explain(err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, o := range out.Contents {
			if c, ok := ParseChunkPath(b.id, aws.ToString(o.Key)); ok {
				copies = append(copies, c)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return copies, nil
}

// UploadEvents implements Backend.
func (b *s3Backend) UploadEvents() UploadEvents { return b.events }

func s3Events(bucket string) UploadEvents {
	return UploadEvents{Elsewhere: true, Parse: func(message []byte) ([]string, error) {
		var e struct {
			Records []struct {
				EventName string `json:"eventName"`
				S3        struct {
					Bucket struct {
						Name string `json:"name"`
					} `json:"bucket"`
					Object struct {
						Key string `json:"key"`
					} `json:"object"`
				} `json:"s3"`
			}
		}
		if err := json.Unmarshal(message, &e); err != nil {
			// It would come back for two weeks, and never be anything else.
			log.Printf("storage: skipping a message about the bucket %s that isn't an event of S3", bucket)
			return nil, nil
		}
		var paths []string
		for _, r := range e.Records {
			key, err := url.QueryUnescape(r.S3.Object.Key)
			if err == nil && strings.HasPrefix(r.EventName, "ObjectCreated:") && r.S3.Bucket.Name == bucket {
				paths = append(paths, key)
			}
		}
		return paths, nil
	}}
}

// putTest uploads a test object like a client does, and makes sure that S3 refuses other
// bytes.
func (b *s3Backend) putTest(ctx context.Context, p string) error {
	content := []byte(p)
	hash := sha256.Sum256(content)
	up, err := b.upload(ctx, p, hash[:], int64(len(content)))
	if err != nil {
		return err
	}
	status, answer, err := send(ctx, http.MethodPut, up.URL, up.Headers, bytes.ToUpper(content))
	if err != nil {
		return err
	}
	if status/100 == 2 {
		return errors.New("the bucket took a file with the wrong content, so uploads to it aren't safe")
	}
	if status, answer, err = send(ctx, http.MethodPut, up.URL, up.Headers, content); err != nil {
		return err
	}
	if status/100 != 2 {
		return fmt.Errorf("a test file can't be uploaded. The keys need the permission s3:PutObject. %s", s3Says(status, answer))
	}
	return nil
}

// readTest downloads a test object, and deletes it.
func (b *s3Backend) readTest(ctx context.Context, p string) error {
	u, err := b.download(ctx, p)
	if err != nil {
		return err
	}
	status, answer, err := send(ctx, http.MethodGet, u.URL, nil, nil)
	if err != nil {
		return err
	}
	if status/100 != 2 || string(answer) != p {
		return fmt.Errorf("the test file can't be downloaded. The keys need the permission s3:GetObject. %s", s3Says(status, answer))
	}
	if _, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.bucket, Key: &p}); err != nil {
		return fmt.Errorf("the test file %s can't be deleted. The keys need the permission s3:DeleteObject: %w", path.Base(p), awscloud.Explain(err))
	}
	return nil
}

var s3Message = regexp.MustCompile(`(?s)<Message>(.*?)</Message>`)

func s3Says(status int, answer []byte) string {
	if m := s3Message.FindSubmatch(answer); m != nil {
		return "AWS says: " + string(m[1])
	}
	return fmt.Sprintf("AWS answered with %d", status)
}

// send does a request like a client does, without any keys.
func send(ctx context.Context, method, url string, headers map[string]string, body []byte) (status int, answer []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, errors.New("the bucket can't be reached with a signed URL")
	}
	defer res.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return res.StatusCode, answer, err
}
