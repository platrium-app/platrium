package fsops

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/internal/infra/kvstore"
)

// A manifest is the ordered list of chunk hashes that rebuilds a file. This
// file is the only code that knows how one is laid out: callers hold a
// ManifestRef, hand it to a ManifestStore, and ask for chunks by index.
//
// Small manifests (up to inlineMaxChunks) travel inside the ref itself, so a
// file of a few chunks needs no KV access at all. Larger ones are written to
// the KV store in fixed-size pages under an ID that belongs to one upload. Two
// uploads never share pages, even of the same file, so pages can be deleted once
// no version refers to them, without racing an upload that is about to.
//
// The KV store is pluggable (Badger, TiKV, DynamoDB), so this file asks little
// of it: point reads, multi-reads and multi-writes of small values, with no
// scans, TTLs or atomicity across requests. It does need a read to see a
// completed write, because a commit reads back what Put wrote. Eventually
// consistent reads, the DynamoDB default, must be turned off in that adapter.
const (
	// ChunkSize is the size of every chunk but the last. Fixed-size chunks
	// turn a byte offset into a chunk index with plain arithmetic.
	ChunkSize int64 = 4 * 1024 * 1024

	hashLen        = sha256.Size
	inlineMaxChunk = 4
	pageChunks     = 256 // 8 KiB per page, 1 GiB of file

	// pagesPerTx bounds every KV round trip, reads and writes. The KV store may
	// be Badger, TiKV or DynamoDB, so it is sized for the strictest: Dynamo
	// caps a transaction or batch get at 100 items and 4 MB. A 2 TiB file has
	// 2048 pages, far more than one request can carry.
	pagesPerTx = 64
)

// Ref encoding: one format byte, the length of the owner in one byte, the owner, then a
// format-specific body.
const (
	refInline byte = 1 // body: chunk hashes, 32 bytes each
	refPaged  byte = 2 // body: uvarint chunk count, 32-byte manifest ID
)

// ManifestRef identifies a manifest, and says who owns its chunks. It is a small
// immutable value that is stored in one column and carried in download passports.
// Its contents are private to this file.
type ManifestRef struct {
	raw []byte
}

// Chunks reports how many chunks the manifest lists.
func (r ManifestRef) Chunks() int {
	n, _, _ := r.parse()
	return n
}

// Owner is whose chunks these are, see ChunkID.
func (r ManifestRef) Owner() string {
	if len(r.raw) < 2 || len(r.raw) < 2+int(r.raw[1]) {
		return ""
	}
	return string(r.raw[2 : 2+int(r.raw[1])])
}

// OwnedBy returns a ref to the same chunks of another owner. Pages have only hashes, so both
// share them.
func (r ManifestRef) OwnedBy(owner string) (ManifestRef, error) {
	_, body, err := r.parse()
	if err != nil {
		return ManifestRef{}, err
	}
	raw, err := newRef(r.raw[0], owner)
	if err != nil {
		return ManifestRef{}, err
	}
	if r.raw[0] == refPaged {
		body = r.raw[2+len(r.Owner()):] // with the count
	}
	return ManifestRef{raw: append(raw, body...)}, nil
}

// SharedManifests selects the versions whose chunks belong to SharedChunks.
func SharedManifests() predicate.FileVersion {
	starts := func(format byte) predicate.FileVersion {
		first, _ := newRef(format, SharedChunks)
		after := slices.Clone(first)
		after[len(after)-1]++
		return fileversion.And(fileversion.ManifestGTE(first), fileversion.ManifestLT(after))
	}
	return fileversion.Or(starts(refInline), starts(refPaged))
}

// newRef starts a ref. The body follows.
func newRef(format byte, owner string) ([]byte, error) {
	if owner == "" || len(owner) > math.MaxUint8 || strings.Contains(owner, ":") {
		return nil, fmt.Errorf("%q can't own chunks", owner)
	}
	return append([]byte{format, byte(len(owner))}, owner...), nil
}

// Bytes returns the serialized ref for storage or transport.
func (r ManifestRef) Bytes() []byte { return append([]byte(nil), r.raw...) }

// StoreID is the key of the KV pages backing a paged manifest, and empty for
// an inline one. Copies and restored versions share the StoreID of the version
// they came from.
func (r ManifestRef) StoreID() string {
	if len(r.raw) > 0 && r.raw[0] == refPaged {
		_, id, _ := r.parse()
		return hex.EncodeToString(id)
	}
	return ""
}

// ParseManifestRef validates and wraps serialized ref bytes.
func ParseManifestRef(b []byte) (ManifestRef, error) {
	r := ManifestRef{raw: append([]byte(nil), b...)}
	if _, _, err := r.parse(); err != nil {
		return ManifestRef{}, err
	}
	return r, nil
}

var errBadRef = errors.New("malformed manifest ref")

// parse returns the chunk count and, for a paged ref, the manifest ID. For an
// inline ref it returns the packed hashes in place of the ID.
func (r ManifestRef) parse() (chunks int, body []byte, err error) {
	owner := r.Owner()
	if owner == "" {
		return 0, nil, errBadRef
	}
	body = r.raw[2+len(owner):]
	switch r.raw[0] {
	case refInline:
		if len(body)%hashLen != 0 || len(body)/hashLen > inlineMaxChunk {
			return 0, nil, errBadRef
		}
		return len(body) / hashLen, body, nil
	case refPaged:
		n, w := binary.Uvarint(body)
		if w <= 0 || n <= inlineMaxChunk || len(body[w:]) != hashLen {
			return 0, nil, errBadRef
		}
		return int(n), body[w:], nil
	}
	return 0, nil, errBadRef
}

