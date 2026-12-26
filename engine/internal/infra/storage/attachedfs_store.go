package storage

import (
	"context"
	"encoding/json"
	"time"

	"platrium/internal/infra/kvstore"
)

// UploadSession is one chunk that a client may write to an attached file system.
// It is found by its staging ID, which is in the upload URL and names the file the
// bytes are staged in. The staging ID is this backend's own business; the WriteID,
// which ends up in the chunk's name, comes from the storage manager.
type UploadSession struct {
	Hash    string `json:"hash"`
	WriteID string `json:"write_id"`
	// Path is where the chunk goes, relative to the mount.
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// AttachedFSStore keeps the upload sessions of attached file systems.
type AttachedFSStore interface {
	SetUpload(ctx context.Context, stagingId string, upload UploadSession) error
	GetUpload(ctx context.Context, stagingId string) (UploadSession, error)
	DeleteUpload(ctx context.Context, stagingId string) error
}

const uploadSessionTTL = 24 * time.Hour

type attachedFSStore struct {
	store kvstore.KVStore
}

func NewAttachedFSStore(store kvstore.KVStore) AttachedFSStore {
	return &attachedFSStore{store: store}
}

func uploadKey(stagingId string) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSAttachedFSWrites, ID: stagingId}
}

func (r *attachedFSStore) SetUpload(ctx context.Context, stagingId string, upload UploadSession) error {
	raw, err := json.Marshal(upload)
	if err != nil {
		return err
	}
	return r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
		return tx.Set(uploadKey(stagingId), raw, kvstore.WithTTL(uploadSessionTTL))
	})
}

func (r *attachedFSStore) GetUpload(ctx context.Context, stagingId string) (UploadSession, error) {
	var out UploadSession
	err := r.store.ReadTx(ctx, func(tx kvstore.Tx) error {
		raw, err := tx.Get(uploadKey(stagingId))
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, &out)
	})
	return out, err
}

func (r *attachedFSStore) DeleteUpload(ctx context.Context, stagingId string) error {
	return r.store.WriteTx(ctx, func(tx kvstore.Tx) error {
		return tx.Delete(uploadKey(stagingId))
	})
}
