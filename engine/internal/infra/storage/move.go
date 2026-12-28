package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"
	"golang.org/x/sync/errgroup"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
	"platrium/internal/infra/telemetry"
)

// MoveState is how moving the files of a backend is doing.
type MoveState string

const (
	MoveRunning MoveState = "RUNNING"
	MovePaused  MoveState = "PAUSED"
	// MoveStopping is a move that an administrator gave up. What moved stays where it is
	// now, and copies that were on their way are deleted.
	MoveStopping MoveState = "STOPPING"
	MoveDone     MoveState = "DONE"
)

const (
	// moveAtOnce is how many chunks a run copies at the same time, all in memory.
	moveAtOnce = 8
	// moveTries is how often a run tries to read or write a chunk.
	moveTries = 3
	// moveTimeout bounds one of these.
	moveTimeout = 2 * time.Minute
	// lookForUploads is how often a move that waits for the last uploads looks for them.
	lookForUploads = 15 * time.Minute
	// A run that failed is repeated after a time that doubles, between these two.
	retryMoveAfter, retryMoveAtMost = 10 * time.Second, 30 * time.Minute
	// saveMoveEvery is how often a run saves how far it is.
	saveMoveEvery = time.Second
	// maxBad is how many unreadable chunks are named.
	maxBad = 100
)

// MoveArgs says which backend's files to move. The job is in the jobs package.
type MoveArgs struct {
	Backend string `json:"backend" help:"The ID of the storage backend that is emptied."`
}

func (MoveArgs) JobName() string { return "move_storage" }

// MoveStatus is how far moving the files of a backend is.
type MoveStatus struct {
	To    string
	State MoveState
	// Progress goes from 0 to 1.
	Progress float64
	// WaitsUntil is there once everything moved, but uploads that began before may still end,
	// until then at the latest.
	WaitsUntil *time.Time
	// Moved is how many chunks were copied, and Bytes how much they have.
	Moved int
	Bytes int64
	// Unreadable names chunks that are missing or damaged, up to 100.
	Unreadable []string
	// Problem is why it doesn't go on until RetryAt.
	Problem string
	RetryAt *time.Time

	StartedAt time.Time
	EndedAt   *time.Time
}

func moveStatus(r *ent.StorageBackend) *MoveStatus {
	m := r.Move
	if m == nil {
		return nil
	}
	s := &MoveStatus{
		To: m.To, State: MoveState(m.State), Progress: 1, Moved: m.Moved, Bytes: m.Bytes,
		Unreadable: m.Unreadable, StartedAt: m.StartedAt, EndedAt: m.EndedAt,
	}
	if m.Pass == 1 {
		// Hashes are spread evenly, so the last one says how many there were before it. Within
		// one first digit that is only true for a single owner of chunks.
		s.Progress = 0
		if len(m.At) >= 4 {
			at, _ := strconv.ParseUint(m.At[:4], 16, 16)
			s.Progress = float64(at) / (1 << 16)
		}
		s.Unreadable = m.Bad
	}
	if m.Pass > 1 && !m.Busy && s.State == MoveRunning && r.UploadsUntil != nil && r.UploadsUntil.After(m.Passed) {
		s.WaitsUntil = r.UploadsUntil
	}
	if m.Problem != "" && s.State != MoveDone {
		s.Problem, s.RetryAt = m.Problem, &m.Next
	}
	return s
}

// moving says whether somebody may still want the files of a backend to move.
func moving(r *ent.StorageBackend) bool {
	return r.Move != nil && (MoveState(r.Move.State) == MoveRunning || MoveState(r.Move.State) == MovePaused)
}

// active says whether a move isn't over yet, also if it only has to clean up.
func active(r *ent.StorageBackend) bool {
	return moving(r) || r.Move != nil && MoveState(r.Move.State) == MoveStopping
}

// movesTo says whether the files of any backend are moving to this one.
func movesTo(all []*ent.StorageBackend, id string) bool {
	return slices.ContainsFunc(all, func(r *ent.StorageBackend) bool { return active(r) && r.Move.To == id })
}

