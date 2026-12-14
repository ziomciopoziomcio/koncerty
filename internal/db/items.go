package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"koncerty/internal/models"
)

const itemColumns = `id, concert_id, position, item_type, performer_name, piece_title,
	accompanist, planned_duration_minutes, status, actual_start_at, actual_end_at, notes`

func (s *Store) scanItem(row interface{ Scan(dest ...any) error }) (*models.ProgramItem, error) {
	var it models.ProgramItem
	var actualStart, actualEnd sql.NullString
	err := row.Scan(
		&it.ID,
		&it.ConcertID,
		&it.Position,
		&it.ItemType,
		&it.PerformerName,
		&it.PieceTitle,
		&it.Accompanist,
		&it.PlannedDurationMinutes,
		&it.Status,
		&actualStart,
		&actualEnd,
		&it.Notes,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	it.ActualStartAt, err = s.parseTimePtr(actualStart)
	if err != nil {
		return nil, fmt.Errorf("parse item actual_start_at: %w", err)
	}
	it.ActualEndAt, err = s.parseTimePtr(actualEnd)
	if err != nil {
		return nil, fmt.Errorf("parse item actual_end_at: %w", err)
	}
	return &it, nil
}

// ListProgramItems returns all items for a concert ordered by position ASC, id ASC.
func (s *Store) ListProgramItems(ctx context.Context, concertID int64) ([]models.ProgramItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+itemColumns+`
		FROM program_items
		WHERE concert_id = ?
		ORDER BY position ASC, id ASC`, concertID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []models.ProgramItem
	for rows.Next() {
		it, err := s.scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *it)
	}
	return items, rows.Err()
}

// CreateProgramItem appends a program item at the next available position.
func (s *Store) CreateProgramItem(ctx context.Context, item *models.ProgramItem) (*models.ProgramItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxPos sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(position) FROM program_items WHERE concert_id = ?`, item.ConcertID).Scan(&maxPos); err != nil {
		return nil, err
	}
	pos := 1
	if maxPos.Valid {
		pos = int(maxPos.Int64) + 1
	}
	if item.ItemType == "" {
		item.ItemType = models.ItemTypePerformance
	}
	if item.PlannedDurationMinutes <= 0 {
		item.PlannedDurationMinutes = 5
	}
	if item.Status == "" {
		item.Status = models.ItemPending
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO program_items (
			concert_id, position, item_type, performer_name, piece_title,
			accompanist, planned_duration_minutes, status, notes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ConcertID, pos, string(item.ItemType), item.PerformerName, item.PieceTitle,
		item.Accompanist, item.PlannedDurationMinutes, string(item.Status), item.Notes,
	)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+itemColumns+` FROM program_items WHERE id = ?`, id)
	return s.scanItem(row)
}

// BulkCreateProgramItems inserts multiple program items sequentially inside a transaction.
func (s *Store) BulkCreateProgramItems(ctx context.Context, concertID int64, items []models.ProgramItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var maxPos sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(position) FROM program_items WHERE concert_id = ?`, concertID).Scan(&maxPos); err != nil {
		return err
	}
	pos := 1
	if maxPos.Valid {
		pos = int(maxPos.Int64) + 1
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO program_items (
			concert_id, position, item_type, performer_name, piece_title,
			accompanist, planned_duration_minutes, status, notes
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'PENDING', ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range items {
		itemType := it.ItemType
		if itemType == "" {
			itemType = models.ItemTypePerformance
		}
		dur := it.PlannedDurationMinutes
		if dur <= 0 {
			dur = 5
		}
		if _, err := stmt.ExecContext(ctx, concertID, pos, string(itemType), it.PerformerName, it.PieceTitle, it.Accompanist, dur, it.Notes); err != nil {
			return err
		}
		pos++
	}
	return tx.Commit()
}

// UpdateProgramItem updates editable fields of an existing program item.
func (s *Store) UpdateProgramItem(ctx context.Context, item *models.ProgramItem) error {
	if item.PlannedDurationMinutes <= 0 {
		item.PlannedDurationMinutes = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE program_items
		SET item_type = ?, performer_name = ?, piece_title = ?, accompanist = ?,
		    planned_duration_minutes = ?, notes = ?
		WHERE id = ? AND concert_id = ?`,
		string(item.ItemType), item.PerformerName, item.PieceTitle, item.Accompanist,
		item.PlannedDurationMinutes, item.Notes, item.ID, item.ConcertID,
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

// DeleteProgramItem deletes a program item and normalizes remaining positions.
func (s *Store) DeleteProgramItem(ctx context.Context, concertID, itemID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `DELETE FROM program_items WHERE id = ? AND concert_id = ?`, itemID, concertID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}

	if err := resequenceTx(ctx, tx, concertID); err != nil {
		return err
	}
	return tx.Commit()
}

// MoveProgramItem swaps an item's position up (-1) or down (+1).
func (s *Store) MoveProgramItem(ctx context.Context, concertID, itemID int64, direction int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM program_items WHERE concert_id = ? ORDER BY position ASC, id ASC`, concertID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()

	idx := -1
	for i, id := range ids {
		if id == itemID {
			idx = i
			break
		}
	}
	if idx == -1 {
		return ErrNotFound
	}
	target := idx + direction
	if target < 0 || target >= len(ids) {
		return tx.Commit()
	}
	ids[idx], ids[target] = ids[target], ids[idx]

	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE program_items SET position = ? WHERE id = ?`, i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReorderProgramItems sets item positions according to the provided ordered IDs slice.
func (s *Store) ReorderProgramItems(ctx context.Context, concertID int64, orderedIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for i, id := range orderedIDs {
		if _, err := tx.ExecContext(ctx, `
			UPDATE program_items SET position = ? WHERE id = ? AND concert_id = ?`,
			i+1, id, concertID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func resequenceTx(ctx context.Context, tx *sql.Tx, concertID int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM program_items WHERE concert_id = ? ORDER BY position ASC, id ASC`, concertID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()

	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE program_items SET position = ? WHERE id = ?`, i+1, id); err != nil {
			return err
		}
	}
	return nil
}

// StartConcert transitions an UPCOMING concert to LIVE and starts the first PENDING item if present.
func (s *Store) StartConcert(ctx context.Context, concertID int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := s.formatTime(now)
	res, err := tx.ExecContext(ctx, `
		UPDATE concerts
		SET status = 'LIVE', actual_start_at = COALESCE(actual_start_at, ?)
		WHERE id = ? AND status IN ('UPCOMING', 'PAUSED')`, nowStr, concertID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		// Check if concert exists or is already LIVE
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM concerts WHERE id = ?`, concertID).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		return tx.Commit()
	}

	// Start first PENDING item only if there is no ACTIVE item yet
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM program_items WHERE concert_id = ? AND status = 'ACTIVE'`, concertID).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount == 0 {
		var firstID int64
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM program_items
			WHERE concert_id = ? AND status = 'PENDING'
			ORDER BY position ASC, id ASC LIMIT 1`, concertID).Scan(&firstID)
		if err == nil {
			if _, err := tx.ExecContext(ctx, `
				UPDATE program_items SET status = 'ACTIVE', actual_start_at = ? WHERE id = ?`,
				nowStr, firstID); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return tx.Commit()
}

