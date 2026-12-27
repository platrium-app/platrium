// Package awstest is a small stand-in for the parts of S3 and SQS that the server uses,
// so that tests need no account. It does what AWS is documented to do where the server
// relies on it, such as refusing wrong bytes, or replacing all notifications of a bucket
// at once.
package awstest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"platrium/internal/connectors/awscloud"
)

const (
	// Region is where everything is.
	Region  = "eu-central-1"
	account = "123456789012"
)

// Keys are allowed to do everything.
var Keys = awscloud.Keys{ID: "AKIATEST", Secret: "a-test-secret"}

// Cloud is an account of AWS.
type Cloud struct {
	URL string

	mu      sync.Mutex
	keys    map[string]bool
	deny    map[string]bool
	buckets map[string]*bucket
	queues  map[string]*sqsQueue
	changed chan struct{}
	calls   []string
	// Mute has buckets send no events.
	Mute bool
	// TakesWrongBytes has it store what doesn't fit the hash, as some products do.
	TakesWrongBytes bool
	// WritesTake is how long it takes to store an object with a signed URL.
	WritesTake time.Duration
	hook       func(event string) *http.Request
}

type bucket struct {
	objects map[string][]byte
	config  map[string][]byte // notification, cors, and so on, as they were put
}

type sqsQueue struct {
	name       string
	attributes map[string]string
	messages   []*message
	sent       int
}

type message struct {
	id, body, receipt string
	attempts          int
	from, at          time.Time // hidden until, and sent
}

// New returns an account with these buckets, which works until the test ends.
func New(t testing.TB, buckets ...string) *Cloud {
	c := &Cloud{keys: map[string]bool{Keys.ID: true}, deny: map[string]bool{}, buckets: map[string]*bucket{}, queues: map[string]*sqsQueue{}, changed: make(chan struct{})}
	for _, b := range buckets {
		c.buckets[b] = &bucket{objects: map[string][]byte{}, config: map[string][]byte{
			"publicAccessBlock": []byte(`<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>true</IgnorePublicAcls><BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets></PublicAccessBlockConfiguration>`),
			"versioning":        []byte(`<VersioningConfiguration/>`),
		}}
	}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.CloseClientConnections)
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	return c
}

// Account opens the cloud.
func (c *Cloud) Account() awscloud.Account {
	return awscloud.Account{Region: Region, Keys: Keys, Endpoint: c.URL}
}

// AllowKey has another access key work, or stop working. Signed URLs only work if its
// secret is that of Keys.
func (c *Cloud) AllowKey(id string, allowed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keys[id] = allowed
}

// Webhook has all buckets report over HTTP, with the request that hook makes of an event. As
// real products do, it sends an event again until the answer is 200. The names of events
// have s3: in front, as those of MinIO do.
func (c *Cloud) Webhook(hook func(event string) *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hook = hook
}

// Deny takes a permission away, such as "PUT cors" or "CreateQueue", or gives it back.
func (c *Cloud) Deny(what string, denied bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deny[what] = denied
}

// Configure sets a part of a bucket, such as "cors", to this XML, or removes it.
func (c *Cloud) Configure(bucket, part, xml string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if xml == "" {
		delete(c.buckets[bucket].config, part)
		return
	}
	c.buckets[bucket].config[part] = []byte(xml)
}

// Configured returns a part of a bucket as it was put.
func (c *Cloud) Configured(bucket, part string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.buckets[bucket].config[part])
}