// Move starts to move all files of a backend to another one. From then on it gets no new
// ones. Nobody else notices: every chunk can be read at any time, in one place or the other.
func (b *Backends) Move(ctx context.Context, id, to string) error {
	all, err := b.rows(ctx)
	if err != nil {
		return err
	}
	var e audit.Event
	err = b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		i := slices.IndexFunc(all, func(o *ent.StorageBackend) bool { return o.ID == to })
		switch {
		case !ready(r):
			return fmt.Errorf("%w: it isn't set up", apperr.ErrConflict)
		case active(r):
			return fmt.Errorf("%w: its files are being moved already", apperr.ErrConflict)
		case movesTo(all, id):
			return fmt.Errorf("%w: other files are still being moved to it", apperr.ErrConflict)
		case i < 0 || to == id || !b.takesFiles(all[i]):
			return fmt.Errorf("%w: choose other storage that is connected and enabled", apperr.ErrInvalid)
		}
		now := b.now().UTC()
		u.SetEnabled(false).SetMove(&schema.StorageMove{
			To: to, State: string(MoveRunning), Pass: 1, Passed: now, Next: now, StartedAt: now,
		})
		e = event(audit.MoveStarted, r)
		e.Details["to"], e.Details["to_name"] = to, all[i].Name
		return nil
	}, &e)
	if err == nil {
		b.requestMove(ctx, id)
	}
	return err
}

// PauseMove lets a move wait until ResumeMove. A run that is copying finishes its part.
func (b *Backends) PauseMove(ctx context.Context, id string) error {
	return b.changeMove(ctx, id, audit.MovePaused, func(m *schema.StorageMove) bool {
		ok := MoveState(m.State) == MoveRunning
		m.State = string(MovePaused)
		return ok
	})
}

// ResumeMove goes on with a move that is paused, or that waits after a problem.
func (b *Backends) ResumeMove(ctx context.Context, id string) error {
	err := b.changeMove(ctx, id, audit.MoveResumed, func(m *schema.StorageMove) bool {
		ok := MoveState(m.State) == MovePaused || MoveState(m.State) == MoveRunning && m.Problem != ""
		m.State = string(MoveRunning)
		if m.Problem != "" {
			m.Problem, m.Failures, m.Next = "", 0, b.now().UTC()
		}
		return ok
	})
	if err == nil {
		b.requestMove(ctx, id)
	}
	return err
}

// StopMove gives up a move. The files that moved stay in the other storage.
func (b *Backends) StopMove(ctx context.Context, id string) error {
	err := b.changeMove(ctx, id, audit.MoveStopped, func(m *schema.StorageMove) bool {
		ok := MoveState(m.State) == MoveRunning || MoveState(m.State) == MovePaused
		m.State, m.Problem, m.Failures = string(MoveStopping), "", 0
		nextPass(m, b.now().UTC())
		return ok
	})
	if err == nil {
		b.requestMove(ctx, id)
	}
	return err
}

func (b *Backends) changeMove(ctx context.Context, id string, action audit.Action, change func(*schema.StorageMove) bool) error {
	var e audit.Event
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if r.Move == nil || !change(r.Move) {
			return errChanged
		}
		u.SetMove(r.Move)
		e = event(action, r)
		e.Details["to"] = r.Move.To
		return nil
	}, &e)
}

// nextPass goes back to the first chunk, at a time.
func nextPass(m *schema.StorageMove, at time.Time) {
	m.Pass++
	m.Passed, m.Next, m.Cursor, m.At = at, at, "", ""
	m.Busy, m.Bad, m.Unreadable = false, nil, m.Bad
}

// requestMove asks a worker to go on. If that fails, Look asks again.
func (b *Backends) requestMove(ctx context.Context, id string) {
	if err := b.RequestMove(ctx, MoveArgs{Backend: id}); err != nil {
		log.Printf("storage: could not request moving the files of the backend %s, trying again soon: %v", id, err)
	}
}

// runsMove says whether there is something for a worker to do, now or at Move.Next.
func runsMove(r *ent.StorageBackend) bool {
	return ready(r) && active(r) && MoveState(r.Move.State) != MovePaused
}