// NextItem marks the currently ACTIVE item DONE (if any) and starts the next PENDING item.
// If startNext is false, it only completes the active item and leaves the stage in standby.
func (s *Store) NextItem(ctx context.Context, concertID int64, now time.Time, startNext bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := s.formatTime(now)

	// Ensure concert is LIVE when progressing
	if _, err := tx.ExecContext(ctx, `
		UPDATE concerts
		SET status = 'LIVE', actual_start_at = COALESCE(actual_start_at, ?)
		WHERE id = ? AND status IN ('UPCOMING', 'PAUSED')`, nowStr, concertID); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'DONE', actual_end_at = ?
		WHERE concert_id = ? AND status = 'ACTIVE'`, nowStr, concertID); err != nil {
		return err
	}

	if startNext {
		var nextID int64
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM program_items
			WHERE concert_id = ? AND status = 'PENDING'
			ORDER BY position ASC, id ASC LIMIT 1`, concertID).Scan(&nextID)
		if err == nil {
			if _, err := tx.ExecContext(ctx, `
				UPDATE program_items SET status = 'ACTIVE', actual_start_at = ? WHERE id = ?`,
				nowStr, nextID); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	return tx.Commit()
}

// SkipItem marks a specific item (or if itemID == 0, the next PENDING item, or ACTIVE if none pending) as SKIPPED.
func (s *Store) SkipItem(ctx context.Context, concertID, itemID int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	targetID := itemID
	if targetID == 0 {
		err := tx.QueryRowContext(ctx, `
			SELECT id FROM program_items
			WHERE concert_id = ? AND status = 'PENDING'
			ORDER BY position ASC, id ASC LIMIT 1`, concertID).Scan(&targetID)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `
				SELECT id FROM program_items
				WHERE concert_id = ? AND status = 'ACTIVE'
				ORDER BY position ASC, id ASC LIMIT 1`, concertID).Scan(&targetID)
		}
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
	}

	nowStr := s.formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'SKIPPED', actual_end_at = COALESCE(actual_end_at, ?)
		WHERE id = ? AND concert_id = ?`, nowStr, targetID, concertID); err != nil {
		return err
	}
	return tx.Commit()
}

// TogglePause toggles concert status between LIVE and PAUSED.
func (s *Store) TogglePause(ctx context.Context, concertID int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE concerts
		SET status = CASE status
			WHEN 'LIVE' THEN 'PAUSED'
			WHEN 'PAUSED' THEN 'LIVE'
			ELSE status
		END
		WHERE id = ?`, concertID)
	return err
}

// FinishConcert marks any active item DONE and sets the concert status to FINISHED.
func (s *Store) FinishConcert(ctx context.Context, concertID int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := s.formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'DONE', actual_end_at = ?
		WHERE concert_id = ? AND status = 'ACTIVE'`, nowStr, concertID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE concerts SET status = 'FINISHED' WHERE id = ?`, concertID); err != nil {
		return err
	}
	return tx.Commit()
}

// ActivateSpecificItem marks any current ACTIVE item as DONE and starts the specified PENDING item.
func (s *Store) ActivateSpecificItem(ctx context.Context, concertID, itemID int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := s.formatTime(now)
	if _, err := tx.ExecContext(ctx, `
		UPDATE concerts
		SET status = 'LIVE', actual_start_at = COALESCE(actual_start_at, ?)
		WHERE id = ? AND status IN ('UPCOMING', 'PAUSED')`, nowStr, concertID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'DONE', actual_end_at = ?
		WHERE concert_id = ? AND status = 'ACTIVE'`, nowStr, concertID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE program_items
		SET status = 'ACTIVE', actual_start_at = ?
		WHERE id = ? AND concert_id = ?`, nowStr, itemID, concertID); err != nil {
		return err
	}
	return tx.Commit()
}
