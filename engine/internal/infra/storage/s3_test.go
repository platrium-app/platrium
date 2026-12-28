package storage_test

import (
	"net/url"
	"strings"
	"testing"

	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
)

func s3Settings() storage.S3Config {
	return storage.S3Config{Bucket: "files", Region: awstest.Region, KeyID: awstest.Keys.ID, Secret: awstest.Keys.Secret}
}

func openS3(t *testing.T, cloud *awstest.Cloud) storage.Backend {
	t.Helper()
	b, err := storage.S3{Endpoint: cloud.URL}.Open(t.Context(), storage.On[storage.S3Config]{ID: "b1", Settings: s3Settings()})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestS3Contract(t *testing.T) {
	storagetest.Run(t, "s3", "b1", func(t *testing.T, _ storage.Queues) (storage.Backend, queue.Queue) {
		cloud := awstest.New(t, "files")
		queues, err := queue.SQSDriver{Account: cloud.Account()}.Open(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		address := cloud.MakeQueue("events", "")
		cloud.Configure("files", "notification", `<NotificationConfiguration><QueueConfiguration><Id>a</Id><Queue>`+awstest.ARN("events")+
			`</Queue><Event>s3:ObjectCreated:*</Event><Filter><S3Key><FilterRule><Name>prefix</Name><Value>chunk/</Value></FilterRule></S3Key></Filter></QueueConfiguration></NotificationConfiguration>`)
		q, err := queues.External(queue.Attributes{queue.SQSURL: address, queue.SQSRegion: awstest.Region})
		if err != nil {
			t.Fatal(err)
		}
		return openS3(t, cloud), q
	})
}

// S3 only checks the hash and the size if they are signed headers. It ignores them in the URL.
func TestS3SignsTheHashAndTheSizeAsHeaders(t *testing.T) {
	b := openS3(t, awstest.New(t, "files"))
	hash := hashOf([]byte("data"))
	ups, err := b.GenerateChunkUploadURLs(t.Context(), map[fsops.ChunkID]storage.ChunkUploadInfo{chunkOf(hash): {WriteID: "w", Path: "chunk/x", Size: 4}})
	if err != nil {
		t.Fatal(err)
	}
	up := ups[chunkOf(hash)]
	u, err := url.Parse(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); up.Headers["x-amz-checksum-sha256"] == "" || !strings.Contains(q.Get("X-Amz-SignedHeaders"), "x-amz-checksum-sha256") ||
		!strings.Contains(q.Get("X-Amz-SignedHeaders"), "content-length") || q.Has("X-Amz-Checksum-Sha256") {
		t.Errorf("signed %q with the headers %v", up.URL, up.Headers)
	}
	if strings.Contains(up.URL, awstest.Keys.Secret) {
		t.Error("the secret is in the URL")
	}
}

func TestS3ReadsEvents(t *testing.T) {
	e := openS3(t, awstest.New(t, "files")).UploadEvents()
	record := func(event, bucket, key string) string {
		return `{"eventName":"` + event + `","s3":{"bucket":{"name":"` + bucket + `"},"object":{"key":"` + key + `"}}}`
	}
	for message, want := range map[string]string{
		`{"Records":[` + record("ObjectCreated:Put", "files", "chunk/a+b%2Bc") + `,` + record("ObjectCreated:CompleteMultipartUpload", "files", "d") + `]}`: "chunk/a b+c d",
		`{"Records":[` + record("ObjectRemoved:Delete", "files", "a") + `]}`:                                                                                "",
		`{"Records":[` + record("ObjectCreated:Put", "other", "a") + `]}`:                                                                                   "",
		`{"Event":"s3:TestEvent","Bucket":"files"}`:                                                                                                         "",
		`not JSON`: "",
	} {
		got, err := e.Parse([]byte(message))
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %q, %v", message, got, err)
		}
	}
}
