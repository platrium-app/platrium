package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/schema"
	"platrium/internal/secrets"
)

const (
	// WebhookPath is where storage reports what arrived. The ID of the backend follows.
	WebhookPath = "/api/storage-events/"
	// webhookPrefix marks the tokens for that. Nothing else takes them.
	webhookPrefix = "plw_"
)

// ErrWrongToken is returned for a report that isn't from the storage.
var ErrWrongToken = errors.New("storage: the token is wrong")

// WebhookStatus is what administrators see of a webhook.
type WebhookStatus struct {
	URL string
	// TokenCreatedAt is when the newest token was made, or nil if there is none.
	TokenCreatedAt *time.Time
	// Replacing says that the storage still uses the token from before that one.
	Replacing bool
}

func webhookURL(appURL, backendID string) string {
	return strings.TrimRight(appURL, "/") + WebhookPath + backendID
}

func (b *Backends) webhook(r *ent.StorageBackend) *WebhookStatus {
	s := &WebhookStatus{URL: webhookURL(b.AppURL, r.ID), Replacing: len(r.WebhookTokens) > 1}
	if n := len(r.WebhookTokens); n > 0 {
		s.TokenCreatedAt = &r.WebhookTokens[n-1].CreatedAt
	}
	return s
}

// NewWebhookToken makes a token for the storage, and is the only one who ever returns it.
// The token that the storage uses goes on working until the new one is used.
func (b *Backends) NewWebhookToken(ctx context.Context, id string) (string, error) {
	token := secrets.NewToken(webhookPrefix)
	var e audit.Event
	err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		t, _ := b.typeOf(r.Type)
		switch {
		case t.reported == nil:
			return fmt.Errorf("%w: storage of this type needs no token", apperr.ErrConflict)
		case State(r.State) == StateDeprovisioning || State(r.State) == StateDeprovisioningFailed:
			return fmt.Errorf("%w: it is being removed", apperr.ErrConflict)
		}
		tokens := slices.DeleteFunc(slices.Clone(r.WebhookTokens), func(t schema.WebhookToken) bool { return !t.Used })
		u.SetWebhookTokens(append(tokens, schema.WebhookToken{Hash: secrets.HashToken(token), CreatedAt: b.now().UTC()}))
		e = event(audit.StorageTokenCreated, r)
		return nil
	}, &e)
	if err != nil {
		return "", err
	}
	return token, nil
}

// Report takes what a storage reports, and returns once a crash can't lose it any more.
// The storage has to send it again after an error, unless that is ErrWrongToken or
// apperr.ErrInvalid.
func (b *Backends) Report(ctx context.Context, id, token string, body []byte) error {
	if !strings.HasPrefix(token, webhookPrefix) {
		return ErrWrongToken
	}
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return ErrWrongToken
	}
	if err != nil {
		return err
	}
	hash := secrets.HashToken(token)
	with := func(r *ent.StorageBackend) int {
		return slices.IndexFunc(r.WebhookTokens, func(t schema.WebhookToken) bool { return t.Hash == hash })
	}
	i := with(r)
	if i < 0 {
		return ErrWrongToken
	}
	if !r.WebhookTokens[i].Used {
		if err := b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
			i := with(r)
			if i < 0 {
				return ErrWrongToken
			}
			// Those before it have been replaced now.
			tokens := slices.Clone(r.WebhookTokens[i:])
			tokens[0].Used = true
			u.SetWebhookTokens(tokens)
			return nil
		}); err != nil {
			return err
		}
	}

	t, _ := b.typeOf(r.Type)
	if t.reported == nil || !ready(r) && State(r.State) != StateProvisioning {
		return nil // nothing in it is ours
	}
	paths, err := t.reported(On[map[string]string]{ID: r.ID, Settings: r.Settings}, body)
	if err != nil {
		return fmt.Errorf("%w: this is no event of a storage", apperr.ErrInvalid)
	}
	paths = slices.DeleteFunc(paths, func(p string) bool {
		_, chunk := ParseChunkPath(r.ID, p)
		return !chunk && !isTestPath(p)
	})
	if len(paths) == 0 {
		return nil
	}
	message, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, recordTimeout)
	defer stop()
	return b.manager.queues.PublishAndWait(ctx, EventQueue(r.Type, r.ID), message)
}

// ReadReported reads the messages that Report writes.
func ReadReported(message []byte) (paths []string, err error) {
	err = json.Unmarshal(message, &paths)
	return paths, err
}
