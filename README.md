# Koncerty OSM Sosnowa (`koncerty.sosnowa.it`)

Lekki system zarządzania przebiegiem koncertów i wydarzeń scenicznych dla **OSM Sosnowa** — napisany w Go (SQLite pure-Go WAL, `html/template`, HTMX, Alpine.js, Tailwind CSS, SSE).

---

## Funkcjonalności

- **Panel Organizatora (`/admin`):** chroniony przez Keycloak OIDC (rola `concerts-manager`), tworzenie koncertów, szybki import programu z tekstu/CSV, zmiana kolejności metodą przeciągnij-i-upuść (drag & drop) lub strzałkami, obliczanie czasu końcowego oraz delegowanie dostępu scenicznego przez PIN/hasło i kod QR.
- **Sterowanie Sceną (`/s/{slug}/control`):** widok mobilny dla inspicjenta/nauczyciela za kulisami zabezpieczony indywidualnym PIN-em koncertu (lub automatyczny dostęp dla zalogowanych w Keycloak). Duże przyciski: **Rozpocznij koncert**, **Zakończ i start następnego**, **Pomiń punkt**, **Korekty `-5m / -1m / +1m / +5m`**, pasek komunikatów oraz stoper czasu występu.
- **Ekran Publiczny (`/s/{slug}` oraz `?embed=1`):** wysokokontrastowy tryb kioskowy na telewizory i do osadzenia w `tablice.sosnowa.it`, aktualizowany na żywo przez SSE (`< 200ms`).
- **Ekran Kulisy (`/s/{slug}/backstage`):** podgląd wykonawcy na scenie, żółte wyróżnienie kolejnego punktu (**PRZYGOTOWAĆ SIĘ**) oraz uwag technicznych ukrytych przed publicznością.
- **API ekosystemowe:** `GET /health` oraz `GET /api/v1/concerts/active`.

---

## Konfiguracja klienta Keycloak (`koncerty-client`)

W panelu administracyjnym Keycloak dla realmu **`OSM Sosnowa`** (`https://sso.sosnowa.it`):

1. **Utwórz klienta (`Clients` -> `Create client`):**
   - **Client type:** `OpenID Connect`
   - **Client ID:** `koncerty-client`
   - **Name:** `Koncerty OSM Sosnowa`
2. **Ustawienia dostępu (`Capability config`):**
   - **Client authentication:** `ON` (Confidential client — generuje `Client Secret`)
   - **Authentication flow:** zaznacz `Standard flow` (Authorization Code Flow)
3. **Adresy przekierowań (`Login settings`):**
   - **Root URL:** `https://koncerty.sosnowa.it`
   - **Home URL:** `https://koncerty.sosnowa.it/admin`
   - **Valid redirect URIs:**
     - `https://koncerty.sosnowa.it/auth/callback`
     - `http://localhost:8095/auth/callback` *(opcjonalnie do testów lokalnych)*
   - **Valid post logout redirect URIs:**
     - `https://koncerty.sosnowa.it/*`
     - `http://localhost:8095/*`
   - **Web origins:** `https://koncerty.sosnowa.it`
4. **Pobierz sekret (`Credentials`):**
   - Skopiuj **Client secret** do zmiennej `KEYCLOAK_CLIENT_SECRET` w pliku `.env`.
5. **Utwórz rolę `concerts-manager`:**
   - W **Realm roles** (lub **Client roles** dla `koncerty-client` — aplikacja sprawdza zarówno `realm_access.roles`, jak i `resource_access.koncerty-client.roles`) utwórz rolę o nazwie `concerts-manager`.
   - Przypisz tę rolę wybranym nauczycielom/organizatorom (`Users` -> wybrany użytkownik -> `Role mapping` -> `Assign role`).
6. **Weryfikacja mapowania ról w tokenie:**
   - Domyślnie Keycloak dołącza `realm_access` oraz `resource_access` do `access_token`, który aplikacja weryfikuje podpisem JWKS realmu. Jeśli chcesz, aby role były także w `id_token`, w `Client scopes` -> `roles` upewnij się, że mappery `realm roles` i `client roles` mają włączone `Add to ID token`.

---

## Uruchomienie lokalne (tryb deweloperski)

```bash
export DEV_BYPASS_AUTH=true
go run ./cmd/server
```
Aplikacja wystartuje pod adresem `http://localhost:8080` (panel organizatora: `http://localhost:8080/admin`).

---

## Wdrożenie produkcyjne (Docker)

1. Skopiuj `.env.example` do `.env` i uzupełnij wartości (`SESSION_SECRET`, `KEYCLOAK_CLIENT_SECRET`).
2. Umieść certyfikat CA szkoły/Keycloaka w `./ca-bundle.crt` (jeśli używany jest wewnętrzny urząd certyfikacji; w przeciwnym razie skopiuj systemowy `/etc/ssl/certs/ca-certificates.crt`).
3. Uruchom kontener:

```bash
docker compose up -d --build
```

Serwis będzie dostępny na porcie **8095** (`http://127.0.0.1:8095`), gotowy do podpięcia pod reverse proxy (`koncerty.sosnowa.it`).
