package schedule

import (
	"fmt"
	"math"
	"sort"
	"time"

	"koncerty/internal/models"
)

// ComputedItem holds a program item enriched with planned and live estimated timestamps.
type ComputedItem struct {
	ID                     int64             `json:"id"`
	Position               int               `json:"position"`
	ItemType               models.ItemType   `json:"item_type"`
	TypeLabel              string            `json:"type_label"`
	PerformerName          string            `json:"performer_name"`
	PieceTitle             string            `json:"piece_title"`
	Accompanist            string            `json:"accompanist"`
	PlannedDurationMinutes int               `json:"planned_duration_minutes"`
	Status                 models.ItemStatus `json:"status"`
	StatusLabel            string            `json:"status_label"`
	Notes                  string            `json:"notes,omitempty"`

	PlannedStart      time.Time `json:"planned_start"`
	PlannedEnd        time.Time `json:"planned_end"`
	PlannedStartStr   string    `json:"planned_start_str"`
	PlannedEndStr     string    `json:"planned_end_str"`
	EstimatedStart    time.Time `json:"estimated_start"`
	EstimatedEnd      time.Time `json:"estimated_end"`
	EstimatedStartStr string    `json:"estimated_start_str"`
	EstimatedEndStr   string    `json:"estimated_end_str"`

	ActualStartAt    *time.Time `json:"actual_start_at,omitempty"`
	ActualEndAt      *time.Time `json:"actual_end_at,omitempty"`
	ActualStartISO   string     `json:"actual_start_iso,omitempty"`
	ElapsedSeconds   int        `json:"elapsed_seconds"`
	RemainingSeconds int        `json:"remaining_seconds"`
	IsOverrun        bool       `json:"is_overrun"`
}

// Snapshot represents the deterministic live state of a concert at a given timestamp.
type Snapshot struct {
	ConcertID           int64                `json:"concert_id"`
	Slug                string               `json:"slug"`
	Title               string               `json:"title"`
	Subtitle            string               `json:"subtitle"`
	EventDate           string               `json:"event_date"`
	PlannedStartTime    string               `json:"planned_start_time"`
	Status              models.ConcertStatus `json:"status"`
	StatusLabel         string               `json:"status_label"`
	ManualOffsetMinutes int                  `json:"manual_offset_minutes"`
	TickerMessage       string               `json:"ticker_message"`

	ServerNow      time.Time `json:"server_now"`
	ServerNowISO   string    `json:"server_now_iso"`
	ServerClockStr string    `json:"server_clock_str"`
	PlannedEndStr  string    `json:"planned_end_str"`
	EstimatedEndStr string   `json:"estimated_end_str"`

	TotalPlannedMinutes int    `json:"total_planned_minutes"`
	DelayMinutes        int    `json:"delay_minutes"`
	DelayStatus         string `json:"delay_status"` // ON_TIME | DELAYED | EARLY
	DelayBadgeText      string `json:"delay_badge_text"`

	CompletedCount      int `json:"completed_count"`
	EffectiveTotalCount int `json:"effective_total_count"`
	TotalItems          int `json:"total_items"`
	ProgressPercent     int `json:"progress_percent"`

	ActiveItem   *ComputedItem  `json:"active_item,omitempty"`
	NextItem     *ComputedItem  `json:"next_item,omitempty"`
	ThirdItem    *ComputedItem  `json:"third_item,omitempty"`
	UpNextItems  []ComputedItem `json:"up_next_items"`
	Items        []ComputedItem `json:"items"`
}