// unstickMove asks for a run if there should be one and isn't, and returns when to look
// again at the latest.
func (b *Backends) unstickMove(ctx context.Context, r *ent.StorageBackend) time.Duration {
	now := b.now()
	switch {
	case r.Move != nil && MoveState(r.Move.State) == MoveDone:
		if err := b.moveLate(ctx, r); err != nil {
			log.Printf("storage: could not look for late uploads to the backend %s: %v", r.ID, err)
		}
		return lookEvery
	case !runsMove(r) || r.RunningUntil != nil && r.RunningUntil.After(now):
		return lookEvery
	case r.Move.Next.After(now):
		return r.Move.Next.Sub(now) + 10*time.Millisecond
	case !r.Move.Next.After(r.UpdatedAt) && now.Sub(r.UpdatedAt) < stuckAfter:
		return stuckAfter - now.Sub(r.UpdatedAt) // whoever saved this asked for a run
	}
	b.requestMove(ctx, r.ID)
	return lookEvery
}

// moveLate goes on with a move that was done if something arrived since, such as an upload to
// a disk that took long. So nobody has to start it again.
func (b *Backends) moveLate(ctx context.Context, r *ent.StorageBackend) error {
	unreadable := r.Move.Unreadable
	if !ready(r) || r.Enabled || len(unreadable) == maxBad {
		return nil
	}
	left, _, err := b.manager.chunkStore.ListIn(ctx, r.ID, "", len(unreadable)+1)
	if err != nil || !slices.ContainsFunc(left, func(id fsops.ChunkID) bool { return !slices.Contains(unreadable, id.String()) }) {
		return err
	}
	to, err := b.db.StorageBackend.Get(ctx, r.Move.To)
	if ent.IsNotFound(err) || err == nil && !b.takesFiles(to) {
		return nil // an administrator has to choose another one
	}
	if err != nil {
		return err
	}
	err = b.changeMove(ctx, r.ID, audit.MoveResumed, func(m *schema.StorageMove) bool {
		ok := MoveState(m.State) == MoveDone
		m.State, m.EndedAt = string(MoveRunning), nil
		nextPass(m, b.now().UTC())
		return ok
	})
	if errors.Is(err, errChanged) {
		return nil // another process was faster
	}
	if err == nil {
		b.requestMove(ctx, r.ID)
	}
	return err
}

// MoveFiles moves the next chunks of a backend, and then asks for the next run. How far it
// came is saved, also why it failed, so an error only means that it should be called again.
//
// It may be called at any time and any number of times: one run works on a backend at once.
func (b *Backends) MoveFiles(ctx context.Context, id string) error {
	run := nanoid.Must()
	r, err := b.claimMove(ctx, id, run)
	if err != nil || r == nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go b.renew(ctx, cancel, id, run)

	did := moved{saved: time.Now()}
	did.save = func() error {
		return b.mine(ctx, id, run, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) {
			if m := now.Move; m != nil && m.StartedAt.Equal(r.Move.StartedAt) {
				did.count(m, r.Move.Pass)
				u.SetMove(m)
			}
		})
	}
	err = attempt(ctx, func(ctx context.Context) error { return b.moveSome(ctx, id, *r.Move, &did) })
	stopped := ctx.Err() != nil

	problem := ""
	if err != nil && !stopped {
		problem = b.cleanMove(r, err)
		log.Printf("storage: moving the files of the backend %s failed, trying again later: %s", id, problem)
	}
	saving, stopSaving := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer stopSaving()
	again := false
	var e audit.Event
	saved := b.mine(saving, id, run, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) {
		release(u)
		again = false
		m := now.Move
		if m == nil || !m.StartedAt.Equal(r.Move.StartedAt) {
			return
		}
		did.count(m, r.Move.Pass)
		if m.Pass == r.Move.Pass && !stopped {
			worked := m.Problem == ""
			b.advance(now, m, did, problem)
			if m.EndedAt != nil || worked && problem != "" {
				e = event(audit.MoveEnded, now)
				e.Details["to"], e.Details["chunks"], e.Details["bytes"] = m.To, strconv.Itoa(m.Moved), strconv.FormatInt(m.Bytes, 10)
				e.Details["unreadable"] = strconv.Itoa(len(m.Bad))
				if problem != "" {
					e.Outcome, e.Reason = audit.Failed, problem
				}
			}
		}
		if again = runsMove(now) && !m.Next.After(b.now()); stopped {
			again = false // the message comes again
		}
		if MoveState(m.State) == MoveStopping && m.EndedAt != nil {
			u.ClearMove()
			return
		}
		u.SetMove(m)
	}, &e)
	switch {
	case errors.Is(saved, errTakenOver) || errors.Is(saved, apperr.ErrNotFound):
		return nil
	case saved != nil:
		return saved
	case stopped:
		return context.Cause(ctx)
	case again:
		b.requestMove(ctx, id)
	}
	return nil
}

