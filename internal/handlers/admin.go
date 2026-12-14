package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"koncerty/internal/auth"
	"koncerty/internal/db"
	"koncerty/internal/models"
	"koncerty/internal/schedule"
)

func (a *App) handleAdminList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/admin" {
		http.NotFound(w, r)
		return
	}
	user, _ := auth.AdminFromContext(r.Context())
	concerts, err := a.Store.ListConcerts(r.Context())
	if err != nil {
		http.Error(w, "Błąd bazy danych", http.StatusInternalServerError)
		return
	}

	now := time.Now().In(a.Cfg.Location)
	type row struct {
		Concert  models.Concert
		Snapshot schedule.Snapshot
	}
	rows := make([]row, 0, len(concerts))
	for _, c := range concerts {
		items, _ := a.Store.ListProgramItems(r.Context(), c.ID)
		rows = append(rows, row{
			Concert:  c,
			Snapshot: schedule.Calculate(c, items, now, a.Cfg.Location),
		})
	}

	a.render(w, "admin_list.html", map[string]any{
		"Title":       "Panel Organizatora • Koncerty OSM Sosnowa",
		"User":        user,
		"Rows":        rows,
		"TodayDate":   now.Format("2006-01-02"),
		"DefaultTime": "17:00",
		"BaseURL":     a.externalBaseURL(r),
		"BodyCls":     "bg-slate-50 text-slate-900 min-h-screen",
	})
}

func (a *App) handleAdminCreateConcert(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Nieprawidłowe dane formularza", http.StatusBadRequest)
		return
	}
	user, _ := auth.AdminFromContext(r.Context())
	createdBy := "admin"
	if user != nil && user.Name != "" {
		createdBy = user.Name
	}

	title := strings.TrimSpace(r.FormValue("title"))
	subtitle := strings.TrimSpace(r.FormValue("subtitle"))
	if subtitle == "" {
		subtitle = "Sala Koncertowa • OSM Sosnowa"
	}
	eventDate := strings.TrimSpace(r.FormValue("event_date"))
	startTime := strings.TrimSpace(r.FormValue("planned_start_time"))
	slug := slugifyPL(strings.TrimSpace(r.FormValue("slug")))
	if slug == "" {
		slug = slugifyPL(title)
	}
	if slug == "" {
		slug = "koncert-" + strconv.FormatInt(time.Now().Unix(), 10)
	}
	if title == "" || eventDate == "" || startTime == "" {
		http.Error(w, "Wymagane pola: tytuł, data, godzina rozpoczęcia", http.StatusBadRequest)
		return
	}

	pin := strings.TrimSpace(r.FormValue("control_pin"))
	if pin == "" {
		pin, _ = auth.GenerateRandomPIN(6)
	}
	hash, err := auth.HashPassword(pin)
	if err != nil {
		http.Error(w, "Błąd szyfrowania hasła", http.StatusInternalServerError)
		return
	}

	// Ensure slug uniqueness if already taken
	if _, err := a.Store.GetConcertBySlug(r.Context(), slug); err == nil {
		slug = slug + "-" + strconv.FormatInt(time.Now().Unix()%10000, 10)
	}

	created, err := a.Store.CreateConcert(r.Context(), &models.Concert{
		Slug:                slug,
		Title:               title,
		Subtitle:            subtitle,
		EventDate:           eventDate,
		PlannedStartTime:    startTime,
		Status:              models.StatusUpcoming,
		ControlPasswordHash: hash,
		ControlPIN:          pin,
		CreatedBy:           createdBy,
	})
	if err != nil {
		http.Error(w, "Nie udało się utworzyć koncertu: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(created.ID, 10), http.StatusSeeOther)
}

func (a *App) handleAdminConcertDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "Błąd serwera", http.StatusInternalServerError)
		return
	}
	items, err := a.Store.ListProgramItems(r.Context(), concert.ID)
	if err != nil {
		http.Error(w, "Błąd bazy danych", http.StatusInternalServerError)
		return
	}
	now := time.Now().In(a.Cfg.Location)
	snap := schedule.Calculate(*concert, items, now, a.Cfg.Location)
	user, _ := auth.AdminFromContext(r.Context())
	baseURL := a.externalBaseURL(r)

	a.render(w, "admin_concert.html", map[string]any{
		"Title":       concert.Title + " • Edycja programu",
		"User":        user,
		"Concert":     concert,
		"Snapshot":    snap,
		"BaseURL":     baseURL,
		"ControlURL":  baseURL + "/s/" + concert.Slug + "/control",
		"PublicURL":   baseURL + "/s/" + concert.Slug,
		"BackstageURL": baseURL + "/s/" + concert.Slug + "/backstage",
		"Flash":       r.URL.Query().Get("msg"),
		"BodyCls":     "bg-slate-50 text-slate-900 min-h-screen",
	})
}

