package graphql

import (
	"platrium/internal/authz"
	"platrium/internal/orchestrator"
)

func mapStorageSettings(s *orchestrator.StorageSettings) *StorageSettings {
	return &StorageSettings{
		PrivateDriveQuota: s.PrivateDrives, SharedDriveQuota: s.SharedDrives, CountVersions: s.CountVersions,
		TotalUsed: s.Total.Used, TotalQuota: s.Total.Limit,
	}
}

func mapAdminDrive(d *orchestrator.ManagedDrive, p authz.Principal) *AdminDrive {
	out := &AdminDrive{ID: d.ID, Name: d.Name, Metadata: mapDriveMetadata(d.Type, d.Storage), LimitKind: d.LimitKind}
	if u := d.Owner; u != nil {
		out.Owner = &DirectorySubject{Type: string(authz.SubjectUser), ID: u.ID, Name: u.DisplayName, Email: &u.Email, IsYou: u.ID == p.UserID}
	}
	return out
}
