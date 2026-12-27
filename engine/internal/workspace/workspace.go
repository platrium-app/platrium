// Package workspace lets people open files in WorkSpace apps, which their organization's
// administrators add. An app gets a link and a token for one file, and reads and saves the
// file through Conduit.
package workspace

import (
	"net/http"
	"net/url"
	"time"

	"platrium/internal/auth/token"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/safehttp"
)

// Config is where the apps find the files.
type Config struct {
	ConduitURL string `env:"PLATRIUM_CONDUIT_URL" help:"Where WOPI servers reach Conduit, such as http://conduit:3100. Without it, files can't be opened in Platrium WorkSpace."`
}

func (c Config) Check() []string {
	if c.ConduitURL == "" {
		return nil
	}
	if _, err := parseAddress(c.ConduitURL); err != nil {
		return []string{"PLATRIUM_CONDUIT_URL is not an address such as http://conduit:3100."}
	}
	return nil
}

// Workspace keeps the apps and opens files in them.
type Workspace struct {
	conduit *url.URL // nil if there is none
	db      *db.DB
	files   *fsops.FSOps
	tokens  *token.FileStore
	http    *http.Client
	now     func() time.Time
}

// New expects a config that passed its Check.
func New(cfg Config, outbound safehttp.Config, d *db.DB, files *fsops.FSOps, tokens *token.FileStore) *Workspace {
	w := &Workspace{
		db: d, files: files, tokens: tokens, http: outbound.Client(discoveryTimeout),
		now: func() time.Time { return time.Now().UTC() },
	}
	if cfg.ConduitURL != "" {
		w.conduit, _ = parseAddress(cfg.ConduitURL)
	}
	return w
}

// Ready says whether files can be opened in apps at all.
func (w *Workspace) Ready() bool { return w.conduit != nil }
