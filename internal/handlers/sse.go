package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"koncerty/internal/auth"
	"koncerty/internal/db"
)

func (a *App) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	concert, snap, err := a.buildSnapshot(r.Context(), slug)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Błąd serwera", http.StatusInternalServerError)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming nieobsługiwany", http.StatusInternalServerError)
		return
	}

	view := r.URL.Query().Get("view")
	includeNotes := false
	if view == "backstage" {
		includeNotes = true
	} else if view == "control" {
		if _, isAdmin := a.OIDC.CurrentAdmin(r); isAdmin || auth.HasStageAccess(r, concert.ID, a.Cfg.SessionSecret) {
			includeNotes = true
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	client := a.Hub.Subscribe(slug, includeNotes)
	defer a.Hub.Unsubscribe(client)

	initial := snap
	if !includeNotes {
		initial = snap.PublicCopy()
	}
	if b, err := json.Marshal(initial); err == nil {
		_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", b)
		flusher.Flush()
	}

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case payload, ok := <-client.Ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", payload)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
