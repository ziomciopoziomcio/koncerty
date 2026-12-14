package handlers

import (
	"errors"
	"net/http"
	"time"

	"koncerty/internal/db"
	"koncerty/internal/schedule"
)

func (a *App) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	now := time.Now().In(a.Cfg.Location)
	today := now.Format("2006-01-02")
	concerts, err := a.Store.ListConcerts(r.Context())
	if err != nil {
		http.Error(w, "Błąd bazy danych", http.StatusInternalServerError)
		return
	}

	type card struct {
		Snapshot schedule.Snapshot
		IsToday  bool
	}
	var cards []card
	for _, c := range concerts {
		items, _ := a.Store.ListProgramItems(r.Context(), c.ID)
		snap := schedule.Calculate(c, items, now, a.Cfg.Location).PublicCopy()
		cards = append(cards, card{
			Snapshot: snap,
			IsToday:  c.EventDate == today,
		})
	}

	_, isAdmin := a.OIDC.CurrentAdmin(r)
	a.render(w, "home.html", map[string]any{
		"Title":   "Koncerty • OSM Sosnowa",
		"Cards":   cards,
		"IsAdmin": isAdmin,
		"BodyCls": "bg-slate-950 text-slate-100 min-h-screen",
	})
}

func (a *App) handlePublicView(w http.ResponseWriter, r *http.Request) {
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

	embed := r.URL.Query().Get("embed") == "1"
	pubSnap := snap.PublicCopy()

	a.render(w, "public.html", map[string]any{
		"Title":    concert.Title + " • Ekran Publiczny",
		"Concert":  concert,
		"Snapshot": pubSnap,
		"Embed":    embed,
		"BodyCls":  "bg-slate-950 text-white min-h-screen overflow-hidden select-none",
	})
}

func (a *App) handleBackstageView(w http.ResponseWriter, r *http.Request) {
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

	a.render(w, "backstage.html", map[string]any{
		"Title":    concert.Title + " • Ekran Kulisy",
		"Concert":  concert,
		"Snapshot": snap,
		"BodyCls":  "bg-slate-950 text-slate-100 min-h-screen",
	})
}
