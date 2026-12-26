package cluster

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// These files are on every attached disk, and say which installation and which of its
// storage backends the disk belongs to. A disk that isn't mounted looks like an empty
// folder. Without them, new files would go there and all the old ones would seem lost.
const (
	clusterIDFile = "cluster-id"
	storageIDFile = "storage-id"
)

// TagDisk marks a folder as the disk of a storage backend. It is refused if the folder
// belongs to anything else.
func (c *Cluster) TagDisk(storageID, folder string) error {
	installation, storage, err := c.readTags(storageID, folder)
	if err != nil {
		return err
	}
	// The cluster ID comes last, so a disk that has it has both.
	if storage == "" {
		err = writeFile(filepath.Join(folder, storageIDFile), storageID+"\n")
	}
	if err == nil && installation == "" {
		err = writeFile(filepath.Join(folder, clusterIDFile), c.ID+"\n")
	}
	if err != nil {
		return fmt.Errorf("the folder can't be marked: %w", err)
	}
	return nil
}

// CheckDisk returns why a folder isn't the disk that TagDisk marked for a storage
// backend.
func (c *Cluster) CheckDisk(storageID, folder string) error {
	installation, storage, err := c.readTags(storageID, folder)
	switch {
	case err != nil:
		return err
	case installation == "":
		return fmt.Errorf("the disk isn't at %s: the file %s is missing. Check that it is mounted", folder, clusterIDFile)
	case storage == "":
		return c.TagDisk(storageID, folder) // only the cluster was noted so far
	}
	return nil
}

// UntagDisk lets another storage backend have the folder.
func (c *Cluster) UntagDisk(storageID, folder string) error {
	installation, storage, err := c.readTags(storageID, folder)
	if err != nil || installation == "" && storage == "" {
		return err
	}
	for _, name := range []string{clusterIDFile, storageIDFile} {
		if err := os.Remove(filepath.Join(folder, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// readTags returns what is noted on a disk, and an error if it is something else than
// this storage backend. Whatever isn't noted is empty.
func (c *Cluster) readTags(storageID, folder string) (installation, storage string, err error) {
	if installation, err = readTag(folder, clusterIDFile); err != nil {
		return "", "", err
	}
	if installation != "" && installation != c.ID {
		return "", "", fmt.Errorf("the folder %s belongs to another installation, %s, and this one is %s", folder, installation, c.ID)
	}
	if storage, err = readTag(folder, storageIDFile); err != nil {
		return "", "", err
	}
	if storage != "" && storage != storageID {
		return "", "", fmt.Errorf("the folder %s belongs to another storage backend, %s", folder, storage)
	}
	return installation, storage, nil
}

func readTag(folder, name string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(folder, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("failed to read whose disk it is: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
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