// ManifestStore writes and reads manifests.
type ManifestStore struct {
	store kvstore.KVStore
}

// NewManifestStore returns a store backed by the KV store.
func NewManifestStore(store kvstore.KVStore) *ManifestStore {
	return &ManifestStore{store: store}
}

func decodeHashes(hexHashes []string) ([][]byte, error) {
	out := make([][]byte, len(hexHashes))
	for i, h := range hexHashes {
		b, err := hex.DecodeString(h)
		if err != nil || len(b) != hashLen {
			return nil, fmt.Errorf("%w: chunk %d is not a SHA-256 hash", ErrInvalid, i)
		}
		out[i] = b
	}
	return out, nil
}

// Put records the ordered chunk hashes (lowercase hex SHA-256) of the version
// being committed, which are chunks of owner, and returns the ref that reads them back. It is idempotent: the
// same version and list always yield the same ref and rewrite the same bytes, so a
// retried commit is harmless.
func (m *ManifestStore) Put(ctx context.Context, versionID, owner string, hexHashes []string) (ManifestRef, error) {
	hashes, err := decodeHashes(hexHashes)
	if err != nil {
		return ManifestRef{}, err
	}

	if len(hashes) <= inlineMaxChunk {
		raw, err := newRef(refInline, owner)
		if err != nil {
			return ManifestRef{}, err
		}
		for _, h := range hashes {
			raw = append(raw, h...)
		}
		return ManifestRef{raw: raw}, nil
	}

	raw, err := newRef(refPaged, owner)
	if err != nil {
		return ManifestRef{}, err
	}
	sum := sha256.New()
	sum.Write([]byte(versionID))
	sum.Write([]byte{0}) // ends the ID, which has no fixed length
	for _, h := range hashes {
		sum.Write(h)
	}
	id := sum.Sum(nil)
	idHex := hex.EncodeToString(id)

	npages := (len(hashes) + pageChunks - 1) / pageChunks
	pages := make([][]byte, npages)
	for p := range pages {
		end := min((p+1)*pageChunks, len(hashes))
		payload := make([]byte, 0, (end-p*pageChunks)*hashLen)
		for _, h := range hashes[p*pageChunks : end] {
			payload = append(payload, h...)
		}
		pages[p] = payload
	}
	// Pages are written in several transactions. That is safe: nothing refers
	// to the manifest until the ref below is returned, and a retry rewrites
	// the same bytes.
	for p := 0; p < npages; p += pagesPerTx {
		batch := make(map[kvstore.Key][]byte, pagesPerTx)
		for q := p; q < min(p+pagesPerTx, npages); q++ {
			batch[pageKey(idHex, q)] = pages[q]
		}
		if err := m.store.WriteTx(ctx, func(tx kvstore.Tx) error { return tx.MultiSet(batch) }); err != nil {
			return ManifestRef{}, fmt.Errorf("failed to write manifest: %w", err)
		}
	}

	raw = binary.AppendUvarint(raw, uint64(len(hashes)))
	return ManifestRef{raw: append(raw, id...)}, nil
}

func pageKey(id string, page int) kvstore.Key {
	return kvstore.Key{Namespace: kvstore.NSManifest, ID: fmt.Sprintf("%s:%d", id, page)}
}

// Chunks returns up to count chunks starting at chunk index
// first. The result is shorter than count when the manifest ends first.
func (m *ManifestStore) Chunks(ctx context.Context, ref ManifestRef, first, count int) ([]ChunkID, error) {
	total, body, err := ref.parse()
	if err != nil {
		return nil, err
	}
	if first < 0 || count < 0 || first > total {
		return nil, fmt.Errorf("%w: chunk range out of bounds", ErrInvalid)
	}
	end := min(first+count, total)
	if first == end {
		return []ChunkID{}, nil
	}

	owner := ref.Owner()
	out := make([]ChunkID, 0, end-first)
	if ref.raw[0] == refInline {
		for i := first; i < end; i++ {
			out = append(out, ChunkID{hex.EncodeToString(body[i*hashLen : (i+1)*hashLen]), owner})
		}
		return out, nil
	}

	id := hex.EncodeToString(body)
	loaded, err := m.loadPages(ctx, id, first/pageChunks, (end-1)/pageChunks)
	if err != nil {
		return nil, err
	}
	for i := first; i < end; i++ {
		page := loaded[i/pageChunks]
		off := (i % pageChunks) * hashLen
		if off+hashLen > len(page) {
			return nil, fmt.Errorf("manifest %s page %d is truncated", id, i/pageChunks)
		}
		out = append(out, ChunkID{hex.EncodeToString(page[off : off+hashLen]), owner})
	}
	return out, nil
}

// loadPages reads pages [from, to].
func (m *ManifestStore) loadPages(ctx context.Context, id string, from, to int) (map[int][]byte, error) {
	fetched := make(map[string][]byte, to-from+1)
	for p := from; p <= to; p += pagesPerTx {
		keys := make([]kvstore.Key, 0, pagesPerTx)
		for q := p; q <= min(p+pagesPerTx-1, to); q++ {
			keys = append(keys, pageKey(id, q))
		}
		err := m.store.ReadTx(ctx, func(tx kvstore.Tx) error {
			res, err := tx.MultiGet(keys)
			for k, v := range res {
				fetched[k] = v
			}
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("failed to read manifest: %w", err)
		}
	}
	got := make(map[int][]byte, to-from+1)
	for p := from; p <= to; p++ {
		b, ok := fetched[pageKey(id, p).ID]
		if !ok {
			return nil, fmt.Errorf("manifest %s page %d is missing", id, p)
		}
		got[p] = b
	}
	return got, nil
}
