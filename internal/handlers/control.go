package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"koncerty/internal/auth"
	"koncerty/internal/db"
	"koncerty/internal/models"
)

type stageCtxKey string

const concertCtxKey stageCtxKey = "concert"

func (a *App) hasControlAccess(r *http.Request, concert *models.Concert) (authorized bool, isAdmin bool) {
	if _, ok := a.OIDC.CurrentAdmin(r); ok {
		return true, true
	}
	if auth.HasStageAccess(r, concert.ID, a.Cfg.SessionSecret) {
		return true, false
	}
	return false, false
}

func (a *App) requireStageAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		slug := r.PathValue("slug")
		concert, err := a.Store.GetConcertBySlug(r.Context(), slug)
		if err != nil {
			if errors.Is(err, db.ErrNotFound) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "Błąd serwera", http.StatusInternalServerError)
			return
		}
		ok, _ := a.hasControlAccess(r, concert)
		if !ok {
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", "/s/"+slug+"/control")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/s/"+slug+"/control", http.StatusSeeOther)
			return
		}
		ctx := context.WithValue(r.Context(), concertCtxKey, concert)
		next(w, r.WithContext(ctx))
	}
}

func concertFromCtx(ctx context.Context) *models.Concert {
	c, _ := ctx.Value(concertCtxKey).(*models.Concert)
	return c
}

func (a *App) handleControlView(w http.ResponseWriter, r *http.Request) {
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

	authorized, isAdmin := a.hasControlAccess(r, concert)
	if !authorized {
		errMsg := ""
		if r.URL.Query().Get("err") == "1" {
			errMsg = "Nieprawidłowy PIN lub hasło sceny."
		} else if r.URL.Query().Get("err") == "unset" {
			errMsg = "Dla tego koncertu nie ustawiono jeszcze hasła sterowania sceną."
		}
		a.render(w, "control_login.html", map[string]any{
			"Title":   concert.Title + " • Logowanie sceny",
			"Concert": concert,
			"Error":   errMsg,
			"BodyCls": "bg-slate-950 text-slate-100 min-h-screen flex items-center justify-center p-4",
		})
		return
	}

	a.render(w, "control.html", map[string]any{
		"Title":    concert.Title + " • Sterowanie sceną",
		"Concert":  concert,
		"Snapshot": snap,
		"IsAdmin":  isAdmin,
		"BodyCls":  "bg-slate-950 text-slate-100 min-h-screen",
	})
}

func (a *App) handleControlLogin(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	concert, err := a.Store.GetConcertBySlug(r.Context(), slug)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Błąd serwera", http.StatusInternalServerError)
		return
	}

	if concert.ControlPasswordHash == "" {
		http.Redirect(w, r, "/s/"+slug+"/control?err=unset", http.StatusSeeOther)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/s/"+slug+"/control?err=1", http.StatusSeeOther)
		return
	}
	password := strings.TrimSpace(r.FormValue("password"))
	if !auth.CheckPassword(concert.ControlPasswordHash, password) {
		http.Redirect(w, r, "/s/"+slug+"/control?err=1", http.StatusSeeOther)
		return
	}

	auth.SetStageCookie(w, r, concert.ID, concert.Slug, a.Cfg.SessionSecret)
	http.Redirect(w, r, "/s/"+slug+"/control", http.StatusSeeOther)
}

func (a *App) handleControlLogout(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	concert, err := a.Store.GetConcertBySlug(r.Context(), slug)
	if err == nil {
		auth.ClearStageCookie(w, r, concert.ID, concert.Slug)
	}
	http.Redirect(w, r, "/s/"+slug+"/control", http.StatusSeeOther)
}

func (a *App) respondControlAction(w http.ResponseWriter, r *http.Request, slug string) {
	_, snap, err := a.buildSnapshot(r.Context(), slug)
	if err == nil {
		a.Hub.Broadcast(slug, snap)
	}
	if r.Header.Get("HX-Request") == "true" || strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snap)
		return
	}
	http.Redirect(w, r, "/s/"+slug+"/control", http.StatusSeeOther)
}

func (a *App) handleControlStart(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.StartConcert(r.Context(), c.ID, now); err != nil {
		http.Error(w, "Nie udało się rozpocząć koncertu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlNext(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.NextItem(r.Context(), c.ID, now, true); err != nil {
		http.Error(w, "Nie udało się przejść do kolejnego punktu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlFinishCurrent(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.NextItem(r.Context(), c.ID, now, false); err != nil {
		http.Error(w, "Nie udało się zakończyć bieżącego punktu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlSkip(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	_ = r.ParseForm()
	var itemID int64
	if raw := r.FormValue("item_id"); raw != "" {
		itemID, _ = strconv.ParseInt(raw, 10, 64)
	}
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.SkipItem(r.Context(), c.ID, itemID, now); err != nil {
		http.Error(w, "Nie udało się pominąć punktu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlActivate(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	_ = r.ParseForm()
	itemID, err := strconv.ParseInt(r.FormValue("item_id"), 10, 64)
	if err != nil || itemID <= 0 {
		http.Error(w, "Nieprawidłowe ID punktu", http.StatusBadRequest)
		return
	}
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.ActivateSpecificItem(r.Context(), c.ID, itemID, now); err != nil {
		http.Error(w, "Nie udało się uruchomić punktu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlPause(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	if err := a.Store.TogglePause(r.Context(), c.ID); err != nil {
		http.Error(w, "Nie udało się zmienić stanu pauzy", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlFinish(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	now := time.Now().In(a.Cfg.Location)
	if err := a.Store.FinishConcert(r.Context(), c.ID, now); err != nil {
		http.Error(w, "Nie udało się zakończyć koncertu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlOffset(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	_ = r.ParseForm()
	if r.FormValue("reset") == "1" {
		if err := a.Store.SetManualOffset(r.Context(), c.ID, 0); err != nil {
			http.Error(w, "Błąd zapisu przesunięcia", http.StatusInternalServerError)
			return
		}
		a.respondControlAction(w, r, c.Slug)
		return
	}
	delta, err := strconv.Atoi(r.FormValue("delta"))
	if err != nil || delta < -60 || delta > 60 {
		http.Error(w, "Nieprawidłowa korekta czasu", http.StatusBadRequest)
		return
	}
	if err := a.Store.AdjustManualOffset(r.Context(), c.ID, delta); err != nil {
		http.Error(w, "Błąd zapisu przesunięcia", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}

func (a *App) handleControlTicker(w http.ResponseWriter, r *http.Request) {
	c := concertFromCtx(r.Context())
	_ = r.ParseForm()
	msg := strings.TrimSpace(r.FormValue("ticker_message"))
	if r.FormValue("clear") == "1" {
		msg = ""
	}
	if err := a.Store.UpdateTickerMessage(r.Context(), c.ID, msg); err != nil {
		http.Error(w, "Błąd zapisu komunikatu", http.StatusInternalServerError)
		return
	}
	a.respondControlAction(w, r, c.Slug)
}
