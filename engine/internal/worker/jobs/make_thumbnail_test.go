package jobs

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
)

// photo is a PNG that no other test has, so its chunk is one of its own.
func photo(t *testing.T, seed uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 640, 480))
	for i := range img.Pix {
		img.Pix[i] = seed + uint8(i/640/8)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// picturing is a server with a disk and a bucket, and says which thumbnails were asked for.
type picturing struct {
	*pooled
	asked []string
}

func newPicturing(t *testing.T) *picturing {
	t.Helper()
	p := &picturing{pooled: newPooled(t, 0)}
	p.FSOps.ThumbnailsWanted = func(_ context.Context, ids []string) { p.asked = append(p.asked, ids...) }
	return p
}

func (p *picturing) upload(t *testing.T, owner string, data []byte, mimeType string) (fileID string) {
	t.Helper()
	putChunkOf(t, owner, p.look(t, "default"), "default", data)
	id, err := transfertest.CreateFile(t.Context(), p.tr, transfertest.FileParams{
		Actor: p.user, ParentID: p.drive, Name: "photo", Size: int64(len(data)), MimeType: mimeType, HexHashes: []string{hashOf(data)},
	})
	p.do(t, err)
	for deadline := time.Now().Add(10 * time.Second); p.processing(t, id); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the chunk never arrived")
		}
	}
	return id
}

func (p *picturing) version(t *testing.T, fileID string) *ent.FileVersion {
	t.Helper()
	return p.DB.FileVersion.GetX(t.Context(), *p.DB.DriveItem.GetX(t.Context(), fileID).CurrentVersionID)
}

func (p *picturing) make(t *testing.T, versionID string) (string, error) {
	t.Helper()
	return (&MakeThumbnail{FSOps: p.FSOps, Storage: p.Storage}).Run(t.Context(), MakeThumbnailArgs{VersionID: versionID})
}

// thumbnail reads it like the API does.
func (p *picturing) thumbnail(t *testing.T, as authz.Principal, fileID, versionID string) ([]byte, error) {
	t.Helper()
	id, err := p.FSOps.GetThumbnail(t.Context(), as, fileID, versionID)
	if err != nil {
		return nil, err
	}
	return p.Storage.ReadChunk(t.Context(), id)
}

func TestAFileGetsAThumbnail(t *testing.T) {
	p, ctx := newPicturing(t), t.Context()
	id := p.upload(t, "org", photo(t, 1), "image/png")
	v := p.version(t, id)
	if !slices.Contains(p.asked, v.ID) || v.Thumbnail != nil {
		t.Fatalf("asked for %v, and it has %v", p.asked, v.Thumbnail)
	}
	item, err := p.FSOps.GetItem(ctx, p.user, id)
	p.do(t, err)
	if item.HasThumbnail {
		t.Error("there is none yet")
	}
	was := p.DB.Drive.GetX(ctx, p.drive).Generation
	for range 2 { // a request may come twice
		if said, err := p.make(t, v.ID); err != nil || said != "" {
			t.Fatal(said, err)
		}
	}
	if now := p.DB.Drive.GetX(ctx, p.drive).Generation; now != was+1 {
		t.Errorf("clients were told %d times", now-was)
	}
	after, err := p.FSOps.GetItem(ctx, p.user, id)
	if p.do(t, err); !after.HasThumbnail || !after.UpdatedAt.Equal(item.UpdatedAt) {
		t.Errorf("before %+v, after %+v", item, after)
	}
	got, err := p.thumbnail(t, p.user, id, v.ID)
	p.do(t, err)
	if c, format, err := image.DecodeConfig(bytes.NewReader(got)); err != nil || format != "jpeg" || c.Width != 512 || c.Height != 384 {
		t.Errorf("%s %+v %v", format, c, err)
	}

	// A copy has it too, without anybody making it again.
	p.asked = nil
	copied, err := p.FSOps.CopyFile(ctx, p.user, id, "", p.drive, "copy")
	p.do(t, err)
	if same, err := p.thumbnail(t, p.user, copied.ID, ""); err != nil || !bytes.Equal(same, got) || len(p.asked) != 0 {
		t.Errorf("the copy has another: %v, asked for %v", err, p.asked)
	}

	// A new version without one takes it away, and the old one gives it back.
	text := []byte("text")
	putChunk(t, p.look(t, "default"), "default", text)
	res, err := p.tr.CommitUploads(ctx, p.user, []fstransfer.UploadCommit{{HexHashes: []string{hashOf(text)}, Claims: fstransfer.UploadClaims{
		TenantID: "org", UserID: p.user.UserID, Action: fstransfer.ActionNewVersion, FileID: id, VersionID: "v2", Size: 4, MimeType: "text/plain", Force: true, ChunkOwner: "org",
	}}})
	if err != nil || res[0].Err != nil {
		t.Fatal(err, res[0].Err)
	}
	if item, err = p.FSOps.GetItem(ctx, p.user, id); err != nil || item.HasThumbnail || len(p.asked) != 0 {
		t.Errorf("a text has a thumbnail: %+v, %v", item, err)
	}
	if _, err := p.thumbnail(t, p.user, id, ""); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a text: %v", err)
	}
	if old, err := p.thumbnail(t, p.user, id, v.ID); err != nil || !bytes.Equal(old, got) {
		t.Errorf("the older version: %v", err)
	}
	_, err = p.FSOps.RestoreFileVersion(ctx, p.user, id, v.ID, "")
	p.do(t, err)
	if back, err := p.thumbnail(t, p.user, id, ""); err != nil || !bytes.Equal(back, got) {
		t.Errorf("restored: %v", err)
	}

	stranger := p.user
	stranger.UserID = "nobody"
	for who, as := range map[string]authz.Principal{"a stranger": stranger, "nobody": {}} {
		if _, err := p.thumbnail(t, as, id, ""); !errors.Is(err, apperr.ErrNotFound) && !errors.Is(err, apperr.ErrForbidden) {
			t.Errorf("%s: %v", who, err)
		}
	}
}