// Calculate computes the deterministic live schedule and delay snapshot for a concert.
func Calculate(concert models.Concert, rawItems []models.ProgramItem, now time.Time, loc *time.Location) Snapshot {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)

	itemsCopy := make([]models.ProgramItem, len(rawItems))
	copy(itemsCopy, rawItems)
	sort.SliceStable(itemsCopy, func(i, j int) bool {
		if itemsCopy[i].Position == itemsCopy[j].Position {
			return itemsCopy[i].ID < itemsCopy[j].ID
		}
		return itemsCopy[i].Position < itemsCopy[j].Position
	})

	plannedStart, err := time.ParseInLocation("2006-01-02 15:04", concert.EventDate+" "+concert.PlannedStartTime, loc)
	if err != nil {
		plannedStart = time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), now.Minute(), 0, 0, loc)
	}

	computed := make([]ComputedItem, len(itemsCopy))
	plannedCursor := plannedStart
	totalPlannedMin := 0
	doneCount := 0
	effectiveTotal := 0

	for i, it := range itemsCopy {
		dur := time.Duration(it.PlannedDurationMinutes) * time.Minute
		totalPlannedMin += it.PlannedDurationMinutes
		if it.Status != models.ItemSkipped {
			effectiveTotal++
		}
		if it.Status == models.ItemDone {
			doneCount++
		}

		pStart := plannedCursor
		pEnd := plannedCursor.Add(dur)
		plannedCursor = pEnd

		computed[i] = ComputedItem{
			ID:                     it.ID,
			Position:               it.Position,
			ItemType:               it.ItemType,
			TypeLabel:              models.ItemTypeLabelPL(it.ItemType),
			PerformerName:          it.PerformerName,
			PieceTitle:             it.PieceTitle,
			Accompanist:            it.Accompanist,
			PlannedDurationMinutes: it.PlannedDurationMinutes,
			Status:                 it.Status,
			StatusLabel:            models.ItemStatusLabelPL(it.Status),
			Notes:                  it.Notes,
			PlannedStart:           pStart,
			PlannedEnd:             pEnd,
			PlannedStartStr:        pStart.Format("15:04"),
			PlannedEndStr:          pEnd.Format("15:04"),
			ActualStartAt:          it.ActualStartAt,
			ActualEndAt:            it.ActualEndAt,
		}
	}
	originalPlannedEnd := plannedCursor

	var estimatedConcertEnd time.Time
	var delayMinutes int

	switch concert.Status {
	case models.StatusUpcoming:
		cursor := plannedStart.Add(time.Duration(concert.ManualOffsetMinutes) * time.Minute)
		for i := range computed {
			if computed[i].Status == models.ItemSkipped {
				computed[i].EstimatedStart = cursor
				computed[i].EstimatedEnd = cursor
			} else {
				dur := time.Duration(computed[i].PlannedDurationMinutes) * time.Minute
				computed[i].EstimatedStart = cursor
				computed[i].EstimatedEnd = cursor.Add(dur)
				cursor = computed[i].EstimatedEnd
			}
			computed[i].EstimatedStartStr = computed[i].EstimatedStart.Format("15:04")
			computed[i].EstimatedEndStr = computed[i].EstimatedEnd.Format("15:04")
		}
		estimatedConcertEnd = cursor
		delayMinutes = concert.ManualOffsetMinutes

	case models.StatusFinished:
		var lastEnd *time.Time
		for i := range computed {
			it := &computed[i]
			switch it.Status {
			case models.ItemDone:
				start := it.PlannedStart
				if it.ActualStartAt != nil {
					start = it.ActualStartAt.In(loc)
				}
				end := start.Add(time.Duration(it.PlannedDurationMinutes) * time.Minute)
				if it.ActualEndAt != nil {
					end = it.ActualEndAt.In(loc)
				}
				it.EstimatedStart = start
				it.EstimatedEnd = end
				it.ElapsedSeconds = int(math.Max(0, end.Sub(start).Seconds()))
				if lastEnd == nil || end.After(*lastEnd) {
					e := end
					lastEnd = &e
				}
			case models.ItemSkipped:
				it.EstimatedStart = it.PlannedStart
				it.EstimatedEnd = it.PlannedStart
			default:
				it.EstimatedStart = it.PlannedStart
				it.EstimatedEnd = it.PlannedEnd
			}
			it.EstimatedStartStr = it.EstimatedStart.Format("15:04")
			it.EstimatedEndStr = it.EstimatedEnd.Format("15:04")
		}
		if lastEnd != nil {
			estimatedConcertEnd = *lastEnd
		} else {
			estimatedConcertEnd = originalPlannedEnd
		}
		if len(computed) == 0 {
			delayMinutes = concert.ManualOffsetMinutes
		} else {
			delayMinutes = int(math.Round(estimatedConcertEnd.Sub(originalPlannedEnd).Minutes()))
		}

	default: // LIVE or PAUSED
		activeIdx := -1
		var activeEstEnd time.Time
		var lastDoneEnd *time.Time

		for i := range computed {
			it := &computed[i]
			switch it.Status {
			case models.ItemDone:
				start := it.PlannedStart
				if it.ActualStartAt != nil {
					start = it.ActualStartAt.In(loc)
				}
				end := start.Add(time.Duration(it.PlannedDurationMinutes) * time.Minute)
				if it.ActualEndAt != nil {
					end = it.ActualEndAt.In(loc)
				}
				it.EstimatedStart = start
				it.EstimatedEnd = end
				it.EstimatedStartStr = start.Format("15:04")
				it.EstimatedEndStr = end.Format("15:04")
				it.ElapsedSeconds = int(math.Max(0, end.Sub(start).Seconds()))
				if lastDoneEnd == nil || end.After(*lastDoneEnd) {
					e := end
					lastDoneEnd = &e
				}
			case models.ItemActive:
				start := now
				if it.ActualStartAt != nil {
					start = it.ActualStartAt.In(loc)
				}
				dur := time.Duration(it.PlannedDurationMinutes) * time.Minute
				estEnd := start.Add(dur)
				elapsed := int(math.Max(0, now.Sub(start).Seconds()))
				remaining := int(estEnd.Sub(now).Seconds())

				it.EstimatedStart = start
				it.EstimatedEnd = estEnd
				it.EstimatedStartStr = start.Format("15:04")
				it.EstimatedEndStr = estEnd.Format("15:04")
				it.ActualStartISO = start.Format(time.RFC3339)
				it.ElapsedSeconds = elapsed
				it.RemainingSeconds = remaining
				it.IsOverrun = elapsed > it.PlannedDurationMinutes*60

				if activeIdx == -1 {
					activeIdx = i
					activeEstEnd = estEnd
				}
			case models.ItemSkipped:
				it.EstimatedStart = it.PlannedStart
				it.EstimatedEnd = it.PlannedStart
				it.EstimatedStartStr = it.EstimatedStart.Format("15:04")
				it.EstimatedEndStr = it.EstimatedEnd.Format("15:04")
			}
		}

		// Calculate dynamic cursor for PENDING items:
		// max(now, active_item_estimated_end) + manual_offset_minutes
		var base time.Time
		if activeIdx != -1 {
			base = activeEstEnd
			if now.After(base) {
				base = now
			}
		} else {
			base = now
			if concert.ActualStartAt != nil && concert.ActualStartAt.In(loc).After(base) {
				base = concert.ActualStartAt.In(loc)
			}
			if lastDoneEnd != nil && lastDoneEnd.After(base) {
				base = *lastDoneEnd
			}
		}
		cursor := base.Add(time.Duration(concert.ManualOffsetMinutes) * time.Minute)
		if cursor.Before(now) {
			cursor = now
		}

		hasPending := false
		for i := range computed {
			if computed[i].Status != models.ItemPending {
				continue
			}
			hasPending = true
			dur := time.Duration(computed[i].PlannedDurationMinutes) * time.Minute
			computed[i].EstimatedStart = cursor
			computed[i].EstimatedEnd = cursor.Add(dur)
			computed[i].EstimatedStartStr = computed[i].EstimatedStart.Format("15:04")
			computed[i].EstimatedEndStr = computed[i].EstimatedEnd.Format("15:04")
			cursor = computed[i].EstimatedEnd
		}

		if hasPending {
			estimatedConcertEnd = cursor
		} else if activeIdx != -1 {
			estimatedConcertEnd = cursor
		} else if lastDoneEnd != nil {
			estimatedConcertEnd = *lastDoneEnd
		} else {
			estimatedConcertEnd = now
		}

		if len(computed) == 0 {
			delayMinutes = concert.ManualOffsetMinutes
		} else {
			delayMinutes = int(math.Round(estimatedConcertEnd.Sub(originalPlannedEnd).Minutes()))
		}
	}

	delayStatus, delayBadge := formatDelayBadge(delayMinutes)

	progressPct := 0
	if effectiveTotal > 0 {
		progressPct = (doneCount * 100) / effectiveTotal
		if progressPct > 100 {
			progressPct = 100
		}
	}

	var activePtr, nextPtr, thirdPtr *ComputedItem
	var pendingItems []ComputedItem
	for i := range computed {
		if computed[i].Status == models.ItemActive && activePtr == nil {
			itemCopy := computed[i]
			activePtr = &itemCopy
		} else if computed[i].Status == models.ItemPending {
			pendingItems = append(pendingItems, computed[i])
		}
	}
	if len(pendingItems) > 0 {
		n := pendingItems[0]
		nextPtr = &n
	}
	if len(pendingItems) > 1 {
		t := pendingItems[1]
		thirdPtr = &t
	}
	upNext := pendingItems
	if len(upNext) > 5 {
		upNext = upNext[:5]
	}

	return Snapshot{
		ConcertID:           concert.ID,
		Slug:                concert.Slug,
		Title:               concert.Title,
		Subtitle:            concert.Subtitle,
		EventDate:           concert.EventDate,
		PlannedStartTime:    concert.PlannedStartTime,
		Status:              concert.Status,
		StatusLabel:         models.ConcertStatusLabelPL(concert.Status),
		ManualOffsetMinutes: concert.ManualOffsetMinutes,
		TickerMessage:       concert.TickerMessage,
		ServerNow:           now,
		ServerNowISO:        now.Format(time.RFC3339),
		ServerClockStr:      now.Format("15:04:05"),
		PlannedEndStr:       originalPlannedEnd.Format("15:04"),
		EstimatedEndStr:     estimatedConcertEnd.Format("15:04"),
		TotalPlannedMinutes: totalPlannedMin,
		DelayMinutes:        delayMinutes,
		DelayStatus:         delayStatus,
		DelayBadgeText:      delayBadge,
		CompletedCount:      doneCount,
		EffectiveTotalCount: effectiveTotal,
		TotalItems:          len(computed),
		ProgressPercent:     progressPct,
		ActiveItem:          activePtr,
		NextItem:            nextPtr,
		ThirdItem:           thirdPtr,
		UpNextItems:         upNext,
		Items:               computed,
	}
}

