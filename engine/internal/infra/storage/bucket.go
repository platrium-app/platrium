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
	"platrium/internal/fsops"
)

const (
	// uploadsLast is how long an upload URL works. It is long because a client asks for
	// many at once, and may have a slow connection. A URL is only good for the bytes that
	// it was made for.
	uploadsLast = 12 * time.Hour
	// testLasts is how long the event about the test object may take.
	testLasts = 5 * time.Minute
	// atOnce is how many requests about objects run at once.
	atOnce = 16
	// deleteBatch is how many objects one request can delete.
	deleteBatch = 1000
)

// bucket is storage with the API of S3, at Amazon or elsewhere. Types differ in how it is
// set up, and in how it reports what arrived.
type bucket struct {
	id, name string
	// who is what errors call the storage, such as AWS.
	who     string
	client  *s3.Client
	presign *s3.PresignClient
	events  UploadEvents
}

var _ Backend = (*bucket)(nil)

func newBucket(who, id, name string, client *s3.Client, events UploadEvents) *bucket {
	return &bucket{id: id, name: name, who: who, client: client, events: events, presign: s3.NewPresignClient(client, func(o *s3.PresignOptions) {
		o.Presigner = v4.NewSigner(func(o *v4.SignerOptions) {
			o.DisableURIPathEscaping = true // as S3 wants it
			// Otherwise the hash would be in the URL, where S3 doesn't check it.
			o.DisableHeaderHoisting = true
		})
	})}
}

func newS3Client(c aws.Config, pathStyle bool, more ...func(*s3.Options)) *s3.Client {
	return s3.NewFromConfig(c, append(more, func(o *s3.Options) {
		o.UsePathStyle = pathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})...)
}

var validBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func checkBucketName(name string) error {
	if !validBucket.MatchString(name) {
		return fmt.Errorf("%q can't be the name of a bucket. Enter only the name, without an address", name)
	}
	return nil
}

// reach returns why the bucket can't be reached. A HEAD request would be simpler, but its
// answer never says what is wrong.
func (b *bucket) reach(ctx context.Context) error {
	_, err := b.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &b.name, MaxKeys: aws.Int32(1)})
	var res *awshttp.ResponseError
	if errors.As(err, &res) && res.Response != nil {
		if region, ours := res.Response.Header.Get("X-Amz-Bucket-Region"), b.client.Options().Region; region != "" && region != ours {
			return fmt.Errorf("the bucket %s is in the region %s, and not in %s", b.name, region, ours)
		}
	}
	if awscloud.Code(err) == "NoSuchBucket" {
		return fmt.Errorf("there is no bucket called %s. Create it first", b.name)
	}
	return b.explain(err)
}

// look warns of settings of the bucket that would do harm.
func (b *bucket) look(ctx context.Context, warn func(string)) {
	// Not every product has these settings.
	unknown := func(err error) bool { return awscloud.Status(err) == http.StatusNotImplemented }

	versioning, err := b.client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: &b.name})
	switch {
	case unknown(err):
	case err != nil:
		warn("The server may not see whether versioning is on for the bucket. If it is, deleted files keep taking up space.")
	case versioning.Status == types.BucketVersioningStatusEnabled:
		warn("Versioning is on for the bucket, so deleted files keep taking up space there. Platrium has versions of its own and doesn't need it.")
	}

	lifecycle, err := b.client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: &b.name})
	switch {
	case unknown(err) || awscloud.Code(err) == "NoSuchLifecycleConfiguration":
	case err != nil:
		warn("The server may not see the lifecycle rules of the bucket. Check that none of them deletes or archives files.")
	case slices.ContainsFunc(lifecycle.Rules, harmful):
		warn("A lifecycle rule of the bucket deletes or archives files. Files in Platrium would be lost or stop opening. Turn it off for this bucket.")
	}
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

// ruleID names what we add to a bucket, so that it can be told from what others added.
func ruleID(backendID string) string { return "platrium-" + backendID }