// claimMove puts a run in charge of a move, and returns the backend, or nil if there is
// nothing to do for it right now.
func (b *Backends) claimMove(ctx context.Context, id, run string) (*ent.StorageBackend, error) {
	for range 10 {
		r, err := b.db.StorageBackend.Get(ctx, id)
		if ent.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		now := b.now().UTC()
		if !runsMove(r) || r.Move.Next.After(now) || r.RunningUntil != nil && r.RunningUntil.After(now) {
			return nil, nil
		}
		// If the server stopped halfway, nobody would know whether this run is in charge, and
		// the next one would wait until it isn't any more.
		saving, stop := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
		n, err := b.db.StorageBackend.Update().Where(storagebackend.ID(id), storagebackend.Version(r.Version)).
			SetRunID(run).SetRunningUntil(now.Add(b.lease)).AddVersion(1).Save(saving)
		stop()
		if err != nil {
			return nil, err
		}
		if n > 0 {
			return r, nil
		}
	}
	return nil, errChanged
}

// advance notes what a run did, and when the next one starts.
func (b *Backends) advance(r *ent.StorageBackend, m *schema.StorageMove, did moved, problem string) {
	now := b.now().UTC()
	m.Busy = m.Busy || did.again
	if problem != "" {
		// The same chunks again.
		m.Problem = problem
		m.Next = now.Add(min(retryMoveAfter<<min(m.Failures, 10), retryMoveAtMost))
		m.Failures++
		return
	}
	m.Problem, m.Failures, m.Next = "", 0, now
	m.Bad = append(m.Bad, did.bad...)
	m.Bad = m.Bad[:min(len(m.Bad), maxBad)]
	if m.Cursor = did.next; m.Cursor != "" {
		return
	}

	// The end of the pass.
	next := now
	switch {
	case m.Busy: // look again
	case MoveState(m.State) == MoveStopping:
		m.EndedAt = &now
		return
	case r.UploadsUntil == nil || !m.Passed.Before(*r.UploadsUntil):
		// Nothing was left when it began, and nothing can arrive.
		m.State, m.EndedAt, m.Unreadable = string(MoveDone), &now, m.Bad
		return
	default:
		if next = now.Add(lookForUploads); next.After(*r.UploadsUntil) && r.UploadsUntil.After(now) {
			next = *r.UploadsUntil
		}
	}
	nextPass(m, next)
}

// cleanMove returns why a run failed, without the secrets of both backends.
func (b *Backends) cleanMove(r *ent.StorageBackend, err error) string {
	var secret []string
	for _, id := range []string{r.ID, r.Move.To} {
		row, getErr := b.db.StorageBackend.Get(context.Background(), id)
		if getErr != nil {
			continue // it isn't used then, or the text can't be saved either
		}
		if on, onErr := b.on(row); onErr == nil {
			t, _ := b.typeOf(row.Type)
			secret = append(secret, secretsIn(t.Fields, on.Settings)...)
		}
	}
	return clean(err, secret)
}

// moved is what a run did.
type moved struct {
	// chunks and bytes are what it copied since it last saved that, and at is the highest hash
	// that it got to.
	chunks int
	bytes  int64
	at     string
	saved  time.Time
	save   func() error
	// again says that another pass has to look at a chunk.
	again bool
	bad   []string
	next  string
}

// count adds what the run copied in a pass.
func (d *moved) count(m *schema.StorageMove, pass int) {
	m.Moved += d.chunks
	m.Bytes += d.bytes
	m.Busy = m.Busy || d.chunks > 0
	if m.Pass == pass {
		m.At = max(m.At, d.at)
	}
}