// Objects returns the keys in a bucket.
func (c *Cloud) Objects(bucket string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for k := range c.buckets[bucket].objects {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Queues returns the names of all queues.
func (c *Cloud) Queues() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for name := range c.queues {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// QueueAttribute returns an attribute of a queue.
func (c *Cloud) QueueAttribute(queue, name string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queues[queue].attributes[name]
}

// MakeQueue makes a queue by hand, with an optional policy, and returns its URL.
func (c *Cloud) MakeQueue(name, policy string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queues[name] = c.newQueue(name)
	if policy != "" {
		c.queues[name].attributes["Policy"] = policy
	}
	return c.queueURL(name)
}

// ARN is the name that AWS gives a queue.
func ARN(queue string) string { return "arn:aws:sqs:" + Region + ":" + account + ":" + queue }

// DeleteQueue deletes a queue behind the server's back.
func (c *Cloud) DeleteQueue(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.queues, name)
	c.wake()
}

// Calls returns what was asked for so far.
func (c *Cloud) Calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

func (c *Cloud) queueURL(name string) string { return c.URL + "/" + account + "/" + name }

func (c *Cloud) newQueue(name string) *sqsQueue {
	return &sqsQueue{name: name, attributes: map[string]string{"QueueArn": ARN(name)}}
}

func (c *Cloud) wake() {
	close(c.changed)
	c.changed = make(chan struct{})
}

var credential = regexp.MustCompile(`Credential=([^/]+)/\d+/([a-z0-9-]+)/`)

func (c *Cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	target := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AmazonSQS.")
	isSQS := r.Header.Get("X-Amz-Target") != ""
	signed := credential.FindStringSubmatch(r.Header.Get("Authorization"))
	if r.Method == http.MethodOptions {
		c.preflight(w, r)
		return
	}
	if signed == nil && r.URL.Query().Get("X-Amz-Signature") != "" {
		signed = credential.FindStringSubmatch("Credential=" + r.URL.Query().Get("X-Amz-Credential"))
		if problem := presigned(r); problem != "" {
			s3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", problem)
			return
		}
		if r.Method == http.MethodPut {
			time.Sleep(c.WritesTake)
		}
	}
	c.mu.Lock()
	known := signed != nil && c.keys[signed[1]]
	c.mu.Unlock()
	switch {
	case !known && isSQS:
		sqsError(w, http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
	case !known:
		s3Error(w, http.StatusForbidden, "InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records.")
	case isSQS:
		c.sqs(w, r, target, body)
	default:
		c.s3(w, r, body)
	}
}

// presigned returns why a signed URL can't be used like this.
func presigned(r *http.Request) string {
	names := strings.Split(r.URL.Query().Get("X-Amz-SignedHeaders"), ";")
	for _, n := range names {
		if n != "host" && n != "content-length" && r.Header.Get(n) == "" {
			return "the signed header " + n + " is missing"
		}
	}
	for n := range r.Header {
		if n = strings.ToLower(n); strings.HasPrefix(n, "x-amz-") && !slices.Contains(names, n) {
			return "the header " + n + " isn't signed"
		}
	}
	// Signing it again with what was really sent has to give the same signature.
	q := r.URL.Query()
	signature := q.Get("X-Amz-Signature")
	at, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	if err != nil {
		return err.Error()
	}
	for _, n := range []string{"Algorithm", "Credential", "Date", "SignedHeaders", "Signature"} {
		q.Del("X-Amz-" + n)
	}
	again := &http.Request{Method: r.Method, Host: r.Host, Header: http.Header{}, URL: &url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: q.Encode()}}
	for _, n := range names {
		if n == "content-length" {
			again.ContentLength = r.ContentLength
		} else if n != "host" {
			again.Header.Set(n, r.Header.Get(n))
		}
	}
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping, o.DisableHeaderHoisting = true, true })
	id, _, _ := strings.Cut(r.URL.Query().Get("X-Amz-Credential"), "/")
	signed, _, err := signer.PresignHTTP(r.Context(), aws.Credentials{AccessKeyID: id, SecretAccessKey: Keys.Secret}, again, "UNSIGNED-PAYLOAD", "s3", Region, at)
	if err != nil {
		return err.Error()
	}
	if u, err := url.Parse(signed); err != nil || u.Query().Get("X-Amz-Signature") != signature {
		return "The request signature we calculated does not match the signature you provided."
	}
	return ""
}

// s3 --------------------------------------------------------------------------