func (a *App) handleAdminUpdateConcert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	oldConcert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Nieprawidłowe dane", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	subtitle := strings.TrimSpace(r.FormValue("subtitle"))
	eventDate := strings.TrimSpace(r.FormValue("event_date"))
	startTime := strings.TrimSpace(r.FormValue("planned_start_time"))
	slug := slugifyPL(strings.TrimSpace(r.FormValue("slug")))
	if slug == "" {
		slug = oldConcert.Slug
	}

	if err := a.Store.UpdateConcertDetails(r.Context(), id, slug, title, subtitle, eventDate, startTime); err != nil {
		http.Error(w, "Błąd zapisu: "+err.Error(), http.StatusBadRequest)
		return
	}
	a.broadcastSlug(r.Context(), slug)
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10)+"?msg=saved", http.StatusSeeOther)
}

func (a *App) handleAdminDeleteConcert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = a.Store.DeleteConcert(r.Context(), id)
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *App) handleAdminResetConcert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	c, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := a.Store.ResetConcertLiveState(r.Context(), id); err != nil {
		http.Error(w, "Błąd resetu", http.StatusInternalServerError)
		return
	}
	a.broadcastSlug(r.Context(), c.Slug)
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10)+"?msg=reset", http.StatusSeeOther)
}

func (a *App) handleAdminUpdatePassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	action := r.FormValue("action")
	pin := strings.TrimSpace(r.FormValue("control_password"))
	if action == "generate" || pin == "" {
		pin, err = auth.GenerateRandomPIN(6)
		if err != nil {
			http.Error(w, "Błąd generatora PIN", http.StatusInternalServerError)
			return
		}
	}
	hash, err := auth.HashPassword(pin)
	if err != nil {
		http.Error(w, "Błąd szyfrowania hasła", http.StatusInternalServerError)
		return
	}
	if err := a.Store.UpdateConcertControlPassword(r.Context(), id, hash, pin); err != nil {
		http.Error(w, "Błąd zapisu hasła", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10)+"?msg=pin", http.StatusSeeOther)
}

func (a *App) handleAdminQRCode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := a.externalBaseURL(r)
	targetURL := base + "/s/" + concert.Slug + "/control"
	switch r.URL.Query().Get("target") {
	case "public":
		targetURL = base + "/s/" + concert.Slug
	case "backstage":
		targetURL = base + "/s/" + concert.Slug + "/backstage"
	}

	png, err := qrcode.Encode(targetURL, qrcode.Medium, 320)
	if err != nil {
		http.Error(w, "Błąd generowania kodu QR", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(png)
}

func (a *App) handleAdminAddItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	dur, _ := strconv.Atoi(r.FormValue("planned_duration_minutes"))
	if dur <= 0 {
		dur = 5
	}
	itemType := models.ItemType(strings.TrimSpace(r.FormValue("item_type")))
	if itemType == "" {
		itemType = models.ItemTypePerformance
	}
	performer := strings.TrimSpace(r.FormValue("performer_name"))
	if performer == "" {
		performer = models.ItemTypeLabelPL(itemType)
	}
	_, err = a.Store.CreateProgramItem(r.Context(), &models.ProgramItem{
		ConcertID:              concert.ID,
		ItemType:               itemType,
		PerformerName:          performer,
		PieceTitle:             strings.TrimSpace(r.FormValue("piece_title")),
		Accompanist:            strings.TrimSpace(r.FormValue("accompanist")),
		PlannedDurationMinutes: dur,
		Notes:                  strings.TrimSpace(r.FormValue("notes")),
	})
	if err != nil {
		http.Error(w, "Błąd dodawania punktu", http.StatusInternalServerError)
		return
	}
	a.broadcastSlug(r.Context(), concert.Slug)
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (a *App) handleAdminBulkImport(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	raw := r.FormValue("bulk_text")
	items := parseBulkProgramText(raw)
	if len(items) > 0 {
		if err := a.Store.BulkCreateProgramItems(r.Context(), concert.ID, items); err != nil {
			http.Error(w, "Błąd importu programu", http.StatusInternalServerError)
			return
		}
		a.broadcastSlug(r.Context(), concert.Slug)
	}
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10)+"?msg=imported", http.StatusSeeOther)
}

