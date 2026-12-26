package storagetest

// Disks is a storage.Disks. Without a function, every folder is the right disk.
type Disks struct{ Problem func() error }

func (d Disks) check() error {
	if d.Problem == nil {
		return nil
	}
	return d.Problem()
}

func (d Disks) TagDisk(string, string) error   { return d.check() }
func (d Disks) CheckDisk(string, string) error { return d.check() }
func (d Disks) UntagDisk(string, string) error { return nil }