func s3Error(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", code, message)
}

var missingConfig = map[string]string{
	"cors": "NoSuchCORSConfiguration", "lifecycle": "NoSuchLifecycleConfiguration", "publicAccessBlock": "NoSuchPublicAccessBlockConfiguration",
}

func (c *Cloud) s3(w http.ResponseWriter, r *http.Request, body []byte) {
	name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	part := ""
	for _, p := range []string{"notification", "cors", "lifecycle", "publicAccessBlock", "versioning", "delete"} {
		if r.URL.Query().Has(p) {
			part = p
		}
	}
	call := strings.TrimSpace(r.Method + " " + part)
	if key != "" {
		call = r.Method + " object"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, call)
	b := c.buckets[name]
	switch {
	case b == nil:
		s3Error(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	case c.deny[call]:
		s3Error(w, http.StatusForbidden, "AccessDenied", "User is not authorized to perform: "+call)
		return
	}
	w.Header().Set("X-Amz-Bucket-Region", Region)
	switch {
	case key != "":
		c.object(w, r, name, b, key, body)
	case part == "delete":
		var in struct {
			Object []struct{ Key string }
		}
		if err := xml.Unmarshal(body, &in); err != nil {
			s3Error(w, http.StatusBadRequest, "MalformedXML", err.Error())
			return
		}
		for _, o := range in.Object {
			delete(b.objects, o.Key)
		}
		io.WriteString(w, "<DeleteResult/>")
	case part == "":
		type object struct{ Key string }
		var out struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []object
		}
		for k := range b.objects {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				out.Contents = append(out.Contents, object{k})
			}
		}
		xml.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet:
		if part == "notification" && b.config[part] == nil {
			io.WriteString(w, "<NotificationConfiguration/>")
			return
		}
		if b.config[part] == nil {
			s3Error(w, http.StatusNotFound, missingConfig[part], "It is not configured")
			return
		}
		w.Write(b.config[part])
	case r.Method == http.MethodDelete:
		delete(b.config, part)
		w.WriteHeader(http.StatusNoContent)
	default:
		if part == "notification" {
			if problem := c.checkNotification(name, body); problem != "" {
				s3Error(w, http.StatusBadRequest, "InvalidArgument", problem)
				return
			}
		}
		b.config[part] = body
	}
}

type notification struct {
	QueueConfiguration []struct {
		ID     string `xml:"Id"`
		Queue  string
		Event  []string
		Filter struct {
			S3Key struct {
				FilterRule []struct{ Name, Value string }
			}
		}
	}
}

func (c *Cloud) checkNotification(bucket string, body []byte) string {
	var n notification
	if err := xml.Unmarshal(body, &n); err != nil {
		return err.Error()
	}
	for _, q := range n.QueueConfiguration {
		found := c.queues[q.Queue[strings.LastIndex(q.Queue, ":")+1:]]
		if found == nil || !strings.Contains(found.attributes["Policy"], "arn:aws:s3:::"+bucket) {
			return "Unable to validate the following destination configurations"
		}
		found.send(`{"Service":"Amazon S3","Event":"s3:TestEvent","Bucket":"` + bucket + `"}`)
	}
	c.wake()
	return ""
}