// add notes a chunk that was copied, and saves that from time to time.
func (d *moved) add(hash string, size int) {
	d.chunks++
	d.bytes += int64(size)
	d.at = max(d.at, hash)
	if time.Since(d.saved) < saveMoveEvery {
		return
	}
	d.saved = time.Now()
	if d.save() == nil { // otherwise it counts the next time
		d.chunks, d.bytes = 0, 0
	}
}

// moveSome takes the next chunks of a backend. What it did is in did, also after an error.
//
// It looks at both copies that a chunk may have, wherever they are, so it also cleans up what
// an earlier move left behind.
func (b *Backends) moveSome(ctx context.Context, id string, m schema.StorageMove, did *moved) error {
	chunks := b.manager.chunkStore
	ids, next, err := chunks.ListIn(ctx, id, m.Cursor, fsops.MaxChunksPerCall)
	if err != nil {
		return err
	}
	did.next = next
	known, err := chunks.GetChunks(ctx, ids)
	if err != nil {
		return err
	}
	var from, marked, old, given []fsops.ChunkCopy
	for _, chunk := range ids {
		meta := known[chunk]
		copying := MoveState(m.State) == MoveRunning && meta != nil && meta.StorageBackend == id
		switch {
		case meta == nil:
			// Its record can't be read, or it was deleted since. The next pass knows.
			did.bad = append(did.bad, chunk.String())
		case meta.State != fsops.ChunkStateValidated:
			marked = append(marked, meta.Copies(chunk)...)
		case meta.Second == (fsops.SecondCopy{}):
			if copying {
				from = append(from, meta.Copy(chunk))
			}
		case !meta.Second.Old:
			if copying && meta.Second.StorageBackend == m.To {
				from = append(from, meta.Copy(chunk))
			} else {
				given = append(given, meta.Second.Copy(chunk))
				did.again = true
			}
		default:
			old = append(old, meta.Second.Copy(chunk))
			did.again = did.again || copying
		}
	}

	// What chunkgc began to delete.
	if err := b.manager.DeleteChunks(ctx, marked); err != nil {
		return fmt.Errorf("failed to delete unused files: %w", err)
	}
	if err := chunks.RemoveMarkedChunks(ctx, marked); err != nil {
		return err
	}
	if given, err = chunks.StopCopies(ctx, given); err != nil {
		return err
	}
	if err := b.deleteSecond(ctx, append(old, given...)); err != nil {
		return err
	}
	if len(from) > 0 {
		if err := b.copyChunks(ctx, id, m.To, from, did); err != nil {
			return err
		}
	}
	for _, chunk := range ids {
		did.at = max(did.at, chunk.Hash)
	}
	return nil
}

// deleteSecond deletes second copies that nobody needs. If it stops halfway, the record still
// knows them.
func (b *Backends) deleteSecond(ctx context.Context, copies []fsops.ChunkCopy) error {
	if err := b.manager.DeleteChunks(ctx, copies); err != nil {
		return fmt.Errorf("failed to delete the old copies: %w", err)
	}
	return b.manager.chunkStore.ForgetSecondCopies(ctx, copies)
}

