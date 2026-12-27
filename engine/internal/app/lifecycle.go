package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"

	"platrium/internal/audit"
	"platrium/internal/build"
	"platrium/internal/config"
	"platrium/internal/infra/kvstore"
)

func (a *App) lifecycle(action audit.Action) audit.Event {
	host, _ := os.Hostname()
	return audit.Event{
		Action: action, Item: audit.Party{Type: "server", ID: a.service, Name: a.service},
		Details: audit.Details{"version": build.Version, "edition": build.Edition, "host": host},
	}
}

// recordStart tells the audit log that this process started, and which settings aren't what
// they were for the last one of its kind.
func (a *App) recordStart(ctx context.Context) {
	if a.Audit == nil {
		return
	}
	e := a.lifecycle(audit.ServerStarted)
	changed, err := a.changedSettings(ctx)
	if err != nil {
		log.Printf("audit: could not find out which settings changed: %v", err)
	}
	if len(changed) > 0 {
		e.Details["settings.changed"] = strings.Join(changed, ", ")
	}
	audit.Note(ctx, e)
}

// changedSettings returns the names of the settings that differ from the last start. What
// is saved for that can't be turned back into the values, since some are secret.
func (a *App) changedSettings(ctx context.Context) ([]string, error) {
	now := map[string]string{}
	for _, f := range config.Fields() {
		if value, ok := os.LookupEnv(f.Env); ok {
			now[f.Env] = a.Keys.Digest(f.Env + "=" + value)
		}
	}
	raw, err := json.Marshal(now)
	if err != nil {
		return nil, err
	}
	key := kvstore.Key{Namespace: kvstore.NSInstanceConfig, ID: "settings:" + a.service}
	var before map[string]string
	err = a.KV.WriteTx(ctx, func(tx kvstore.Tx) error {
		before = nil
		saved, err := tx.Get(key)
		if err == nil {
			err = json.Unmarshal(saved, &before)
		}
		if err != nil && !errors.Is(err, kvstore.ErrNotFound) {
			return err
		}
		return tx.Set(key, raw)
	})
	if err != nil || before == nil {
		return nil, err
	}
	var changed []string
	for name := range now {
		if now[name] != before[name] {
			changed = append(changed, name)
		}
	}
	for name := range before {
		if _, still := now[name]; !still {
			changed = append(changed, name)
		}
	}
	slices.Sort(changed)
	return changed, nil
}