func TestFilesThatGetNoThumbnail(t *testing.T) {
	p := newPicturing(t)
	if v := p.version(t, p.upload(t, "org", []byte("hello"), "text/plain")); v.Thumbnail == nil || *v.Thumbnail != "" {
		t.Errorf("a text has %v", v.Thumbnail)
	}
	if len(p.asked) != 0 {
		t.Errorf("asked for %v", p.asked)
	}

	broken := p.version(t, p.upload(t, "org", []byte("not a picture"), "image/png"))
	if said, err := p.make(t, broken.ID); err != nil || said == "" {
		t.Errorf("%q, %v", said, err)
	}
	if v := p.DB.FileVersion.GetX(t.Context(), broken.ID); v.Thumbnail == nil || *v.Thumbnail != "" {
		t.Errorf("it is tried again: %v", v.Thumbnail)
	}
	if said, err := p.make(t, "deleted"); err != nil || said != "" {
		t.Errorf("%q, %v", said, err)
	}
}

// What fails because of the storage is tried again.
func TestAThumbnailWaitsForStorage(t *testing.T) {
	p := newPicturing(t)
	id := p.upload(t, "org", photo(t, 1), "image/png")
	v := p.version(t, id)
	p.unmounted.Store(true)
	if _, err := p.make(t, v.ID); err == nil {
		t.Error("it was read from a disk that isn't there")
	}
	p.unmounted.Store(false)
	p.look(t, "default")
	if v = p.version(t, id); v.Thumbnail != nil {
		t.Fatalf("nobody tries again: %v", *v.Thumbnail)
	}
	p.full.Store(true)
	if _, err := p.make(t, v.ID); err == nil {
		t.Error("it was stored on a full disk")
	}
	p.full.Store(false)
	p.do(t, p.b.SetEnabled(t.Context(), "default", true))
	p.until(t, "default", "connected", in(storage.StateConnected))
	p.look(t, "default")
	if _, err := p.make(t, v.ID); err != nil {
		t.Error(err)
	}
	if _, err := p.thumbnail(t, p.user, id, v.ID); err != nil {
		t.Error(err)
	}
}

func TestMissingThumbnails(t *testing.T) {
	p, ctx := newPicturing(t), t.Context()
	var want []string
	for i := range 5 {
		want = append(want, p.version(t, p.upload(t, "org", photo(t, uint8(i)), "image/png")).ID)
	}
	text := p.version(t, p.upload(t, "org", []byte("hello"), "text/plain")).ID
	// As if it was from before there were thumbnails.
	p.do(t, p.DB.FileVersion.Update().Where(fileversion.ID(text)).ClearThumbnail().Exec(ctx))
	slices.Sort(want)

	for limit, n := range map[int]int{2: 2, 100: 5} {
		if got, err := p.FSOps.MissingThumbnails(ctx, time.Now().UTC().Add(time.Minute), limit); err != nil || !slices.Equal(got, want[:n]) {
			t.Errorf("%d at once: %v, want %v, %v", limit, got, want[:n], err)
		}
	}
	if v := p.DB.FileVersion.GetX(ctx, text); v.Thumbnail == nil {
		t.Error("the text is looked at every time")
	}

	p.asked = nil
	job := &FindMissingThumbnails{FSOps: p.FSOps}
	if said, err := job.Run(ctx, FindMissingThumbnailsArgs{}); err != nil || said != "Thumbnails asked for: 0." || len(p.asked) != 0 {
		t.Errorf("%q, %v: new files have their own request", said, err)
	}
}

