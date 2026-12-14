package handlers

import (
	"encoding/json"
	"net/http"
	"time"

	"koncerty/internal/models"
	"koncerty/internal/schedule"
)

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := a.Store.Ping(r.Context()); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "DOWN",
			"error":  err.Error(),
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "UP",
	})
}

type activeConcertDTO struct {
	ID                  int64                  `json:"id"`
	Slug                string                 `json:"slug"`
	Title               string                 `json:"title"`
	Subtitle            string                 `json:"subtitle"`
	EventDate           string                 `json:"event_date"`
	PlannedStartTime    string                 `json:"planned_start_time"`
	Status              models.ConcertStatus   `json:"status"`
	StatusLabel         string                 `json:"status_label"`
	DelayMinutes        int                    `json:"delay_minutes"`
	DelayStatus         string                 `json:"delay_status"`
	DelayBadgeText      string                 `json:"delay_badge_text"`
	EstimatedEndStr     string                 `json:"estimated_end_str"`
	CompletedCount      int                    `json:"completed_count"`
	EffectiveTotalCount int                    `json:"effective_total_count"`
	TickerMessage       string                 `json:"ticker_message,omitempty"`
	ActiveItem          *schedule.ComputedItem `json:"active_item,omitempty"`
	NextItem            *schedule.ComputedItem `json:"next_item,omitempty"`
	PublicURL           string                 `json:"public_url"`
	EmbedURL            string                 `json:"embed_url"`
}

func (a *App) handleActiveConcertsAPI(w http.ResponseWriter, r *http.Request) {
	now := time.Now().In(a.Cfg.Location)
	today := now.Format("2006-01-02")

	concerts, err := a.Store.ListActiveOrTodayConcerts(r.Context(), today)
	if err != nil {
		http.Error(w, `{"error":"database error"}`, http.StatusInternalServerError)
		return
	}

	base := a.externalBaseURL(r)
	result := make([]activeConcertDTO, 0, len(concerts))
	for _, c := range concerts {
		items, err := a.Store.ListProgramItems(r.Context(), c.ID)
		if err != nil {
			continue
		}
		snap := schedule.Calculate(c, items, now, a.Cfg.Location).PublicCopy()
		result = append(result, activeConcertDTO{
			ID:                  c.ID,
			Slug:                c.Slug,
			Title:               c.Title,
			Subtitle:            c.Subtitle,
			EventDate:           c.EventDate,
			PlannedStartTime:    c.PlannedStartTime,
			Status:              c.Status,
			StatusLabel:         snap.StatusLabel,
			DelayMinutes:        snap.DelayMinutes,
			DelayStatus:         snap.DelayStatus,
			DelayBadgeText:      snap.DelayBadgeText,
			EstimatedEndStr:     snap.EstimatedEndStr,
			CompletedCount:      snap.CompletedCount,
			EffectiveTotalCount: snap.EffectiveTotalCount,
			TickerMessage:       snap.TickerMessage,
			ActiveItem:          snap.ActiveItem,
			NextItem:            snap.NextItem,
			PublicURL:           base + "/s/" + c.Slug,
			EmbedURL:            base + "/s/" + c.Slug + "?embed=1",
		})
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"generated_at": now.Format(time.RFC3339),
		"timezone":     "Europe/Warsaw",
		"concerts":     result,
	})
}
