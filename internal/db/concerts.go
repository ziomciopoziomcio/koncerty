package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"koncerty/internal/models"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("not found")

const concertColumns = `id, slug, title, subtitle, event_date, planned_start_time, status,
	actual_start_at, manual_offset_minutes, ticker_message, control_password_hash,
	control_pin, created_by, created_at`

func (s *Store) scanConcert(row interface{ Scan(dest ...any) error }) (*models.Concert, error) {
	var c models.Concert
	var actualStart sql.NullString
	var createdAt string
	err := row.Scan(
		&c.ID,
		&c.Slug,
		&c.Title,
		&c.Subtitle,
		&c.EventDate,
		&c.PlannedStartTime,
		&c.Status,
		&actualStart,
		&c.ManualOffsetMinutes,
		&c.TickerMessage,
		&c.ControlPasswordHash,
		&c.ControlPIN,
		&c.CreatedBy,
		&createdAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c.ActualStartAt, err = s.parseTimePtr(actualStart)
	if err != nil {
		return nil, fmt.Errorf("parse actual_start_at: %w", err)
	}
	c.CreatedAt, err = s.parseTime(createdAt)
	if err != nil {
		c.CreatedAt = time.Now().In(s.loc)
	}
	return &c, nil
}

// CreateConcert inserts a new concert and returns the persisted record.
func (s *Store) CreateConcert(ctx context.Context, c *models.Concert) (*models.Concert, error) {
	now := time.Now().In(s.loc)
	if c.Status == "" {
		c.Status = models.StatusUpcoming
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO concerts (
			slug, title, subtitle, event_date, planned_start_time, status,
			actual_start_at, manual_offset_minutes, ticker_message,
			control_password_hash, control_pin, created_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Slug, c.Title, c.Subtitle, c.EventDate, c.PlannedStartTime, string(c.Status),
		s.formatTimePtr(c.ActualStartAt), c.ManualOffsetMinutes, c.TickerMessage,
		c.ControlPasswordHash, c.ControlPIN, c.CreatedBy, s.formatTime(now),
	)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetConcertByID(ctx, id)
}

// GetConcertByID fetches a concert by primary key.
func (s *Store) GetConcertByID(ctx context.Context, id int64) (*models.Concert, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+concertColumns+` FROM concerts WHERE id = ?`, id)
	return s.scanConcert(row)
}

// GetConcertBySlug fetches a concert by its unique URL slug.
func (s *Store) GetConcertBySlug(ctx context.Context, slug string) (*models.Concert, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+concertColumns+` FROM concerts WHERE slug = ?`, slug)
	return s.scanConcert(row)
}

// ListConcerts returns all concerts ordered by event_date DESC, planned_start_time DESC.
func (s *Store) ListConcerts(ctx context.Context) ([]models.Concert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+concertColumns+` FROM concerts ORDER BY event_date DESC, planned_start_time DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Concert
	for rows.Next() {
		c, err := s.scanConcert(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *c)
	}
	return list, rows.Err()
}

// ListActiveOrTodayConcerts returns concerts that are currently LIVE/PAUSED or UPCOMING on today's Warsaw date.
func (s *Store) ListActiveOrTodayConcerts(ctx context.Context, todayDate string) ([]models.Concert, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+concertColumns+`
		FROM concerts
		WHERE status IN ('LIVE', 'PAUSED')
		   OR (status = 'UPCOMING' AND event_date = ?)
		ORDER BY
			CASE status WHEN 'LIVE' THEN 0 WHEN 'PAUSED' THEN 1 ELSE 2 END,
			event_date ASC, planned_start_time ASC`, todayDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []models.Concert
	for rows.Next() {
		c, err := s.scanConcert(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *c)
	}
	return list, rows.Err()
}

// UpdateConcertDetails updates metadata fields of a concert.
func (s *Store) UpdateConcertDetails(ctx context.Context, id int64, slug, title, subtitle, eventDate, plannedStartTime string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE concerts
		SET slug = ?, title = ?, subtitle = ?, event_date = ?, planned_start_time = ?
		WHERE id = ?`,
		slug, title, subtitle, eventDate, plannedStartTime, id,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateConcertControlPassword updates the bcrypt hash and optional human-readable PIN.
func (s *Store) UpdateConcertControlPassword(ctx context.Context, id int64, hash, pin string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE concerts SET control_password_hash = ?, control_pin = ? WHERE id = ?`,
		hash, pin, id,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteConcert removes a concert and its program items via ON DELETE CASCADE.
func (s *Store) DeleteConcert(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM concerts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AdjustManualOffset adds deltaMinutes to manual_offset_minutes.
func (s *Store) AdjustManualOffset(ctx context.Context, concertID int64, deltaMinutes int) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE concerts SET manual_offset_minutes = manual_offset_minutes + ? WHERE id = ?`,
		deltaMinutes, concertID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetManualOffset sets manual_offset_minutes to an exact value.
func (s *Store) SetManualOffset(ctx context.Context, concertID int64, offsetMinutes int) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE concerts SET manual_offset_minutes = ? WHERE id = ?`,
		offsetMinutes, concertID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateTickerMessage updates the live announcement banner for a concert.
func (s *Store) UpdateTickerMessage(ctx context.Context, concertID int64, msg string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE concerts SET ticker_message = ? WHERE id = ?`,
		msg, concertID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetConcertLiveState resets a concert back to UPCOMING and all items back to PENDING.
func (s *Store) ResetConcertLiveState(ctx context.Context, concertID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		UPDATE concerts
		SET status = 'UPCOMING', actual_start_at = NULL, manual_offset_minutes = 0
		WHERE id = ?`, concertID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'PENDING', actual_start_at = NULL, actual_end_at = NULL
		WHERE concert_id = ?`, concertID); err != nil {
		return err
	}
	return tx.Commit()
}