func TestChunkGCKnowsThumbnails(t *testing.T) {
	p, ctx := newPicturing(t), t.Context()
	id := p.upload(t, "org", photo(t, 1), "image/png")
	v := p.version(t, id)
	_, err := p.make(t, v.ID)
	p.do(t, err)
	hash := *p.version(t, id).Thumbnail
	there := func() bool { _, ok := p.records(t)[hash]; return ok }
	run := func(inDays int) {
		t.Helper()
		_, err := p.gc().collect(ctx, time.Now().AddDate(0, 0, inDays), false)
		p.do(t, err)
	}
	meta := p.records(t)[hash] // as if it was made a month ago
	meta.LastReferencedDay -= 30 * 24 * 60 * 60
	raw, err := meta.Marshal()
	p.do(t, err)
	p.do(t, p.kv.WriteTx(ctx, func(tx kvstore.Tx) error {
		return tx.Set(kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: chunkOf(hash).String()}, raw)
	}))
	if run(0); !there() {
		t.Fatal("the thumbnail of a file was deleted")
	}
	p.trash(t, id, time.Hour)
	_, err = (&PurgeExpiredTrash{FSOps: p.FSOps}).Run(ctx, PurgeExpiredTrashArgs{})
	p.do(t, err)
	if purged := p.DB.PurgedVersion.Query().OnlyX(ctx); purged.Thumbnail == nil || *purged.Thumbnail != hash {
		t.Errorf("the purged version has %v", purged.Thumbnail)
	}
	if run(0); !there() {
		t.Error("it is not kept like the other chunks of the file")
	}
	if run(30); there() {
		t.Error("nothing uses it any more")
	}
}

// Files that move to a pool of their tenant take their thumbnails along.
func TestThumbnailsMoveWithTheirFiles(t *testing.T) {
	p, ctx := newPicturing(t), t.Context()
	p.do(t, p.DB.Cluster.Update().SetSharesChunks(true).Exec(ctx))
	id := p.upload(t, fsops.SharedChunks, photo(t, 1), "image/png")
	v := p.version(t, id)
	_, err := p.make(t, v.ID)
	p.do(t, err)
	before, err := p.thumbnail(t, p.user, id, v.ID)
	p.do(t, err)
	p.do(t, p.DB.Cluster.Update().SetSharesChunks(false).Exec(ctx))
	p.do(t, p.assign(ctx, p.pool))
	p.untilDone(t)

	chunk, err := p.FSOps.GetThumbnail(ctx, p.user, id, v.ID)
	if p.do(t, err); chunk.Owner != "org" {
		t.Errorf("it belongs to %s", chunk.Owner)
	}
	if n := p.in(t, p.to, "org"); n != 2 {
		t.Errorf("%d chunks are in the pool", n)
	}
	if after, err := p.thumbnail(t, p.user, id, v.ID); err != nil || !bytes.Equal(before, after) {
		t.Errorf("it is another one: %v", err)
	}

	// New ones go there as well.
	next := p.upload(t, "org", photo(t, 9), "image/png")
	_, err = p.make(t, p.version(t, next).ID)
	p.do(t, err)
	if m := p.records(t)[*p.version(t, next).Thumbnail]; m.StorageBackend != p.to {
		t.Errorf("it is in %s", m.StorageBackend)
	}
}

// The owner of the chunks changes while the thumbnail is made.
func TestAThumbnailOfAnotherOwnerIsRefused(t *testing.T) {
	p := newPicturing(t)
	v := p.version(t, p.upload(t, "org", photo(t, 1), "image/png"))
	was := *v
	ref, err := fsops.ParseManifestRef(v.Manifest)
	p.do(t, err)
	other, err := ref.OwnedBy(fsops.SharedChunks)
	p.do(t, err)
	was.Manifest = other.Bytes()
	if err := p.FSOps.SetThumbnail(t.Context(), &was, hashN(1)); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("%v", err)
	}
}

func TestReadChunk(t *testing.T) {
	p := newPicturing(t)
	disk := p.look(t, "default")
	data := []byte("some bytes")
	c := putChunk(t, disk, "default", data)
	p.waitRecorded(t, c)
	if got, err := p.Storage.ReadChunk(t.Context(), c.ChunkID); err != nil || !bytes.Equal(got, data) {
		t.Errorf("%q, %v", got, err)
	}
	file := filepath.Join(p.disk, storage.ChunkPath(c))
	p.do(t, os.WriteFile(file, []byte("others"), 0o644))
	if _, err := p.Storage.ReadChunk(t.Context(), c.ChunkID); !errors.Is(err, storage.ErrUnreadable) {
		t.Errorf("damaged: %v", err)
	}
	p.do(t, os.Remove(file))
	if _, err := p.Storage.ReadChunk(t.Context(), c.ChunkID); !errors.Is(err, storage.ErrUnreadable) {
		t.Errorf("missing: %v", err)
	}
	if _, err := p.Storage.StoreChunk(t.Context(), "org", nil); err == nil {
		t.Error("an empty chunk was stored")
	}
}