func (c *Cloud) object(w http.ResponseWriter, r *http.Request, bucketName string, b *bucket, key string, body []byte) {
	data, ok := b.objects[key]
	switch {
	case r.Method == http.MethodPut:
		sum := sha256.Sum256(body)
		if want := r.Header.Get("X-Amz-Checksum-Sha256"); want != "" && want != base64.StdEncoding.EncodeToString(sum[:]) && !c.TakesWrongBytes {
			s3Error(w, http.StatusBadRequest, "BadDigest", "The SHA256 you specified did not match the calculated checksum.")
			return
		}
		b.objects[key] = body
		c.notify(bucketName, b, key)
	case !ok && r.Method == http.MethodHead:
		w.WriteHeader(http.StatusNotFound)
	case !ok && r.Method == http.MethodGet:
		s3Error(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
	case r.Method == http.MethodDelete:
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

// preflight answers what a browser asks first, by the CORS rules of the bucket.
func (c *Cloud) preflight(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	var cors struct {
		CORSRule []struct{ AllowedOrigin, AllowedMethod, AllowedHeader []string }
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.buckets[name]; b != nil {
		xml.Unmarshal(b.config["cors"], &cors)
	}
	for _, rule := range cors.CORSRule {
		if slices.Contains(rule.AllowedOrigin, r.Header.Get("Origin")) && slices.Contains(rule.AllowedMethod, r.Header.Get("Access-Control-Request-Method")) {
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			w.Header().Set("Access-Control-Allow-Methods", strings.Join(rule.AllowedMethod, ", "))
			w.Header().Set("Access-Control-Allow-Headers", strings.Join(rule.AllowedHeader, ", "))
			return
		}
	}
	s3Error(w, http.StatusForbidden, "AccessForbidden", "CORSResponse: This CORS request is not allowed.")
}

// call sends an event until it is taken.
func call(hook func(string) *http.Request, event string) {
	for range 200 {
		if res, err := http.DefaultClient.Do(hook(event)); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// event says that an object is there. Keys are escaped, as those of S3 are.
func event(prefix, bucket, key string) string {
	return fmt.Sprintf(`{"Records":[{"eventName":"%sObjectCreated:Put","s3":{"bucket":{"name":%q},"object":{"key":%q}}}]}`, prefix, bucket, url.QueryEscape(key))
}

// notify sends the event about a new object.
func (c *Cloud) notify(bucketName string, b *bucket, key string) {
	if c.hook != nil && !c.Mute {
		go call(c.hook, event("s3:", bucketName, key))
	}
	if c.Mute || b.config["notification"] == nil {
		return
	}
	var n notification
	if xml.Unmarshal(b.config["notification"], &n) != nil {
		return
	}
	for _, q := range n.QueueConfiguration {
		for _, rule := range q.Filter.S3Key.FilterRule {
			if found := c.queues[q.Queue[strings.LastIndex(q.Queue, ":")+1:]]; found != nil && strings.HasPrefix(key, rule.Value) {
				found.send(event("", bucketName, key))
			}
		}
	}
	c.wake()
}

// sqs -------------------------------------------------------------------------

func sqsError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.sqs#" + code, "message": message})
}

func (q *sqsQueue) send(body string) {
	q.sent++
	q.messages = append(q.messages, &message{id: fmt.Sprintf("m%d", q.sent), body: body, at: time.Now()})
}

type sqsRequest struct {
	QueueName, QueueUrl, MessageBody string
	Attributes                       map[string]string
	AttributeNames                   []string
	MaxNumberOfMessages              int
	WaitTimeSeconds                  int
	VisibilityTimeout                int
	Entries                          []struct {
		Id, ReceiptHandle string
		VisibilityTimeout int
	}
}

func (c *Cloud) sqs(w http.ResponseWriter, r *http.Request, call string, body []byte) {
	var in sqsRequest
	if err := json.Unmarshal(body, &in); err != nil {
		sqsError(w, http.StatusBadRequest, "InvalidParameterValue", err.Error())
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, call)
	if c.deny[call] {
		sqsError(w, http.StatusForbidden, "AccessDenied", "User is not authorized to perform: sqs:"+call)
		return
	}
	name := in.QueueName
	if name == "" {
		name = in.QueueUrl[strings.LastIndex(in.QueueUrl, "/")+1:]
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		json.NewEncoder(w).Encode(v)
	}
	if call == "CreateQueue" {
		if c.queues[name] == nil {
			c.queues[name] = c.newQueue(name)
			for k, v := range in.Attributes {
				c.queues[name].attributes[k] = v
			}
		}
		reply(map[string]string{"QueueUrl": c.queueURL(name)})
		return
	}
	q := c.queues[name]
	if q == nil {
		sqsError(w, http.StatusBadRequest, "QueueDoesNotExist", "The specified queue does not exist.")
		return
	}
	switch call {
	case "GetQueueUrl":
		reply(map[string]string{"QueueUrl": c.queueURL(name)})
	case "GetQueueAttributes":
		out := map[string]string{}
		for _, name := range in.AttributeNames {
			if v, ok := q.attributes[name]; ok {
				out[name] = v
			}
			hidden := 0
			for _, m := range q.messages {
				if m.from.After(time.Now()) {
					hidden++
				}
			}
			switch name {
			case "ApproximateNumberOfMessages":
				out[name] = strconv.Itoa(len(q.messages) - hidden)
			case "ApproximateNumberOfMessagesNotVisible":
				out[name] = strconv.Itoa(hidden)
			case "ApproximateNumberOfMessagesDelayed":
				out[name] = "0"
			}
		}
		reply(map[string]any{"Attributes": out})
	case "SetQueueAttributes":
		for k, v := range in.Attributes {
			q.attributes[k] = v
		}
		reply(struct{}{})
	case "DeleteQueue":
		delete(c.queues, name)
		c.wake()
		reply(struct{}{})
	case "SendMessage":
		if len(in.MessageBody) > 1<<20 {
			sqsError(w, http.StatusBadRequest, "InvalidParameterValue", "One or more parameters are invalid.")
			return
		}
		q.send(in.MessageBody)
		c.wake()
		reply(map[string]string{"MessageId": fmt.Sprintf("m%d", q.sent)})
	case "ReceiveMessage":
		c.receive(r, name, in, reply, func() {
			sqsError(w, http.StatusBadRequest, "QueueDoesNotExist", "The specified queue does not exist.")
		})
	case "DeleteMessageBatch", "ChangeMessageVisibilityBatch":
		var ok []map[string]string
		for _, e := range in.Entries {
			if call == "DeleteMessageBatch" {
				q.messages = slices.DeleteFunc(q.messages, func(m *message) bool { return m.receipt == e.ReceiptHandle })
			}
			for _, m := range q.messages {
				if m.receipt == e.ReceiptHandle {
					m.from = time.Now().Add(time.Duration(e.VisibilityTimeout) * time.Second)
				}
			}
			ok = append(ok, map[string]string{"Id": e.Id})
		}
		c.wake()
		reply(map[string]any{"Successful": ok, "Failed": []any{}})
	default:
		sqsError(w, http.StatusBadRequest, "UnsupportedOperation", call)
	}
}

// receive waits like SQS does. It is called with the lock, and returns with it.
func (c *Cloud) receive(r *http.Request, name string, in sqsRequest, reply func(any), gone func()) {
	until := time.Now().Add(time.Duration(in.WaitTimeSeconds) * time.Second)
	for r.Context().Err() == nil {
		q := c.queues[name]
		if q == nil {
			gone()
			return
		}
		now, next := time.Now(), until
		var out []map[string]any
		for _, m := range q.messages {
			if m.from.After(now) {
				if m.from.Before(next) {
					next = m.from
				}
				continue
			}
			if len(out) == max(in.MaxNumberOfMessages, 1) {
				break
			}
			m.attempts++
			m.from = now.Add(time.Duration(in.VisibilityTimeout) * time.Second)
			m.receipt = fmt.Sprintf("%s-%d", m.id, m.attempts)
			out = append(out, map[string]any{
				"MessageId": m.id, "Body": m.body, "ReceiptHandle": m.receipt,
				"Attributes": map[string]string{"ApproximateReceiveCount": fmt.Sprint(m.attempts), "SentTimestamp": fmt.Sprint(m.at.UnixMilli())},
			})
		}
		if len(out) > 0 || !now.Before(until) {
			reply(map[string]any{"Messages": out})
			return
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-r.Context().Done():
		case <-changed:
		case <-time.After(time.Until(next)):
		}
		c.mu.Lock()
	}
}
