package schedule

import (
	"testing"
	"time"

	"koncerty/internal/models"
)

func warsawLoc(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Fatalf("load Europe/Warsaw: %v", err)
	}
	return loc
}

func baseConcert() models.Concert {
	return models.Concert{
		ID:               1,
		Slug:             "koncert-wiosenny-2026",
		Title:            "Koncert Wiosenny",
		EventDate:        "2026-05-15",
		PlannedStartTime: "17:00",
		Status:           models.StatusUpcoming,
	}
}

func baseItems() []models.ProgramItem {
	return []models.ProgramItem{
		{ID: 1, ConcertID: 1, Position: 1, ItemType: models.ItemTypePerformance, PerformerName: "Jan Kowalski", PlannedDurationMinutes: 10, Status: models.ItemPending, Notes: "Mikrofon statywowy"},
		{ID: 2, ConcertID: 1, Position: 2, ItemType: models.ItemTypePerformance, PerformerName: "Anna Nowak", PlannedDurationMinutes: 10, Status: models.ItemPending, Notes: "Krzesło bez poręczy"},
		{ID: 3, ConcertID: 1, Position: 3, ItemType: models.ItemTypePerformance, PerformerName: "Piotr Zieliński", PlannedDurationMinutes: 10, Status: models.ItemPending},
	}
}

func TestUpcomingScheduleAndManualOffset(t *testing.T) {
	loc := warsawLoc(t)
	c := baseConcert()
	c.ManualOffsetMinutes = 5
	items := baseItems()
	now := time.Date(2026, 5, 15, 16, 45, 0, 0, loc)

	snap := Calculate(c, items, now, loc)
	if snap.DelayMinutes != 5 {
		t.Fatalf("expected delay 5, got %d", snap.DelayMinutes)
	}
	if snap.DelayBadgeText != "OPÓŹNIENIE +5 min" {
		t.Fatalf("unexpected badge: %q", snap.DelayBadgeText)
	}
	if snap.Items[0].EstimatedStartStr != "17:05" {
		t.Fatalf("expected item 1 at 17:05, got %s", snap.Items[0].EstimatedStartStr)
	}
	if snap.EstimatedEndStr != "17:35" {
		t.Fatalf("expected estimated end 17:35, got %s", snap.EstimatedEndStr)
	}
	if snap.PlannedEndStr != "17:30" {
		t.Fatalf("expected planned end 17:30, got %s", snap.PlannedEndStr)
	}
}

func TestLiveOnTimeAndOverrun(t *testing.T) {
	loc := warsawLoc(t)
	c := baseConcert()
	c.Status = models.StatusLive
	start1 := time.Date(2026, 5, 15, 17, 0, 0, 0, loc)
	c.ActualStartAt = &start1

	items := baseItems()
	items[0].Status = models.ItemActive
	items[0].ActualStartAt = &start1

	// Within planned 10m duration -> O CZASIE
	nowOnTime := time.Date(2026, 5, 15, 17, 4, 0, 0, loc)
	snap := Calculate(c, items, nowOnTime, loc)
	if snap.DelayStatus != "ON_TIME" || snap.DelayBadgeText != "O CZASIE" {
		t.Fatalf("expected O CZASIE, got %s (%s)", snap.DelayStatus, snap.DelayBadgeText)
	}
	if snap.Items[0].IsOverrun {
		t.Fatalf("expected not overrun at 4m")
	}
	if snap.Items[1].EstimatedStartStr != "17:10" || snap.EstimatedEndStr != "17:30" {
		t.Fatalf("unexpected estimates: item2=%s end=%s", snap.Items[1].EstimatedStartStr, snap.EstimatedEndStr)
	}

	// Overrun by 4 minutes (17:14 while item 1 was 10m from 17:00)
	nowOverrun := time.Date(2026, 5, 15, 17, 14, 0, 0, loc)
	snapOver := Calculate(c, items, nowOverrun, loc)
	if !snapOver.Items[0].IsOverrun {
		t.Fatalf("expected overrun at 14m")
	}
	if snapOver.DelayMinutes != 4 || snapOver.DelayBadgeText != "OPÓŹNIENIE +4 min" {
		t.Fatalf("expected +4 min delay, got %d (%s)", snapOver.DelayMinutes, snapOver.DelayBadgeText)
	}
	if snapOver.Items[1].EstimatedStartStr != "17:14" || snapOver.EstimatedEndStr != "17:34" {
		t.Fatalf("expected shifted estimates 17:14 / 17:34, got %s / %s", snapOver.Items[1].EstimatedStartStr, snapOver.EstimatedEndStr)
	}
}

func TestSkippedItemPullsScheduleEarlier(t *testing.T) {
	loc := warsawLoc(t)
	c := baseConcert()
	c.Status = models.StatusLive
	start1 := time.Date(2026, 5, 15, 17, 0, 0, 0, loc)
	end1 := time.Date(2026, 5, 15, 17, 10, 0, 0, loc)
	c.ActualStartAt = &start1

	items := baseItems()
	items[0].Status = models.ItemDone
	items[0].ActualStartAt = &start1
	items[0].ActualEndAt = &end1

	items[1].Status = models.ItemSkipped // 10m item skipped!

	items[2].Status = models.ItemActive
	items[2].ActualStartAt = &end1

	now := time.Date(2026, 5, 15, 17, 12, 0, 0, loc)
	snap := Calculate(c, items, now, loc)
	if snap.DelayMinutes != -10 || snap.DelayBadgeText != "PRZED CZASEM -10 min" {
		t.Fatalf("expected -10 min early, got %d (%s)", snap.DelayMinutes, snap.DelayBadgeText)
	}
	if snap.EstimatedEndStr != "17:20" {
		t.Fatalf("expected end 17:20, got %s", snap.EstimatedEndStr)
	}
	if snap.EffectiveTotalCount != 2 {
		t.Fatalf("expected 2 effective items, got %d", snap.EffectiveTotalCount)
	}
}

func TestPublicCopyStripsNotes(t *testing.T) {
	loc := warsawLoc(t)
	c := baseConcert()
	items := baseItems()
	items[0].Status = models.ItemActive
	start := time.Date(2026, 5, 15, 17, 0, 0, 0, loc)
	items[0].ActualStartAt = &start
	c.Status = models.StatusLive

	snap := Calculate(c, items, start.Add(time.Minute), loc)
	if snap.ActiveItem.Notes == "" || snap.NextItem.Notes == "" {
		t.Fatalf("expected backstage snapshot to contain notes")
	}
	pub := snap.PublicCopy()
	if pub.ActiveItem.Notes != "" || pub.NextItem.Notes != "" || pub.Items[0].Notes != "" || pub.Items[1].Notes != "" {
		t.Fatalf("expected PublicCopy to strip all technical notes")
	}
}
