package storage_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
)

func genericSettings(cloud *awstest.Cloud) storage.GenericStoreConfig {
	return storage.GenericStoreConfig{Endpoint: cloud.URL + "/", Bucket: "files", Region: awstest.Region, Style: "path", KeyID: awstest.Keys.ID, Secret: awstest.Keys.Secret}
}

func TestGenericStoreContract(t *testing.T) {
	storagetest.Run(t, storage.GenericStoreType, "b1", func(t *testing.T, _ storage.Queues) (storage.Backend, queue.Queue) {
		cloud := awstest.New(t, "files")
		on := storage.On[storage.GenericStoreConfig]{ID: "b1", Settings: genericSettings(cloud)}
		q := queue.NewMemory().Queue("events")
		// What Backends.Report does, without a database.
		hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			paths, err := storage.GenericStore{}.Reported(on, body)
			if err == nil {
				body, err = json.Marshal(paths)
			}
			if err == nil {
				err = q.PublishAndWait(r.Context(), body)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
			}
		}))
		t.Cleanup(hook.Close)
		t.Cleanup(hook.CloseClientConnections)
		cloud.Webhook(func(event string) *http.Request {
			r, _ := http.NewRequest(http.MethodPost, hook.URL, strings.NewReader(event))
			return r
		})
		b, err := storage.GenericStore{}.Open(t.Context(), on)
		if err != nil {
			t.Fatal(err)
		}
		return b, q
	})
}

func TestAddressesOfGenericStores(t *testing.T) {
	cloud := awstest.New(t, "files")
	for address, ok := range map[string]bool{
		cloud.URL: true, "storage.example.com": false, "ftp://storage.example.com": false, cloud.URL + "/files": false,
		"http://me:pass@storage.example.com": false, cloud.URL + "?a=b": false, "": false,
	} {
		c := genericSettings(cloud)
		c.Endpoint = address
		if err := (storage.GenericStore{}).Check(t.Context(), storage.On[storage.GenericStoreConfig]{ID: "b", Settings: c}); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
	// It is no storage of AWS, and nobody should look for the problem there.
	c := genericSettings(cloud)
	c.KeyID = "wrong"
	if err := (storage.GenericStore{}).Check(t.Context(), storage.On[storage.GenericStoreConfig]{ID: "b", Settings: c}); err == nil || err.Error() != "the storage doesn't know this access key" {
		t.Errorf("wrong keys: %v", err)
	}
	c.Endpoint = "http://127.0.0.1:1"
	if err := (storage.GenericStore{}).Check(t.Context(), storage.On[storage.GenericStoreConfig]{ID: "b", Settings: c}); err == nil || !strings.HasPrefix(err.Error(), "the storage can't be reached: dial") {
		t.Errorf("nobody there: %v", err)
	}
	c = genericSettings(cloud)
	c.Style, c.Endpoint = "host", "https://storage.example.com"
	b, err := storage.GenericStore{}.Open(t.Context(), storage.On[storage.GenericStoreConfig]{ID: "b", Settings: c})
	if err != nil {
		t.Fatal(err)
	}
	up, err := b.GenerateChunkUploadURLs(t.Context(), map[string]storage.ChunkUploadInfo{hashOf(nil): {Path: "chunk/x", Size: 4}})
	if err != nil || !strings.HasPrefix(up[hashOf(nil)].URL, "https://files.storage.example.com/chunk/x?") {
		t.Errorf("uploads go to %v, %v", up, err)
	}
}