// PublicCopy returns a deep-sanitized copy of Snapshot with backstage technical notes stripped.
func (s Snapshot) PublicCopy() Snapshot {
	out := s
	if s.ActiveItem != nil {
		c := *s.ActiveItem
		c.Notes = ""
		out.ActiveItem = &c
	}
	if s.NextItem != nil {
		c := *s.NextItem
		c.Notes = ""
		out.NextItem = &c
	}
	if s.ThirdItem != nil {
		c := *s.ThirdItem
		c.Notes = ""
		out.ThirdItem = &c
	}
	if len(s.UpNextItems) > 0 {
		out.UpNextItems = make([]ComputedItem, len(s.UpNextItems))
		for i, it := range s.UpNextItems {
			it.Notes = ""
			out.UpNextItems[i] = it
		}
	}
	if len(s.Items) > 0 {
		out.Items = make([]ComputedItem, len(s.Items))
		for i, it := range s.Items {
			it.Notes = ""
			out.Items[i] = it
		}
	}
	return out
}

func formatDelayBadge(delay int) (status string, text string) {
	switch {
	case delay > 1:
		return "DELAYED", fmt.Sprintf("OPÓŹNIENIE +%d min", delay)
	case delay < -1:
		return "EARLY", fmt.Sprintf("PRZED CZASEM -%d min", -delay)
	default:
		return "ON_TIME", "O CZASIE"
	}
}