// copyChunks copies chunks to another backend. As soon as one is there, the new copy is the
// one that counts, and the old one is deleted. A client with a link to an old one asks for a
// new link.
func (b *Backends) copyChunks(ctx context.Context, id, to string, from []fsops.ChunkCopy, did *moved) error {
	target, err := b.db.StorageBackend.Get(ctx, to)
	if ent.IsNotFound(err) || err == nil && !b.takesFiles(target) {
		return errors.New("the storage that they go to takes no files right now")
	}
	if err != nil {
		return err
	}
	source, err := b.manager.backend(ctx, id)
	if err != nil {
		return err
	}
	dest, err := b.manager.backend(ctx, to)
	if err != nil {
		return err
	}
	if err := b.uploading(ctx, to); err != nil {
		return err
	}
	started, err := b.manager.chunkStore.StartCopies(ctx, from, to)
	if err != nil {
		return err
	}
	if len(started) < len(from) {
		did.again = true // something changed about the others
	}
	urls, err := source.GenerateChunkDownloadURLs(ctx, from)
	if err != nil {
		return fmt.Errorf("failed to read files: %w", err)
	}
	read := make(map[fsops.ChunkID]fsops.ChunkCopy, len(from))
	for _, c := range from {
		read[c.ChunkID] = c
	}

	var mu sync.Mutex
	group, copying := errgroup.WithContext(ctx)
	group.SetLimit(moveAtOnce)
	for _, c := range started {
		group.Go(func() error {
			data, err := source.fetch(copying, read[c.ChunkID], urls[c.ChunkID].URL)
			if errors.Is(err, errUnreadable) {
				log.Printf("storage: the chunk %s in the backend %s can't be moved: %v", c.ChunkID, id, err)
				mu.Lock()
				defer mu.Unlock()
				did.bad = append(did.bad, c.ChunkID.String())
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to read a file: %w", err)
			}
			if err := dest.store(copying, c, data); err != nil {
				return fmt.Errorf("failed to write a file to the other storage: %w", err)
			}
			// Not with copying: this one counts, also if another one failed.
			switched, err := b.manager.chunkStore.SwitchCopies(ctx, []fsops.ChunkCopy{c})
			if err != nil || len(switched) == 0 {
				return err
			}
			mu.Lock()
			did.add(c.Hash, len(data))
			mu.Unlock()
			return b.deleteSecond(ctx, []fsops.ChunkCopy{read[c.ChunkID]})
		})
	}
	return group.Wait()
}

// errUnreadable says that a chunk is missing or damaged, so trying again doesn't help.
var errUnreadable = errors.New("it can't be read")

var moveClient = &http.Client{Timeout: moveTimeout}

// fetch reads a chunk like any client, and checks it.
func (r running) fetch(ctx context.Context, c fsops.ChunkCopy, from string) (data []byte, err error) {
	err = r.time(ctx, "read", func(ctx context.Context) error {
		return tryHTTP(ctx, func() (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
		}, func(body io.Reader) (err error) {
			data, err = io.ReadAll(io.LimitReader(body, fsops.ChunkSize+1))
			return err
		})
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		// Storage may also say "forbidden" if there is none.
		sizes, lookErr := r.ChunkSizes(ctx, []fsops.ChunkCopy{c})
		if _, there := sizes[c]; lookErr == nil && !there {
			return nil, fmt.Errorf("%w: it is missing", errUnreadable)
		}
		return nil, err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != c.Hash {
		return nil, fmt.Errorf("%w: it is damaged", errUnreadable)
	}
	return data, nil
}

// store writes a chunk like any client, so storage checks its hash and size.
func (r running) store(ctx context.Context, c fsops.ChunkCopy, data []byte) error {
	urls, err := r.GenerateChunkUploadURLs(ctx, map[fsops.ChunkID]ChunkUploadInfo{
		c.ChunkID: {WriteID: c.WriteID, Path: ChunkPath(c), Size: int64(len(data))},
	})
	if err != nil {
		return err
	}
	to := urls[c.ChunkID]
	telemetry.UploadChunks.Add(ctx, 1, r.kind, telemetry.LinkGiven)
	return r.time(ctx, "write", func(ctx context.Context) error {
		return tryHTTP(ctx, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, to.URL, bytes.NewReader(data))
			if err != nil {
				return nil, err
			}
			for name, value := range to.Headers {
				req.Header.Set(name, value)
			}
			return req, nil
		}, func(io.Reader) error { return nil })
	})
}

// tryHTTP sends a request until it works, up to moveTries times.
func tryHTTP(ctx context.Context, request func() (*http.Request, error), use func(io.Reader) error) (err error) {
	for try := range moveTries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * 500 * time.Millisecond):
			}
		}
		req, reqErr := request()
		if reqErr != nil {
			return withoutURL(reqErr)
		}
		res, sendErr := moveClient.Do(req)
		if sendErr != nil {
			err = withoutURL(sendErr)
			continue
		}
		if res.StatusCode/100 == 2 {
			err = use(res.Body)
		} else {
			err = fmt.Errorf("it answered with %s", res.Status)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16)) // so that the connection is used again
		res.Body.Close()
		if err == nil {
			return nil
		}
	}
	return err
}

// withoutURL removes the address from an error of the HTTP client: whoever has it can use
// it.
func withoutURL(err error) error {
	var in *url.Error
	if errors.As(err, &in) {
		return in.Err
	}
	return err
}
