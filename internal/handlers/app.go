package handlers

import (
	"context"
	"encoding/json"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"koncerty/internal/auth"
	"koncerty/internal/config"
	"koncerty/internal/db"
	"koncerty/internal/models"
	"koncerty/internal/schedule"
	"koncerty/internal/sse"
	"koncerty/web"
)

// App bundles shared dependencies for HTTP handlers.
type App struct {
	Cfg       *config.Config
	Store     *db.Store
	OIDC      *auth.OIDCManager
	Hub       *sse.Hub
	Templates map[string]*template.Template
}

// NewApp parses embedded HTML templates and initializes the handler bundle.
func NewApp(cfg *config.Config, store *db.Store, oidcMgr *auth.OIDCManager, hub *sse.Hub) (*App, error) {
	funcMap := template.FuncMap{
		"toJSON": func(v any) template.JS {
			b, err := json.Marshal(v)
			if err != nil {
				return template.JS("{}")
			}
			return template.JS(b)
		},
		"statusLabel": models.ConcertStatusLabelPL,
		"itemTypePL":  models.ItemTypeLabelPL,
		"itemStatusPL": models.ItemStatusLabelPL,
		"add": func(a, b int) int { return a + b },
		"formatDuration": func(mins int) string {
			h := mins / 60
			m := mins % 60
			if h > 0 {
				return string(rune('0'+h)) + " godz. " + itoa(m) + " min"
			}
			return itoa(m) + " min"
		},
	}

	pages := []string{
		"home.html",
		"admin_list.html",
		"admin_concert.html",
		"control_login.html",
		"control.html",
		"public.html",
		"backstage.html",
	}

	tmpls := make(map[string]*template.Template, len(pages))
	for _, p := range pages {
		t, err := template.New("layout.html").Funcs(funcMap).ParseFS(
			web.Assets,
			"templates/layout.html",
			"templates/"+p,
		)
		if err != nil {
			return nil, err
		}
		tmpls[p] = t
	}

	return &App{
		Cfg:       cfg,
		Store:     store,
		OIDC:      oidcMgr,
		Hub:       hub,
		Templates: tmpls,
	}, nil
}

// Router builds the standard net/http ServeMux with all application routes.
func (a *App) Router() http.Handler {
	mux := http.NewServeMux()

	// Embedded static files
	staticSub, _ := fs.Sub(web.Assets, "static")
	fileServer := http.FileServer(http.FS(staticSub))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		fileServer.ServeHTTP(w, r)
	})))

	// Health & Ecosystem REST API
	mux.HandleFunc("GET /health", a.handleHealth)
	mux.HandleFunc("GET /api/v1/concerts/active", a.handleActiveConcertsAPI)
	mux.HandleFunc("GET /api/stream/{slug}", a.handleSSEStream)

	// Public landing & public/backstage concert views
	mux.HandleFunc("GET /{$}", a.handleHome)
	mux.HandleFunc("GET /s/{slug}", a.handlePublicView)
	mux.HandleFunc("GET /s/{slug}/backstage", a.handleBackstageView)

	// Live Stage Control (Per-concert PIN or Keycloak admin bypass)
	mux.HandleFunc("GET /s/{slug}/control", a.handleControlView)
	mux.HandleFunc("POST /s/{slug}/control/login", a.handleControlLogin)
	mux.HandleFunc("POST /s/{slug}/control/logout", a.handleControlLogout)
	mux.HandleFunc("POST /s/{slug}/control/start", a.requireStageAccess(a.handleControlStart))
	mux.HandleFunc("POST /s/{slug}/control/next", a.requireStageAccess(a.handleControlNext))
	mux.HandleFunc("POST /s/{slug}/control/finish-current", a.requireStageAccess(a.handleControlFinishCurrent))
	mux.HandleFunc("POST /s/{slug}/control/skip", a.requireStageAccess(a.handleControlSkip))
	mux.HandleFunc("POST /s/{slug}/control/activate", a.requireStageAccess(a.handleControlActivate))
	mux.HandleFunc("POST /s/{slug}/control/pause", a.requireStageAccess(a.handleControlPause))
	mux.HandleFunc("POST /s/{slug}/control/finish", a.requireStageAccess(a.handleControlFinish))
	mux.HandleFunc("POST /s/{slug}/control/offset", a.requireStageAccess(a.handleControlOffset))
	mux.HandleFunc("POST /s/{slug}/control/ticker", a.requireStageAccess(a.handleControlTicker))

	// OIDC Auth endpoints
	mux.HandleFunc("GET /auth/login", a.OIDC.HandleLogin)
	mux.HandleFunc("GET /auth/callback", a.OIDC.HandleCallback)
	mux.HandleFunc("GET /auth/logout", a.OIDC.HandleLogout)
	mux.HandleFunc("POST /auth/logout", a.OIDC.HandleLogout)

	// Organizer Admin Panel (/admin)
	adminMux := http.NewServeMux()
	adminMux.HandleFunc("GET /admin", a.handleAdminList)
	adminMux.HandleFunc("POST /admin/concerts", a.handleAdminCreateConcert)
	adminMux.HandleFunc("GET /admin/concerts/{id}", a.handleAdminConcertDetail)
	adminMux.HandleFunc("POST /admin/concerts/{id}", a.handleAdminUpdateConcert)
	adminMux.HandleFunc("POST /admin/concerts/{id}/delete", a.handleAdminDeleteConcert)
	adminMux.HandleFunc("POST /admin/concerts/{id}/reset", a.handleAdminResetConcert)
	adminMux.HandleFunc("POST /admin/concerts/{id}/password", a.handleAdminUpdatePassword)
	adminMux.HandleFunc("GET /admin/concerts/{id}/qr.png", a.handleAdminQRCode)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items", a.handleAdminAddItem)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items/import", a.handleAdminBulkImport)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items/reorder", a.handleAdminReorderItems)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items/{itemId}/update", a.handleAdminUpdateItem)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items/{itemId}/move", a.handleAdminMoveItem)
	adminMux.HandleFunc("POST /admin/concerts/{id}/items/{itemId}/delete", a.handleAdminDeleteItem)

	mux.Handle("/admin", a.OIDC.RequireAdmin(adminMux))
	mux.Handle("/admin/", a.OIDC.RequireAdmin(adminMux))

	return securityHeaders(mux)
}

