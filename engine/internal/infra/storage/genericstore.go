package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"platrium/internal/infra/queue"
)

// GenericStoreType is the name of this type of backend.
const GenericStoreType = "genericstore"

// GenericStoreConfig is the settings of one such backend.
type GenericStoreConfig struct {
	Endpoint string `json:"endpoint" label:"Address" help:"Where the storage takes S3 requests. Browsers and apps have to reach it too, not only this server." example:"https://storage.platrium.org" role:"place"`
	Bucket   string `json:"bucket" label:"Bucket" help:"The name of a bucket that you created. Only Platrium should use it." example:"my-company-files" role:"place"`
	Region   string `json:"region,omitempty" label:"Region" help:"Leave it empty if you didn't set one in the storage." example:"us-east-1" role:"place"`
	Style    string `json:"bucket_in" label:"Address of the bucket" help:"The first one is right for most storage that you run yourself." info:"Every file in the storage has an address, and the name of the bucket is part of it. There are two ways to write it.\n\nstorage.platrium.org/bucket: the name comes after the host. MinIO, SeaweedFS and Ceph do this unless you set up something else.\n\nbucket.storage.platrium.org: the name is a subdomain. It needs a DNS entry and a certificate for all subdomains. Choose it only if the documentation of your storage asks for it." kind:"choice" choices:"path=storage.platrium.org/bucket,host=bucket.storage.platrium.org" role:"place"`
	KeyID    string `json:"access_key" label:"Access key" help:"The ID of an access key that has the permissions above." role:"key"`
	Secret   string `json:"secret_key" label:"Secret key" help:"The secret that belongs to the access key." kind:"secret" role:"key"`
}

// GenericStore is storage in a bucket of any product with the API of S3. Clients upload and
// download there directly, and the product reports what arrived to the webhook of this
// server, because that is what all of them can do.
type GenericStore struct {
	Queues Queues
	// AppURL is where the web app is, and where the storage reaches this server.
	AppURL string
}

var (
	_ Driver[GenericStoreConfig]   = GenericStore{}
	_ KeyTrier[GenericStoreConfig] = GenericStore{}
	_ Webhook[GenericStoreConfig]  = GenericStore{}
)

// Type describes this kind of storage.
func (g GenericStore) Type() Type { return Describe[GenericStoreConfig](g) }

