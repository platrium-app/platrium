package api

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"platrium/internal/apperr"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
)

// StorageEventsRoute is where storage reports what arrived.
const StorageEventsRoute = storage.WebhookPath + "{backendId}"

// TokenFromAddress takes the token of a webhook out of the address, for storage that can't
// send a header. It has to come before anything that logs requests.
func TokenFromAddress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, storage.WebhookPath); ok {
			if id, token, ok := strings.Cut(rest, "/"); ok {
				r = r.Clone(r.Context())
				r.Header.Set("Authorization", "Bearer "+token)
				r.URL.Path, r.URL.RawPath = storage.WebhookPath+id, ""
				r.RequestURI = r.URL.RequestURI()
			}
		}
		next.ServeHTTP(w, r)
	})
}

// StorageEvents takes what storage reports, and answers 200 once a crash can't lose it any
// more. After any other answer, storage has to send it again.
func StorageEvents(backends *storage.Backends) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		answer := func(status int) { http.Error(w, http.StatusText(status), status) }
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			answer(http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, queue.MaxBody))
		if err != nil {
			status := http.StatusBadRequest
			if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			answer(status)
			return
		}
		id := chi.URLParam(r, "backendId")
		switch err := backends.Report(r.Context(), id, strings.TrimSpace(token), body); {
		case err == nil:
			w.WriteHeader(http.StatusOK)
		case errors.Is(err, storage.ErrWrongToken):
			answer(http.StatusUnauthorized)
		case errors.Is(err, apperr.ErrInvalid):
			answer(http.StatusBadRequest)
		default:
			log.Printf("storage: could not take an event of the backend %s: %v", id, err)
			answer(http.StatusServiceUnavailable)
		}
	}
}
