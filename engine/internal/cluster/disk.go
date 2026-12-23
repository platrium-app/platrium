package cluster

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"platrium/internal/infra/kvstore"
)

// diskIDFile is a file on every attached disk that says which installation the
// disk belongs to.
const diskIDFile = "cluster-id"

// ClaimDisk checks that dir is the disk that belongs to a storage backend of this
// installation. A disk that isn't mounted looks like an empty folder. Without
// this check, new files would go there and all the old ones would seem lost.
//
// The first time a backend is used, its folder is made and gets the ID file.
func (c *Cluster) ClaimDisk(ctx context.Context, backendID, dir string) error {
	where, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	file := filepath.Join(where, diskIDFile)

	raw, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("failed to read the cluster ID of the disk: %w", err)
	}
	found := strings.TrimSpace(string(raw))
	if err == nil && found != c.ID {
		return fmt.Errorf("the disk at %s belongs to installation %q, and this one is %s", where, found, c.ID)
	}

	// The key-value store remembers that the file was written.
	claimedKey := kvstore.Key{Namespace: kvstore.NSInstanceConfig, ID: "disk/" + backendID}
	claimed, err := readKV(ctx, c.kv, claimedKey)
	if err != nil {
		return fmt.Errorf("failed to look up the disk: %w", err)
	}
	if found == "" {
		if claimed != "" {
			return fmt.Errorf("the disk of storage %q is not at %s: the file %s is missing. "+
				"Check that it is mounted, and that the engine was started from the right folder", backendID, where, diskIDFile)
		}
		if err := os.MkdirAll(where, 0o755); err != nil {
			return fmt.Errorf("failed to make the storage folder: %w", err)
		}
		if err := writeFile(file, c.ID+"\n"); err != nil {
			return fmt.Errorf("failed to write the cluster ID to the disk: %w", err)
		}
	}
	if claimed != "" {
		return nil
	}
	return c.kv.WriteTx(ctx, func(tx kvstore.Tx) error { return tx.Set(claimedKey, []byte(c.ID)) })
}

// writeFile writes a file so that a crash leaves either all of it or none.
func writeFile(name, content string) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
	if err := errors.Join(err, tmp.Chmod(0o644), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}
