package oidc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/auth/protocol/redirect"
	"platrium/internal/infra/telemetry"
)

// Handler serves the OIDC specific parts of signing in.
type Handler struct {
	idps    *auth.IdpStore
	store   *Store
	client  *Client
	manager auth.AuthManager
}

func NewHandler(idps *auth.IdpStore, store *Store, client *Client, manager auth.AuthManager) *Handler {
	return &Handler{idps: idps, store: store, client: client, manager: manager}
}

// provider loads an OIDC provider and its config. A missing or non-OIDC
// provider is ErrNotFound. Whether the provider may be used (enabled, ...) is
// the generic sign-in gate's business, not the protocol's.
func (h *Handler) provider(ctx context.Context, idpID string) (*auth.IdpProvider, *Config, error) {
	idp, err := h.idps.GetIdpById(ctx, idpID)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: identity provider", apperr.ErrNotFound)
	}
	if idp.Type != auth.IdpTypeOIDC {
		return nil, nil, fmt.Errorf("%w: identity provider", apperr.ErrNotFound)
	}
	cfg, err := h.store.Get(ctx, idp.ID)
	if err != nil {
		return nil, nil, err
	}
	return idp, cfg, nil
}

// cookie comes back on the provider's top-level redirect, which Lax allows.
func (h *Handler) cookie() redirect.Cookie {
	return redirect.Cookie{Path: "/api/auth/oidc/", Secure: h.client.endpoints.Secure(), SameSite: http.SameSiteLaxMode}
}

// Routes adds where providers send people back to.
func (h *Handler) Routes(r chi.Router) { r.Get("/auth/oidc/{idpId}/callback", h.Callback) }

// Begin starts a sign-in with the given provider for the browser behind w and
// r and returns the URL to send it to. returnTo is where the user lands
// afterwards. The sign-in's state travels in a short-lived sealed cookie on the
// response, so nothing is stored on the server.
func (h *Handler) Begin(w http.ResponseWriter, r *http.Request, idpID, returnTo string) (string, error) {
	_, cfg, err := h.provider(r.Context(), idpID)
	if err != nil {
		return "", err
	}
	started, err := h.client.Begin(r.Context(), cfg, returnTo)
	if err != nil {
		return "", err
	}
	h.cookie().Set(w, started.State, started.Sealed)
	return started.AuthURL, nil
}

// Callback handles `GET /api/auth/oidc/{idpId}/callback`. It is a pure OIDC
// protocol endpoint: it turns the provider's response into a protocol-agnostic
// IdpAuthHandoff and gives it to the session layer.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	result := "refused"
	defer func() { telemetry.SignIns.Add(ctx, 1, "oidc", result) }()
	idpID := chi.URLParam(r, "idpId")

	idp, cfg, err := h.provider(ctx, idpID)
	if err != nil {
		log.Printf("oidc callback: provider %q: %v", idpID, err)
		result = "error"
		redirect.Refuse(w, r, redirect.Failed)
		return
	}

	q := r.URL.Query()
	state := q.Get("state")
	sealed := h.cookie().Take(w, r, state)
	res, err := h.client.Complete(ctx, cfg, state, q.Get("code"), q.Get("error"), sealed)
	if err != nil {
		log.Printf("oidc callback: idp %s: %v", idpID, err)
		switch {
		case errors.Is(err, ErrProviderDenied):
			idp.NoteSignIn(ctx, audit.User("", ""), nil, err)
			redirect.Refuse(w, r, redirect.Denied)
		case errors.Is(err, ErrFlowInvalid): // anybody can send these, so the audit log has none
			redirect.Refuse(w, r, redirect.Expired)
		default:
			result = "error"
			idp.NoteSignIn(ctx, audit.User("", ""), nil, err)
			redirect.Refuse(w, r, redirect.Failed)
		}
		return
	}

	result = redirect.SignIn(w, r, h.manager, res.Handoff, res.ReturnTo)
}