// About implements Driver.
func (GenericStore) About() About {
	return About{
		Name: GenericStoreType, Title: "Generic Remote Storage", UploadsLast: uploadsLast, NeedsHand: true,
		Description: "A bucket in any storage with an S3-compatible API, such as MinIO, SeaweedFS or Ceph. It reports new files to a webhook of this server, which puts them into a queue.",
		Before: []Instruction{
			{Text: "In the storage, create a bucket and an access key. The key needs no more than these permissions.", Code: pretty(map[string]any{
				"Version": "2012-10-17", "Statement": []any{
					map[string]any{"Effect": "Allow", "Action": []string{"s3:ListBucket", "s3:GetBucketVersioning", "s3:GetLifecycleConfiguration"}, "Resource": "arn:aws:s3:::{bucket}"},
					map[string]any{"Effect": "Allow", "Action": []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject"}, "Resource": "arn:aws:s3:::{bucket}/*"},
				},
			})},
			{Text: "The storage has to check the keys, and the SHA-256 hash that is sent with an upload. Ceph does the latter from version 20 on. The setup tests both."},
		},
	}
}

// Setup implements Driver.
func (g GenericStore) Setup() []StepOf[GenericStoreConfig] {
	return []StepOf[GenericStoreConfig]{
		{Step: Step{ID: "check", Title: "Check the address, the keys and the bucket"}, Do: g.checkBucket},
		{
			Step: Step{ID: "queue", Title: "Create a queue for the events of the bucket"},
			Do: func(ctx context.Context, w *Work[GenericStoreConfig]) error {
				return g.Queues.Register(ctx, EventQueue(GenericStoreType, w.ID))
			},
		},
		{
			Step: Step{
				ID: "events", Title: "Have the storage report new files to this server", Webhook: true,
				Warnings: []string{"Keep the webhook in the storage. Without it, new files can't be opened."},
			},
			Do:     func(context.Context, *Work[GenericStoreConfig]) error { return ErrByHand },
			ByHand: g.eventsByHand,
		},
		{
			Step: Step{ID: "cors", Title: "Allow uploads and downloads from the web app"},
			// Some products allow every website from the start.
			Do: func(ctx context.Context, w *Work[GenericStoreConfig]) error {
				err := g.askAsBrowser(ctx, w.On)
				if errors.Is(err, errNotAllowed) {
					return ErrByHand
				}
				return err
			},
			ByHand: g.webAppByHand,
			Entered: func(ctx context.Context, w *Work[GenericStoreConfig]) error {
				return g.askAsBrowser(ctx, w.On)
			},
		},
		{Step: Step{ID: "test", Title: "Upload a test file and wait for its event"}, Do: g.test},
	}
}

// Teardown implements Driver.
func (g GenericStore) Teardown() Teardown[GenericStoreConfig] {
	return Teardown[GenericStoreConfig]{
		Steps: []UndoOf[GenericStoreConfig]{{
			Undo: Undo{ID: "queue", Title: "Delete the queue", Undoes: "queue"},
			Do: func(ctx context.Context, on On[GenericStoreConfig]) error {
				return g.Queues.Delete(ctx, queue.Owner{Kind: GenericStoreType, ID: on.ID})
			},
			Leaves: func(on On[GenericStoreConfig]) string { return "The queue whose name contains " + on.ID },
		}},
		Stays: func(on On[GenericStoreConfig]) []string {
			return []string{
				fmt.Sprintf("The bucket %s, with whatever is still in it", on.Settings.Bucket),
				"The webhook in the storage that reports to this server, and the CORS rule if you added one",
			}
		},
	}
}

// bucket opens the bucket of a backend.
func (GenericStore) bucket(on On[GenericStoreConfig]) (*bucket, error) {
	c := on.Settings
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the address must have http:// or https:// and a host, and nothing after that, such as https://storage.platrium.org")
	}
	if err := checkBucketName(c.Bucket); err != nil {
		return nil, err
	}
	config := aws.Config{
		Region: c.Region, HTTPClient: awshttp.NewBuildableClient(), BaseEndpoint: aws.String(u.Scheme + "://" + u.Host),
		Credentials: credentials.NewStaticCredentialsProvider(c.KeyID, c.Secret, ""),
	}
	if config.Region == "" {
		config.Region = "us-east-1" // what products take that have no regions
	}
	return newBucket("the storage", on.ID, c.Bucket, newS3Client(config, c.Style != "host", signLess), UploadEvents{Parse: ReadReported}), nil
}

// signLess leaves the header Accept-Encoding out of the signature. Proxies such as
// Cloudflare change it, and then the storage would refuse the request.
func signLess(o *s3.Options) {
	const header, signing = "Accept-Encoding", "Signing"
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
		if _, ok := stack.Finalize.Get(signing); !ok {
			return nil
		}
		var value string
		step := func(id string, do func(http.Header)) middleware.FinalizeMiddleware {
			return middleware.FinalizeMiddlewareFunc(id, func(ctx context.Context, in middleware.FinalizeInput, next middleware.FinalizeHandler) (middleware.FinalizeOutput, middleware.Metadata, error) {
				if r, ok := in.Request.(*smithyhttp.Request); ok {
					do(r.Header)
				}
				return next.HandleFinalize(ctx, in)
			})
		}
		return errors.Join(
			stack.Finalize.Insert(step("HideAcceptEncoding", func(h http.Header) { value = h.Get(header); h.Del(header) }), signing, middleware.Before),
			stack.Finalize.Insert(step("ShowAcceptEncoding", func(h http.Header) { h.Set(header, value) }), signing, middleware.After),
		)
	})
}

// Reported implements Webhook.
func (GenericStore) Reported(on On[GenericStoreConfig], body []byte) ([]string, error) {
	return createdIn(on.Settings.Bucket, body)
}

// Check implements Driver.
func (g GenericStore) Check(ctx context.Context, on On[GenericStoreConfig]) error {
	b, err := g.bucket(on)
	if err != nil {
		return err
	}
	return b.reach(ctx)
}

// Open implements Driver.
func (g GenericStore) Open(_ context.Context, on On[GenericStoreConfig]) (Backend, error) {
	b, err := g.bucket(on)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// TryKeys implements KeyTrier.
func (g GenericStore) TryKeys(ctx context.Context, on On[GenericStoreConfig]) error {
	b, err := g.bucket(on)
	if err != nil {
		return err
	}
	return b.tryKeys(ctx)
}

func (g GenericStore) checkBucket(ctx context.Context, w *Work[GenericStoreConfig]) error {
	b, err := g.bucket(w.On)
	if err != nil {
		return err
	}
	if strings.HasPrefix(g.AppURL, "https:") && !strings.HasPrefix(w.Settings.Endpoint, "https:") {
		return errors.New("this server is reached with https, so the storage has to be too. Browsers block everything else")
	}
	if err := b.reach(ctx); err != nil {
		return err
	}
	b.look(ctx, w.Warn)
	return nil
}

func (g GenericStore) eventsByHand(on On[GenericStoreConfig]) []Instruction {
	const minio, seaweed, ceph, other = "MinIO", "SeaweedFS", "Ceph", "Other"
	const awsTool = "is set up with the command line tool of AWS, because it has the same API. The commands go only to your own storage, and you need no AWS account."
	address, name, bucket := webhookURL(g.AppURL, on.ID), ruleID(on.ID), on.Settings.Bucket
	aws := "aws --endpoint-url " + on.Settings.Endpoint + " "
	instructions := []Instruction{
		{For: minio, Text: "Add the webhook. Replace ALIAS with the name of your MinIO in mc, and the folder with one where MinIO can keep events while it can't reach this server.",
			Code: fmt.Sprintf("mc admin config set ALIAS notify_webhook:%s endpoint=%q auth_token=\"{token}\" queue_dir=\"/var/lib/minio-events\"", name, address)},
		{For: minio, Text: "Restart MinIO, so that it knows the webhook.", Code: "mc admin service restart ALIAS"},
		{For: minio, Text: "Have the bucket use it.", Code: fmt.Sprintf("mc event add ALIAS/%s arn:minio:sqs::%s:webhook --event put", bucket, name)},
		{For: seaweed, Text: "Run SeaweedFS 4.57 or later, with S3 keys and with its message broker. The keys have it check uploads, and the broker sends the events. With weed server, these options turn both on. The file s3.json has the keys.",
			Code: "weed server -s3 -s3.config=s3.json -mq.broker"},
		{For: seaweed, Text: "Save this as targets.json. If SeaweedFS has other targets already, add this one to them.",
			Code: pretty(map[string]any{"targets": []any{map[string]any{
				"name": name, "type": "webhook", "enabled": true, "allowed_buckets": []string{bucket}, "endpoint": address, "bearer_token": "{token}",
			}}})},
		{For: seaweed, Text: "Give the file to SeaweedFS. Replace FILER with the address of its filer.", Code: "curl -F file=@targets.json http://FILER:8888/etc/s3/notification/"},
		{For: seaweed, Text: "Have the bucket use it. This part " + awsTool + " It replaces other notifications of the bucket.",
			Code: fmt.Sprintf(`%ss3api put-bucket-notification-configuration --bucket %s --notification-configuration '{"QueueConfigurations":[{"Id":"%s","QueueArn":"arn:aws:sqs:us-east-1:000000000000:%s","Events":["s3:ObjectCreated:*"]}]}'`, aws, bucket, name, name)},
		{For: ceph, Text: "Ceph " + awsTool + " Give the tool the keys of the owner of the bucket."},
		{For: ceph, Text: "Tell Ceph the address of the webhook, which it calls a topic. It is persistent, so Ceph keeps events while it can't reach this server. The answer has the ARN of the topic, which is its name.",
			Code: fmt.Sprintf(`%ssns create-topic --name %s --attributes '{"push-endpoint":"%s/{token}","persistent":"true"}'`, aws, name, address)},
		{For: ceph, Text: "Have the bucket report to it. Replace TOPIC-ARN with that ARN. This replaces other notifications of the bucket.",
			Code: fmt.Sprintf(`%ss3api put-bucket-notification-configuration --bucket %s --notification-configuration '{"TopicConfigurations":[{"Id":"%s","TopicArn":"TOPIC-ARN","Events":["s3:ObjectCreated:*"]}]}'`, aws, bucket, name)},
		{For: other, Text: "Have the storage send an event for every new object in the bucket to this address, as an HTTP POST with JSON in the format of Amazon S3. It has to send an event again if the answer isn't 200.", Code: address},
		{For: other, Text: "Have it send this header.", Code: "Authorization: Bearer {token}"},
		{For: other, Text: "If it can't send a header, use this address instead.", Code: address + "/{token}"},
	}
	if u, err := url.Parse(address); err == nil && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()) {
		instructions = slices.Insert(instructions, 0, Instruction{Text: "This server has the address " + u.Hostname() + ". If the storage runs in Docker, that means its own container, so write host.docker.internal instead wherever it is below."})
	}
	return instructions
}

func (g GenericStore) webAppByHand(on On[GenericStoreConfig]) []Instruction {
	const minio, others = "MinIO", "Ceph and others"
	rule, err := webRule(g.AppURL, on.ID)
	if err != nil {
		return []Instruction{{Text: err.Error()}}
	}
	return []Instruction{
		{For: minio, Text: "Allow the web app. Replace ALIAS with the name of your MinIO in mc. If other websites use this MinIO, add them too, with commas.",
			Code: fmt.Sprintf("mc admin config set ALIAS api cors_allow_origin=%q", rule.AllowedOrigins[0])},
		{For: minio, Text: "Restart MinIO.", Code: "mc admin service restart ALIAS"},
		{For: others, Text: "Add this CORS rule to the bucket. The command goes only to your own storage, and replaces the rules that are there.",
			Code: fmt.Sprintf("aws --endpoint-url %s s3api put-bucket-cors --bucket %s --cors-configuration '%s'", on.Settings.Endpoint, on.Settings.Bucket, pretty(map[string]any{"CORSRules": []any{ruleJSON(rule)}}))},
	}
}

var errNotAllowed = errors.New("the storage doesn't allow the web app yet. It may take a moment until it does")

// askAsBrowser asks what a browser asks before it lets the web app use the bucket.
func (g GenericStore) askAsBrowser(ctx context.Context, on On[GenericStoreConfig]) error {
	rule, err := webRule(g.AppURL, on.ID)
	if err != nil {
		return err
	}
	b, err := g.bucket(on)
	if err != nil {
		return err
	}
	to, err := b.download(ctx, TestPath())
	if err != nil {
		return err
	}
	origin := rule.AllowedOrigins[0]
	for method, headers := range map[string][]string{http.MethodPut: {"content-type", checksumHeader}, http.MethodGet: {"range"}} {
		res, _, err := send(ctx, http.MethodOptions, to.URL, map[string]string{
			"Origin": origin, "Access-Control-Request-Method": method, "Access-Control-Request-Headers": strings.Join(headers, ","),
		}, nil)
		if err != nil {
			return err
		}
		allows := func(what, value string) bool {
			list := strings.Split(strings.Join(res.Header.Values("Access-Control-Allow-"+what), ","), ",")
			return slices.ContainsFunc(list, func(v string) bool { v = strings.TrimSpace(v); return v == "*" || strings.EqualFold(v, value) })
		}
		if res.StatusCode/100 != 2 || !allows("Origin", origin) || method != http.MethodGet && !allows("Methods", method) ||
			slices.ContainsFunc(headers, func(h string) bool { return !allows("Headers", h) }) {
			return errNotAllowed
		}
	}
	return nil
}

func (g GenericStore) test(ctx context.Context, w *Work[GenericStoreConfig]) error {
	b, err := g.bucket(w.On)
	if err != nil {
		return err
	}
	return testUploads(ctx, w, b, "Check that the storage can reach "+webhookURL(g.AppURL, w.ID)+", and that it has the newest token.")
}
