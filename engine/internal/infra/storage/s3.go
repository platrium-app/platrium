package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"platrium/internal/connectors/awscloud"
	"platrium/internal/framework/form"
	"platrium/internal/infra/queue"
)

// S3Type is the name of this type of backend.
const S3Type = "s3"

// s3Settles is how long AWS may take until a new queue can be used everywhere.
const s3Settles = time.Minute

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
		Name: S3Type, Title: "Amazon S3", UploadsLast: uploadsLast,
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

// client opens the bucket of a backend.
func (s S3) client(ctx context.Context, c S3Config) (*s3.Client, error) {
	if err := checkBucketName(c.Bucket); err != nil {
		return nil, err
	}
	account := awscloud.Account{Region: c.Region, Keys: awscloud.Keys{ID: c.KeyID, Secret: c.Secret}, Endpoint: s.Endpoint}
	config, err := account.Config(ctx)
	if err != nil {
		return nil, err
	}
	// The certificate of AWS doesn't cover names with a dot.
	return newS3Client(config, s.Endpoint != "" || strings.Contains(c.Bucket, ".")), nil
}

// bucket opens the bucket of a backend.
func (s S3) bucket(ctx context.Context, on On[S3Config]) (*bucket, error) {
	client, err := s.client(ctx, on.Settings)
	if err != nil {
		return nil, err
	}
	name := on.Settings.Bucket
	return newBucket("AWS", on.ID, name, client, UploadEvents{Elsewhere: true, Parse: func(message []byte) ([]string, error) {
		paths, err := createdIn(name, message)
		if err != nil {
			// It would come back for two weeks, and never be anything else.
			log.Printf("storage: skipping a message about the bucket %s that isn't an event of S3", name)
		}
		return paths, nil
	}}), nil
}

// Check implements Driver.
func (s S3) Check(ctx context.Context, on On[S3Config]) error {
	b, err := s.bucket(ctx, on)
	if err != nil {
		return err
	}
	return b.reach(ctx)
}

// Open implements Driver.
func (s S3) Open(ctx context.Context, on On[S3Config]) (Backend, error) {
	b, err := s.bucket(ctx, on)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// TryKeys implements KeyTrier.
func (s S3) TryKeys(ctx context.Context, on On[S3Config]) error {
	b, err := s.bucket(ctx, on)
	if err != nil {
		return err
	}
	return b.tryKeys(ctx)
}

// checkBucket also looks for settings that would do harm. The bucket may be meant like
// that, so they stop nothing.
func (s S3) checkBucket(ctx context.Context, w *Work[S3Config]) error {
	b, err := s.bucket(ctx, w.On)
	if err == nil {
		err = b.reach(ctx)
	}
	if err != nil {
		return err
	}
	access, err := b.client.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{Bucket: &b.name})
	switch c := access; {
	case err != nil && awscloud.Code(err) != "NoSuchPublicAccessBlockConfiguration":
		w.Warn("The server may not see whether public access to the bucket is blocked. Check in AWS that it is.")
	case err != nil || c.PublicAccessBlockConfiguration == nil || !aws.ToBool(c.PublicAccessBlockConfiguration.BlockPublicPolicy) || !aws.ToBool(c.PublicAccessBlockConfiguration.RestrictPublicBuckets):
		w.Warn("Public access to the bucket isn't blocked. Turn on “Block all public access” in AWS. Platrium doesn't need it.")
	}
	b.look(ctx, w.Warn)
	return nil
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

func (s S3) webAppByHand(on On[S3Config]) []Instruction {
	rule, err := webRule(s.AppURL, on.ID)
	if err != nil {
		return []Instruction{{Text: err.Error()}}
	}
	return []Instruction{{
		Text: fmt.Sprintf("In Amazon S3, open the bucket %s, go to Permissions and edit the cross-origin resource sharing (CORS). If there are rules already, add this one to the list.", on.Settings.Bucket),
		Code: pretty([]any{ruleJSON(rule)}),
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
	rule, err := webRule(s.AppURL, w.ID)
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

func (s S3) test(ctx context.Context, w *Work[S3Config]) error {
	b, err := s.bucket(ctx, w.On)
	if err != nil {
		return err
	}
	return testUploads(ctx, w, b, "Check that the bucket has an event notification for the queue, and that nothing else reads the queue.")
}