// webRule lets the web app reach the bucket from the browser.
func webRule(appURL, backendID string) (types.CORSRule, error) {
	u, err := url.Parse(appURL)
	if err != nil || u.Host == "" {
		return types.CORSRule{}, fmt.Errorf("APP_URL is not the address of a website: %q", appURL)
	}
	return types.CORSRule{
		ID: aws.String(ruleID(backendID)), AllowedOrigins: []string{u.Scheme + "://" + u.Host},
		AllowedMethods: []string{http.MethodGet, http.MethodHead, http.MethodPut},
		AllowedHeaders: []string{"content-type", "range", checksumHeader},
		ExposeHeaders:  []string{"Content-Length", "Content-Range", "ETag"}, MaxAgeSeconds: aws.Int32(3600),
	}, nil
}

// ruleJSON is a rule as command line tools and AWS want it.
func ruleJSON(r types.CORSRule) map[string]any {
	return map[string]any{
		"ID": r.ID, "AllowedOrigins": r.AllowedOrigins, "AllowedMethods": r.AllowedMethods,
		"AllowedHeaders": r.AllowedHeaders, "ExposeHeaders": r.ExposeHeaders, "MaxAgeSeconds": r.MaxAgeSeconds,
	}
}

// checksumHeader has S3 refuse other bytes than those with this hash.
const checksumHeader = "x-amz-checksum-sha256"

// upload returns where to send an object with this hash and size.
func (b *bucket) upload(ctx context.Context, key string, hash []byte, size int64) (Upload, error) {
	req, err := b.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: &b.name, Key: &key, ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(hash)),
		ContentLength: &size,
	}, s3.WithPresignExpires(uploadsLast))
	if err != nil {
		return Upload{}, b.explain(err)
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
func (b *bucket) GenerateChunkUploadURLs(ctx context.Context, chunks map[string]ChunkUploadInfo) (map[string]Upload, error) {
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

func (b *bucket) download(ctx context.Context, key string) (DownloadURL, error) {
	expires := time.Now().Add(downloadURLLifetime)
	req, err := b.presign.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: &key}, s3.WithPresignExpires(downloadURLLifetime))
	if err != nil {
		return DownloadURL{}, b.explain(err)
	}
	return DownloadURL{URL: req.URL, ExpiresAt: expires}, nil
}

