// Package transfertest has helpers that put a single file into a drive through the
// same plan-and-commit path uploads use, for tests that need a file to exist.
package transfertest

import (
	"context"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
)

// FileParams describes a file to create.
type FileParams struct {
	Actor    authz.Principal
	ParentID string
	Name     string
	Size     int64
	MimeType string
	// HexHashes are the ordered SHA-256 chunk hashes of the content.
	HexHashes   []string
	VersionName string
}

// VersionParams describes new content for an existing file.
type VersionParams struct {
	Actor         authz.Principal
	FileID        string
	Size          int64
	MimeType      string
	HexHashes     []string
	VersionName   string
	BaseVersionID string
	Force         bool
	LockID        string
}

// CreateFile plans and commits one new file and returns its ID.
func CreateFile(ctx context.Context, f *fstransfer.Transfers, p FileParams) (string, error) {
	res, err := planAndCommit(ctx, f, p.Actor, fstransfer.PlanEntry{
		Ref: "f", Kind: fstransfer.EntryFile, ParentID: p.ParentID, Name: p.Name,
		Size: p.Size, MimeType: p.MimeType, VersionName: p.VersionName,
	}, p.HexHashes)
	if err != nil {
		return "", err
	}
	return res.FileID, nil
}

// CommitVersion plans and commits new content for an existing file.
func CommitVersion(ctx context.Context, f *fstransfer.Transfers, p VersionParams) (*fsops.FileVersion, error) {
	res, err := planAndCommit(ctx, f, p.Actor, fstransfer.PlanEntry{
		Ref: "v", Kind: fstransfer.EntryFile, FileID: p.FileID, BaseVersionID: p.BaseVersionID, Force: p.Force, LockID: p.LockID,
		Size: p.Size, MimeType: p.MimeType, VersionName: p.VersionName,
	}, p.HexHashes)
	if err != nil {
		return nil, err
	}
	return &fsops.FileVersion{
		ID: res.VersionID, FileID: res.FileID, Name: p.VersionName,
		Size: p.Size, MimeType: p.MimeType, IsCurrent: true,
	}, nil
}

func planAndCommit(ctx context.Context, f *fstransfer.Transfers, actor authz.Principal, e fstransfer.PlanEntry, hashes []string) (*fstransfer.CommitResult, error) {
	planned, err := f.PlanUploads(ctx, fstransfer.PlanParams{Actor: actor, Entries: []fstransfer.PlanEntry{e}})
	if err != nil {
		return nil, err
	}
	if planned[0].Err != nil {
		return nil, planned[0].Err
	}
	res, err := f.CommitUploads(ctx, actor, []fstransfer.UploadCommit{{Claims: *planned[0].Claims, HexHashes: hashes}})
	if err != nil {
		return nil, err
	}
	return res[0], res[0].Err
}