func (a *App) render(w http.ResponseWriter, page string, data any) {
	t, ok := a.Templates[page]
	if !ok {
		http.Error(w, "Nieznany szablon", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout.html", data); err != nil {
		slog.Error("template render error", "page", page, "err", err)
	}
}

func (a *App) buildSnapshot(ctx context.Context, slug string) (*models.Concert, schedule.Snapshot, error) {
	concert, err := a.Store.GetConcertBySlug(ctx, slug)
	if err != nil {
		return nil, schedule.Snapshot{}, err
	}
	items, err := a.Store.ListProgramItems(ctx, concert.ID)
	if err != nil {
		return nil, schedule.Snapshot{}, err
	}
	now := time.Now().In(a.Cfg.Location)
	snap := schedule.Calculate(*concert, items, now, a.Cfg.Location)
	return concert, snap, nil
}

func (a *App) broadcastSlug(ctx context.Context, slug string) {
	_, snap, err := a.buildSnapshot(ctx, slug)
	if err != nil {
		slog.Error("broadcast snapshot error", "slug", slug, "err", err)
		return
	}
	a.Hub.Broadcast(slug, snap)
}

// StartLiveTicker periodically pushes refreshed schedule snapshots for active SSE streams
// so overrun delays update automatically on all kiosks even without button clicks.
func (a *App) StartLiveTicker(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			slugs := a.Hub.ActiveSlugs()
			for _, slug := range slugs {
				concert, snap, err := a.buildSnapshot(ctx, slug)
				if err != nil {
					continue
				}
				if concert.Status == models.StatusLive || concert.Status == models.StatusPaused {
					a.Hub.Broadcast(slug, snap)
				}
			}
		}
	}
}

func (a *App) externalBaseURL(r *http.Request) string {
	if a.Cfg.BaseURL != "" {
		return a.Cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// Allow embedding public kiosk (?embed=1) on tablice.sosnowa.it
		if strings.HasPrefix(r.URL.Path, "/s/") && !strings.HasSuffix(r.URL.Path, "/control") {
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' https://tablice.sosnowa.it https://*.sosnowa.it http://localhost:*")
		} else {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		}
		next.ServeHTTP(w, r)
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
