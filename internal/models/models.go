package models

import "time"

// ConcertStatus represents the lifecycle state of a concert.
type ConcertStatus string

const (
	StatusUpcoming ConcertStatus = "UPCOMING"
	StatusLive     ConcertStatus = "LIVE"
	StatusPaused   ConcertStatus = "PAUSED"
	StatusFinished ConcertStatus = "FINISHED"
)

// ItemType represents the kind of program entry.
type ItemType string

const (
	ItemTypePerformance ItemType = "PERFORMANCE"
	ItemTypeBreak       ItemType = "BREAK"
	ItemTypeSpeech      ItemType = "SPEECH"
	ItemTypeTech        ItemType = "TECH"
)

// ItemStatus represents the live progression state of a program item.
type ItemStatus string

const (
	ItemPending ItemStatus = "PENDING"
	ItemActive  ItemStatus = "ACTIVE"
	ItemDone    ItemStatus = "DONE"
	ItemSkipped ItemStatus = "SKIPPED"
)

// Concert represents a concert or school event.
type Concert struct {
	ID                  int64         `json:"id"`
	Slug                string        `json:"slug"`
	Title               string        `json:"title"`
	Subtitle            string        `json:"subtitle"`
	EventDate           string        `json:"event_date"`          // YYYY-MM-DD in Europe/Warsaw
	PlannedStartTime    string        `json:"planned_start_time"`  // HH:MM in Europe/Warsaw
	Status              ConcertStatus `json:"status"`
	ActualStartAt       *time.Time    `json:"actual_start_at,omitempty"`
	ManualOffsetMinutes int           `json:"manual_offset_minutes"`
	TickerMessage       string        `json:"ticker_message"`
	ControlPasswordHash string        `json:"-"`
	ControlPIN          string        `json:"-"`
	CreatedBy           string        `json:"created_by"`
	CreatedAt           time.Time     `json:"created_at"`
}

// ProgramItem represents a single entry in a concert program.
type ProgramItem struct {
	ID                     int64      `json:"id"`
	ConcertID              int64      `json:"concert_id"`
	Position               int        `json:"position"`
	ItemType               ItemType   `json:"item_type"`
	PerformerName          string     `json:"performer_name"`
	PieceTitle             string     `json:"piece_title"`
	Accompanist            string     `json:"accompanist"`
	PlannedDurationMinutes int        `json:"planned_duration_minutes"`
	Status                 ItemStatus `json:"status"`
	ActualStartAt          *time.Time `json:"actual_start_at,omitempty"`
	ActualEndAt            *time.Time `json:"actual_end_at,omitempty"`
	Notes                  string     `json:"notes"`
}

// ConcertStatusLabelPL returns the Polish display label for a concert status.
func ConcertStatusLabelPL(s ConcertStatus) string {
	switch s {
	case StatusUpcoming:
		return "PLANOWANY"
	case StatusLive:
		return "NA ŻYWO"
	case StatusPaused:
		return "PRZERWA"
	case StatusFinished:
		return "ZAKOŃCZONY"
	default:
		return string(s)
	}
}

// ItemTypeLabelPL returns the Polish display label for a program item type.
func ItemTypeLabelPL(t ItemType) string {
	switch t {
	case ItemTypePerformance:
		return "Występ"
	case ItemTypeBreak:
		return "Przerwa"
	case ItemTypeSpeech:
		return "Przemówienie"
	case ItemTypeTech:
		return "Techniczne"
	default:
		return string(t)
	}
}

// ItemStatusLabelPL returns the Polish display label for a program item status.
func ItemStatusLabelPL(s ItemStatus) string {
	switch s {
	case ItemPending:
		return "Oczekuje"
	case ItemActive:
		return "Na scenie"
	case ItemDone:
		return "Zakończony"
	case ItemSkipped:
		return "Pominięty"
	default:
		return string(s)
	}
}
