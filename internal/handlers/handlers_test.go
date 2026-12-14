package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"koncerty/internal/auth"
	"koncerty/internal/config"
	"koncerty/internal/db"
	"koncerty/internal/models"
	"koncerty/internal/sse"
)

func setupTestApp(t *testing.T) (*App, http.Handler) {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatalf("load Warsaw tz: %v", err)
	}
	cfg := &config.Config{
		Port:                 "8080",
		DBPath:               ":memory:",
		SessionSecret:        []byte("test-secret-key-32-bytes-minimum!!"),
		KeycloakRequiredRole: "concerts-manager",
		DevBypassAuth:        true,
		Location:             loc,
	}
	store, err := db.Open(":memory:", loc)
	if err != nil {
		t.Fatalf("open sqlite memory db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	app, err := NewApp(cfg, store, auth.NewOIDCManager(cfg), sse.NewHub())
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	return app, app.Router()
}

func TestHealthAndBulkImportAndStageControlScope(t *testing.T) {
	app, router := setupTestApp(t)

	// 1. /health
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"UP"`) {
		t.Fatalf("expected UP health, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Create two concerts with distinct PINs
	hash1, _ := auth.HashPassword("111111")
	c1, err := app.Store.CreateConcert(t.Context(), &models.Concert{
		Slug:                "koncert-1",
		Title:               "Koncert Pierwszy",
		Subtitle:            "Sala A",
		EventDate:           time.Now().In(app.Cfg.Location).Format("2006-01-02"),
		PlannedStartTime:    "17:00",
		Status:              models.StatusUpcoming,
		ControlPasswordHash: hash1,
		ControlPIN:          "111111",
	})
	if err != nil {
		t.Fatalf("create c1: %v", err)
	}

	hash2, _ := auth.HashPassword("222222")
	_, err = app.Store.CreateConcert(t.Context(), &models.Concert{
		Slug:                "koncert-2",
		Title:               "Koncert Drugi",
		Subtitle:            "Sala B",
		EventDate:           time.Now().In(app.Cfg.Location).Format("2006-01-02"),
		PlannedStartTime:    "18:00",
		Status:              models.StatusUpcoming,
		ControlPasswordHash: hash2,
		ControlPIN:          "222222",
	})
	if err != nil {
		t.Fatalf("create c2: %v", err)
	}

	// 3. Bulk import items into concert 1
	items := parseBulkProgramText("Jan Kowalski | Chopin Etiuda | 6 | Fortepian otwarty\nAnna Nowak | Bach Preludium | 4 | Mikrofon statywowy")
	if len(items) != 2 {
		t.Fatalf("expected 2 parsed items, got %d", len(items))
	}
	if err := app.Store.BulkCreateProgramItems(t.Context(), c1.ID, items); err != nil {
		t.Fatalf("bulk create: %v", err)
	}

	// 4. Unauthenticated stage action is rejected
	reqStartUnauth := httptest.NewRequest(http.MethodPost, "/s/koncert-1/control/start", nil)
	reqStartUnauth.Header.Set("HX-Request", "true")
	recUnauth := httptest.NewRecorder()
	router.ServeHTTP(recUnauth, reqStartUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without stage cookie, got %d", recUnauth.Code)
	}

	// 5. Log in to concert 1 control with PIN 111111
	form := url.Values{"password": {"111111"}}
	reqLogin := httptest.NewRequest(http.MethodPost, "/s/koncert-1/control/login", strings.NewReader(form.Encode()))
	reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recLogin := httptest.NewRecorder()
	router.ServeHTTP(recLogin, reqLogin)
	if recLogin.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect on login, got %d", recLogin.Code)
	}
	cookies := recLogin.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected stage session cookie")
	}

	// 6. Concert 1 cookie MUST NOT authorize Concert 2
	reqCross := httptest.NewRequest(http.MethodPost, "/s/koncert-2/control/start", nil)
	reqCross.Header.Set("HX-Request", "true")
	for _, ck := range cookies {
		reqCross.AddCookie(ck)
	}
	recCross := httptest.NewRecorder()
	router.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using concert-1 cookie on concert-2, got %d", recCross.Code)
	}

	// 7. Start concert 1 & verify active concerts API + public/backstage notes isolation
	reqStart := httptest.NewRequest(http.MethodPost, "/s/koncert-1/control/start", nil)
	reqStart.Header.Set("Accept", "application/json")
	for _, ck := range cookies {
		reqStart.AddCookie(ck)
	}
	recStart := httptest.NewRecorder()
	router.ServeHTTP(recStart, reqStart)
	if recStart.Code != http.StatusOK {
		t.Fatalf("expected 200 starting concert 1, got %d", recStart.Code)
	}

	// Public view must NOT contain backstage tech note "Fortepian otwarty"
	reqPub := httptest.NewRequest(http.MethodGet, "/s/koncert-1?embed=1", nil)
	recPub := httptest.NewRecorder()
	router.ServeHTTP(recPub, reqPub)
	if recPub.Code != http.StatusOK {
		t.Fatalf("public view status %d", recPub.Code)
	}
	if bytes.Contains(recPub.Body.Bytes(), []byte("Fortepian otwarty")) {
		t.Fatalf("public view leaked backstage technical notes!")
	}

	// Backstage view MUST contain backstage tech note
	reqBack := httptest.NewRequest(http.MethodGet, "/s/koncert-1/backstage", nil)
	recBack := httptest.NewRecorder()
	router.ServeHTTP(recBack, reqBack)
	if recBack.Code != http.StatusOK {
		t.Fatalf("backstage view status %d", recBack.Code)
	}
	if !bytes.Contains(recBack.Body.Bytes(), []byte("Fortepian otwarty")) {
		t.Fatalf("backstage view missing technical notes")
	}

	// /api/v1/concerts/active
	reqAPI := httptest.NewRequest(http.MethodGet, "/api/v1/concerts/active", nil)
	recAPI := httptest.NewRecorder()
	router.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusOK {
		t.Fatalf("active API status %d", recAPI.Code)
	}
	var payload struct {
		Concerts []activeConcertDTO `json:"concerts"`
	}
	if err := json.Unmarshal(recAPI.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode active API: %v", err)
	}
	if len(payload.Concerts) != 2 {
		t.Fatalf("expected 2 active/today concerts, got %d", len(payload.Concerts))
	}
	if payload.Concerts[0].Slug != "koncert-1" || payload.Concerts[0].Status != models.StatusLive {
		t.Fatalf("expected koncert-1 LIVE first, got %+v", payload.Concerts[0])
	}
}