func (a *App) handleAdminUpdateItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("itemId"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	dur, _ := strconv.Atoi(r.FormValue("planned_duration_minutes"))
	if dur <= 0 {
		dur = 1
	}
	err = a.Store.UpdateProgramItem(r.Context(), &models.ProgramItem{
		ID:                     itemID,
		ConcertID:              concert.ID,
		ItemType:               models.ItemType(r.FormValue("item_type")),
		PerformerName:          strings.TrimSpace(r.FormValue("performer_name")),
		PieceTitle:             strings.TrimSpace(r.FormValue("piece_title")),
		Accompanist:            strings.TrimSpace(r.FormValue("accompanist")),
		PlannedDurationMinutes: dur,
		Notes:                  strings.TrimSpace(r.FormValue("notes")),
	})
	if err != nil {
		http.Error(w, "Błąd aktualizacji punktu", http.StatusInternalServerError)
		return
	}
	a.broadcastSlug(r.Context(), concert.Slug)
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (a *App) handleAdminMoveItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("itemId"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	dir, _ := strconv.Atoi(r.FormValue("dir"))
	if dir != -1 && dir != 1 {
		dir = 0
	}
	if dir != 0 {
		_ = a.Store.MoveProgramItem(r.Context(), concert.ID, itemID, dir)
		a.broadcastSlug(r.Context(), concert.Slug)
	}
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func (a *App) handleAdminReorderItems(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var payload struct {
		IDs []int64 `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "Nieprawidłowy JSON", http.StatusBadRequest)
		return
	}
	if err := a.Store.ReorderProgramItems(r.Context(), concert.ID, payload.IDs); err != nil {
		http.Error(w, "Błąd zmiany kolejności", http.StatusInternalServerError)
		return
	}
	a.broadcastSlug(r.Context(), concert.Slug)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (a *App) handleAdminDeleteItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("itemId"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	concert, err := a.Store.GetConcertByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	_ = a.Store.DeleteProgramItem(r.Context(), concert.ID, itemID)
	a.broadcastSlug(r.Context(), concert.Slug)
	http.Redirect(w, r, "/admin/concerts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

// parseBulkProgramText parses lines formatted as:
// Wykonawca | Utwór | Czas w min | Uwagi [| Akompaniament]
// Also supports semicolon, tab, or comma delimiters when pipe is absent.
func parseBulkProgramText(raw string) []models.ProgramItem {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var items []models.ProgramItem
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := "|"
		switch {
		case strings.Contains(line, "|"):
			sep = "|"
		case strings.Contains(line, "\t"):
			sep = "\t"
		case strings.Contains(line, ";"):
			sep = ";"
		case strings.Contains(line, ","):
			sep = ","
		}
		parts := strings.Split(line, sep)
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		// Skip common Polish header line
		low0 := strings.ToLower(parts[0])
		if low0 == "wykonawca" || low0 == "performer" {
			continue
		}

		item := models.ProgramItem{
			ItemType:               models.ItemTypePerformance,
			PerformerName:          parts[0],
			PlannedDurationMinutes: 5,
		}
		lowPerformer := strings.ToLower(item.PerformerName)
		switch {
		case strings.Contains(lowPerformer, "przerwa"):
			item.ItemType = models.ItemTypeBreak
		case strings.Contains(lowPerformer, "przemów"), strings.Contains(lowPerformer, "powitanie"), strings.Contains(lowPerformer, "słowo wstępne"):
			item.ItemType = models.ItemTypeSpeech
		case strings.Contains(lowPerformer, "strojenie"), strings.Contains(lowPerformer, "przemeblow"), strings.Contains(lowPerformer, "techn"):
			item.ItemType = models.ItemTypeTech
		}

		if len(parts) > 1 {
			item.PieceTitle = parts[1]
		}
		if len(parts) > 2 && parts[2] != "" {
			cleaned := strings.TrimSuffix(strings.ToLower(parts[2]), "min")
			cleaned = strings.TrimSpace(cleaned)
			if d, err := strconv.Atoi(cleaned); err == nil && d > 0 {
				item.PlannedDurationMinutes = d
			}
		}
		if len(parts) > 3 {
			item.Notes = parts[3]
		}
		if len(parts) > 4 {
			item.Accompanist = parts[4]
		}
		items = append(items, item)
	}
	return items
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func slugifyPL(s string) string {
	replacer := strings.NewReplacer(
		"ą", "a", "ć", "c", "ę", "e", "ł", "l", "ń", "n", "ó", "o", "ś", "s", "ź", "z", "ż", "z",
		"Ą", "a", "Ć", "c", "Ę", "e", "Ł", "l", "Ń", "n", "Ó", "o", "Ś", "s", "Ź", "z", "Ż", "z",
	)
	s = strings.ToLower(replacer.Replace(s))
	s = nonSlugChars.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}