// GenerateChunkDownloadURLs implements Backend.
func (b *bucket) GenerateChunkDownloadURLs(ctx context.Context, copies []fsops.ChunkCopy) (map[string]DownloadURL, error) {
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
func (b *bucket) DeleteChunks(ctx context.Context, copies []fsops.ChunkCopy) error {
	keys := make([]string, len(copies))
	for i, c := range copies {
		keys[i] = chunkKey(c)
	}
	return b.delete(ctx, keys...)
}

func (b *bucket) delete(ctx context.Context, keys ...string) error {
	var failed []error
	for batch := range slices.Chunk(keys, deleteBatch) {
		in := &types.Delete{Quiet: aws.Bool(true)}
		for _, k := range batch {
			in.Objects = append(in.Objects, types.ObjectIdentifier{Key: aws.String(k)})
		}
		out, err := b.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &b.name, Delete: in})
		if err != nil {
			failed = append(failed, b.explain(err))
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
	room := make(chan struct{}, atOnce)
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
func (b *bucket) ChunkSizes(ctx context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	var mu sync.Mutex
	sizes := make(map[fsops.ChunkCopy]int64, len(copies))
	err := parallel(ctx, copies, func(ctx context.Context, c fsops.ChunkCopy) error {
		out, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &b.name, Key: aws.String(chunkKey(c))})
		if awscloud.Status(err) == http.StatusNotFound {
			return nil
		}
		if err != nil {
			return b.explain(err)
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
func (b *bucket) FindChunks(ctx context.Context, hashes []string) ([]fsops.ChunkCopy, error) {
	var mu sync.Mutex
	var copies []fsops.ChunkCopy
	err := parallel(ctx, hashes, func(ctx context.Context, hash string) error {
		out, err := b.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &b.name, Prefix: aws.String(chunkPathPrefix(hash))})
		if err != nil {
			return b.explain(err)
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
func (b *bucket) UploadEvents() UploadEvents { return b.events }

// createdIn returns the paths of the objects that an event in the format of S3 says were
// stored in a bucket. Some products write the name of the event with s3: in front.
func createdIn(bucket string, message []byte) ([]string, error) {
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
		return nil, err
	}
	var paths []string
	for _, r := range e.Records {
		key, err := url.QueryUnescape(r.S3.Object.Key)
		if err == nil && strings.HasPrefix(strings.TrimPrefix(r.EventName, "s3:"), "ObjectCreated:") && r.S3.Bucket.Name == bucket {
			paths = append(paths, key)
		}
	}
	return paths, nil
}

// putTest uploads a test object like a client does, and makes sure that the storage refuses
// other bytes, and another number of them. Nothing looks at a chunk again once it is stored.
func (b *bucket) putTest(ctx context.Context, p string) error {
	content := []byte(p)
	hash := sha256.Sum256(content)
	for _, try := range []struct {
		size    int
		content []byte
		wrong   string
	}{
		{len(content), bytes.ToUpper(content), "content"},
		{len(content) + 1, content, "size"},
		{len(content), content, ""},
	} {
		up, err := b.upload(ctx, p, hash[:], int64(try.size))
		if err != nil {
			return err
		}
		res, answer, err := send(ctx, http.MethodPut, up.URL, up.Headers, try.content)
		if err != nil {
			return err
		}
		switch took := res.StatusCode/100 == 2; {
		case took && try.wrong != "":
			return errors.Join(fmt.Errorf("the bucket took a file with the wrong %s, so uploads to it aren't safe", try.wrong), b.delete(ctx, p))
		case !took && try.wrong == "":
			return fmt.Errorf("a test file can't be uploaded. The keys need the permission s3:PutObject. %s", b.says(res, answer))
		}
	}
	return nil
}

// readTest downloads a test object, and deletes it.
func (b *bucket) readTest(ctx context.Context, p string) error {
	u, err := b.download(ctx, p)
	if err != nil {
		return err
	}
	res, answer, err := send(ctx, http.MethodGet, u.URL, nil, nil)
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 || string(answer) != p {
		return fmt.Errorf("the test file can't be downloaded. The keys need the permission s3:GetObject. %s", b.says(res, answer))
	}
	if err := b.delete(ctx, p); err != nil {
		return fmt.Errorf("the test file %s can't be deleted. The keys need the permission s3:DeleteObject: %w", path.Base(p), err)
	}
	return nil
}

// tryKeys does everything that the server does with a bucket.
func (b *bucket) tryKeys(ctx context.Context) error {
	if err := b.reach(ctx); err != nil {
		return err
	}
	p := TestPath()
	if err := b.putTest(ctx, p); err != nil {
		return err
	}
	return b.readTest(ctx, p)
}

// testUploads is the step that does what a client does. It is done once the event about it
// came through the queue and the worker. lost says what to check if it never comes.
func testUploads[S any](ctx context.Context, w *Work[S], b *bucket, lost string) error {
	if p := w.Results["test_path"]; p != "" && w.Arrived(p) {
		return b.readTest(ctx, p)
	}
	p := TestPath()
	w.Set("test_path", p)
	if err := b.putTest(ctx, p); err != nil {
		return err
	}
	return Wait{
		For: "The test file is stored. Now its event has to arrive in the queue, which usually takes a few seconds.", AtMost: testLasts,
		Otherwise: "The event about the test file never arrived. " + lost,
	}
}

var s3Message = regexp.MustCompile(`(?s)<Message>(.*?)</Message>`)

func (b *bucket) says(res *http.Response, answer []byte) string {
	if m := s3Message.FindSubmatch(answer); m != nil {
		return b.who + " says: " + string(m[1])
	}
	return fmt.Sprintf("%s answered with %d", b.who, res.StatusCode)
}

func (b *bucket) explain(err error) error { return awscloud.ExplainFrom(b.who, err) }

// send does a request like a client does, without any keys.
func send(ctx context.Context, method, url string, headers map[string]string, body []byte) (res *http.Response, answer []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, errors.New("the bucket can't be reached with a signed URL")
	}
	defer res.Body.Close()
	answer, err = io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return res, answer, err
}
