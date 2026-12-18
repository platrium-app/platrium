// Package fstransfer moves file content in and out of drives, in bulk.
//
// Uploads are planned, then committed: PlanUploads decides everything about a set
// of files and folders in a handful of queries, and CommitUploads makes the files
// real once their bytes are up. Downloads start from ListForDownload, which expands
// a selection of files and folders a page at a time. Both are built from the
// primitives of package fsops, which owns the drive tree, versions and manifests.
package fstransfer

import (
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
)

// Transfers plans and commits uploads and lists downloads.
type Transfers struct {
	db        *db.DB
	manifests *fsops.ManifestStore
	authz     authz.Checker
	files     *fsops.FSOps
}

// New returns the transfer service. files is used for what is not bulk: reading
// one file for an anonymous download.
func New(d *db.DB, m *fsops.ManifestStore, az authz.Checker, files *fsops.FSOps) *Transfers {
	return &Transfers{db: d, manifests: m, authz: az, files: files}
}
