package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"koncerty/internal/config"
)

const (
	adminCookieName     = "koncerty_admin_session"
	oidcStateCookieName = "koncerty_oidc_state"
	adminSessionTTL     = 12 * time.Hour
)

type contextKey string

const adminUserKey contextKey = "admin_user"

// AdminUser represents an authenticated organizer/manager.
type AdminUser struct {
	Subject string `json:"sub"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Exp     int64  `json:"exp"`
}

// OIDCManager handles Keycloak OIDC authentication and signed admin session cookies.
type OIDCManager struct {
	cfg *config.Config

	mu       sync.Mutex
	provider *oidc.Provider
	oauth2   *oauth2.Config
}

// NewOIDCManager creates a new OIDC manager. Discovery is performed lazily so startup never blocks if Keycloak is offline.
func NewOIDCManager(cfg *config.Config) *OIDCManager {
	return &OIDCManager{cfg: cfg}
}

func (m *OIDCManager) ensureProvider(ctx context.Context) (*oidc.Provider, *oauth2.Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.provider != nil && m.oauth2 != nil {
		return m.provider, m.oauth2, nil
	}
	if m.cfg.KeycloakIssuerURL == "" {
		return nil, nil, errors.New("KEYCLOAK_ISSUER_URL nie jest skonfigurowany")
	}

	provider, err := oidc.NewProvider(ctx, m.cfg.KeycloakIssuerURL)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc discovery: %w", err)
	}
	oa := &oauth2.Config{
		ClientID:     m.cfg.KeycloakClientID,
		ClientSecret: m.cfg.KeycloakClientSecret,
		RedirectURL:  m.cfg.KeycloakRedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
	m.provider = provider
	m.oauth2 = oa
	return provider, oa, nil
}

// RequireAdmin protects /admin routes using Keycloak OIDC (or DEV_BYPASS_AUTH=true).
func (m *OIDCManager) RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, ok := m.CurrentAdmin(r); ok {
			ctx := context.WithValue(r.Context(), adminUserKey, user)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		if m.cfg.DevBypassAuth {
			devUser := AdminUser{
				Subject: "dev-bypass",
				Name:    "Administrator (DEV)",
				Email:   "dev@sosnowa.it",
				Exp:     time.Now().Add(adminSessionTTL).Unix(),
			}
			m.setAdminCookie(w, r, devUser)
			ctx := context.WithValue(r.Context(), adminUserKey, &devUser)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		nextURL := r.URL.RequestURI()
		http.Redirect(w, r, "/auth/login?next="+urlQueryEscape(nextURL), http.StatusFound)
	})
}

// CurrentAdmin returns the authenticated AdminUser from the signed session cookie if valid.
func (m *OIDCManager) CurrentAdmin(r *http.Request) (*AdminUser, bool) {
	c, err := r.Cookie(adminCookieName)
	if err != nil {
		return nil, false
	}
	raw, ok := verifySigned(c.Value, m.cfg.SessionSecret)
	if !ok {
		return nil, false
	}
	var user AdminUser
	if err := json.Unmarshal(raw, &user); err != nil {
		return nil, false
	}
	if time.Now().Unix() > user.Exp {
		return nil, false
	}
	return &user, true
}

// AdminFromContext extracts the AdminUser stored by RequireAdmin.
func AdminFromContext(ctx context.Context) (*AdminUser, bool) {
	u, ok := ctx.Value(adminUserKey).(*AdminUser)
	return u, ok
}

// HandleLogin starts the Keycloak OIDC authorization code flow.
func (m *OIDCManager) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if m.cfg.DevBypassAuth {
		devUser := AdminUser{
			Subject: "dev-bypass",
			Name:    "Administrator (DEV)",
			Email:   "dev@sosnowa.it",
			Exp:     time.Now().Add(adminSessionTTL).Unix(),
		}
		m.setAdminCookie(w, r, devUser)
		http.Redirect(w, r, sanitizeNextURL(r.URL.Query().Get("next")), http.StatusFound)
		return
	}

	_, oa, err := m.ensureProvider(r.Context())
	if err != nil {
		slog.Error("OIDC discovery failed", "err", err)
		http.Error(w, "Błąd połączenia z serwerem logowania Keycloak: "+err.Error(), http.StatusBadGateway)
		return
	}

	state, err := randomToken(24)
	if err != nil {
		http.Error(w, "Błąd generatora losowego", http.StatusInternalServerError)
		return
	}
	nonce, err := randomToken(24)
	if err != nil {
		http.Error(w, "Błąd generatora losowego", http.StatusInternalServerError)
		return
	}
	nextURL := sanitizeNextURL(r.URL.Query().Get("next"))

	statePayload, _ := json.Marshal(struct {
		State string `json:"state"`
		Nonce string `json:"nonce"`
		Next  string `json:"next"`
		Exp   int64  `json:"exp"`
	}{
		State: state,
		Nonce: nonce,
		Next:  nextURL,
		Exp:   time.Now().Add(10 * time.Minute).Unix(),
	})

	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    signPayload(statePayload, m.cfg.SessionSecret),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
		MaxAge:   600,
	})

	authURL := oa.AuthCodeURL(state, oidc.Nonce(nonce))
	http.Redirect(w, r, authURL, http.StatusFound)
}

// HandleCallback processes the OIDC authorization response and checks Keycloak roles.
func (m *OIDCManager) HandleCallback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(oidcStateCookieName)
	if err != nil {
		http.Error(w, "Brak ciasteczka stanu OIDC. Spróbuj zalogować się ponownie.", http.StatusBadRequest)
		return
	}
	rawState, ok := verifySigned(c.Value, m.cfg.SessionSecret)
	if !ok {
		http.Error(w, "Nieprawidłowy podpis stanu OIDC.", http.StatusBadRequest)
		return
	}
	var st struct {
		State string `json:"state"`
		Nonce string `json:"nonce"`
		Next  string `json:"next"`
		Exp   int64  `json:"exp"`
	}
	if err := json.Unmarshal(rawState, &st); err != nil || time.Now().Unix() > st.Exp {
		http.Error(w, "Sesja logowania wygasła. Spróbuj ponownie.", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("state") != st.State {
		http.Error(w, "Niezgodny parametr state.", http.StatusBadRequest)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})

	provider, oa, err := m.ensureProvider(r.Context())
	if err != nil {
		http.Error(w, "Błąd OIDC: "+err.Error(), http.StatusBadGateway)
		return
	}

	oauth2Token, err := oa.Exchange(r.Context(), r.URL.Query().Get("code"))
	if err != nil {
		slog.Error("OIDC token exchange failed", "err", err)
		http.Error(w, "Błąd wymiany kodu autoryzacyjnego Keycloak.", http.StatusUnauthorized)
		return
	}

	rawIDToken, ok := oauth2Token.Extra("id_token").(string)
	if !ok {
		http.Error(w, "Brak id_token w odpowiedzi Keycloak.", http.StatusUnauthorized)
		return
	}

	idVerifier := provider.Verifier(&oidc.Config{ClientID: m.cfg.KeycloakClientID})
	idToken, err := idVerifier.Verify(r.Context(), rawIDToken)
	if err != nil {
		slog.Error("ID token verification failed", "err", err)
		http.Error(w, "Nieprawidłowy token tożsamości.", http.StatusUnauthorized)
		return
	}
	if idToken.Nonce != st.Nonce {
		http.Error(w, "Nieprawidłowy parametr nonce.", http.StatusUnauthorized)
		return
	}

	var idClaims keycloakClaims
	if err := idToken.Claims(&idClaims); err != nil {
		http.Error(w, "Błąd odczytu danych użytkownika.", http.StatusInternalServerError)
		return
	}

	hasRole := hasRequiredRole(idClaims, m.cfg.KeycloakClientID, m.cfg.KeycloakRequiredRole)

	// Keycloak typically puts realm_access & resource_access roles inside access_token.
	if !hasRole && oauth2Token.AccessToken != "" {
		accessVerifier := provider.Verifier(&oidc.Config{SkipClientIDCheck: true})
		if accessToken, err := accessVerifier.Verify(r.Context(), oauth2Token.AccessToken); err == nil {
			var accessClaims keycloakClaims
			if err := accessToken.Claims(&accessClaims); err == nil {
				hasRole = hasRequiredRole(accessClaims, m.cfg.KeycloakClientID, m.cfg.KeycloakRequiredRole)
			}
		}
	}

	if !hasRole {
		slog.Warn("User denied /admin due to missing role",
			"sub", idClaims.Sub, "email", idClaims.Email, "required_role", m.cfg.KeycloakRequiredRole)
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, "Brak dostępu. Wymagana rola Keycloak: %s.", m.cfg.KeycloakRequiredRole)
		return
	}

	name := idClaims.Name
	if name == "" {
		name = idClaims.PreferredUsername
	}
	if name == "" {
		name = idClaims.Email
	}

	user := AdminUser{
		Subject: idClaims.Sub,
		Name:    name,
		Email:   idClaims.Email,
		Exp:     time.Now().Add(adminSessionTTL).Unix(),
	}
	m.setAdminCookie(w, r, user)
	http.Redirect(w, r, sanitizeNextURL(st.Next), http.StatusFound)
}

// HandleLogout clears the local admin session cookie and redirects to home or Keycloak logout.
func (m *OIDCManager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
	if m.cfg.KeycloakIssuerURL != "" && !m.cfg.DevBypassAuth {
		http.Redirect(w, r, m.cfg.KeycloakIssuerURL+"/protocol/openid-connect/logout", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (m *OIDCManager) setAdminCookie(w http.ResponseWriter, r *http.Request, user AdminUser) {
	raw, _ := json.Marshal(user)
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    signPayload(raw, m.cfg.SessionSecret),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
		MaxAge:   int(adminSessionTTL.Seconds()),
	})
}

type keycloakClaims struct {
	Sub               string `json:"sub"`
	Name              string `json:"name"`
	PreferredUsername string `json:"preferred_username"`
	Email             string `json:"email"`
	RealmAccess       struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
	ResourceAccess map[string]struct {
		Roles []string `json:"roles"`
	} `json:"resource_access"`
}

func hasRequiredRole(claims keycloakClaims, clientID, requiredRole string) bool {
	if requiredRole == "" {
		return true
	}
	for _, r := range claims.RealmAccess.Roles {
		if r == requiredRole {
			return true
		}
	}
	if clientAccess, ok := claims.ResourceAccess[clientID]; ok {
		for _, r := range clientAccess.Roles {
			if r == requiredRole {
				return true
			}
		}
	}
	return false
}

func signPayload(payload, secret []byte) string {
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig
}

func verifySigned(token string, secret []byte) ([]byte, bool) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return nil, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(parts[0]))
	expectedSig := mac.Sum(nil)
	actualSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(expectedSig, actualSig) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, false
	}
	return raw, true
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func sanitizeNextURL(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return "/admin"
	}
	return next
}

func urlQueryEscape(s string) string {
	replacer := strings.NewReplacer("%", "%25", "&", "%26", "=", "%3D", "?", "%3F", " ", "%20")
	return replacer.Replace(s)
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
