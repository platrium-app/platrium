package notifications

import "time"

// TypeStorageChanged is the type of StorageChanged.
const TypeStorageChanged Type = "STORAGE_CHANGED"

// StorageTopic is what to follow to hear of StorageChanged.
const StorageTopic = "storage_backends"

// StorageChanged says that something about the storage backends changed, but not what.
// It is for the engines and workers, and for administrators who are looking at them.
type StorageChanged struct{}

func (StorageChanged) Type() Type { return TypeStorageChanged }

func (StorageChanged) Subject() (string, int64) { return StorageTopic, time.Now().UnixNano() }

func (StorageChanged) Live() bool { return true }
