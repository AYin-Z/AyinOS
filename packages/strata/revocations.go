package strata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type RevocationStage string

const (
	RevocationBlockedRead        RevocationStage = "blocked_read"
	RevocationOnlinePurged       RevocationStage = "online_purged"
	RevocationKeyOrMediaDisposed RevocationStage = "key_or_media_disposed"
	RevocationBackupExpired      RevocationStage = "backup_expired"
)

type RevocationRecord struct {
	WatermarkSeq   int64
	SpaceID        string
	TargetEventID  string
	SourceInstance string
	SourceKey      string
	Stage          RevocationStage
	Reason         string
	CreatedAt      time.Time
}

const notRevoked = ` AND NOT EXISTS (
	SELECT 1 FROM revocations r WHERE r.space=e.space AND r.target_event_id=e.id
)`

func stageOrder(stage RevocationStage) int {
	return slices.Index([]RevocationStage{
		RevocationBlockedRead, RevocationOnlinePurged, RevocationKeyOrMediaDisposed, RevocationBackupExpired,
	}, stage)
}

func validRevocationTarget(space, eventID, reason string) bool {
	return strings.TrimSpace(space) != "" && uuid7.MatchString(eventID) && strings.TrimSpace(reason) != ""
}

// Revoke permanently blocks reads of an event in its space. Repeating the
// request returns the existing sequence and preserves the original receipt.
// A tombstone may be recorded before the event is present in this archive.
func (s *Store) Revoke(ctx context.Context, space, eventID, reason string) (int64, error) {
	if !validRevocationTarget(space, eventID, reason) {
		return 0, errors.New("invalid revocation target or reason")
	}
	lock, err := s.deliveryLock(ctx, true)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var seq int64
	err = tx.QueryRowContext(ctx, `SELECT watermark_seq FROM revocations WHERE space=? AND target_event_id=?`, space, eventID).Scan(&seq)
	if err == nil {
		return seq, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var instance, key string
	err = tx.QueryRowContext(ctx, `SELECT instance,source_key FROM events WHERE space=? AND id=?`, space, eventID).Scan(&instance, &key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO revocations(space,target_event_id,source_instance,source_key,stage,reason,created_at)
		VALUES (?,?,?,?,?,?,?) RETURNING watermark_seq`, space, eventID, instance, key, RevocationBlockedRead,
		reason, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&seq)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return seq, nil
}

// AdvanceRevocationStage records the next verified disposition stage. A retry
// of the current stage is harmless. Callers supply evidence for the transition.
func (s *Store) AdvanceRevocationStage(ctx context.Context, seq int64, stage RevocationStage) error {
	if seq <= 0 || stageOrder(stage) < 0 {
		return errors.New("invalid revocation sequence or stage")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current RevocationStage
	if err := tx.QueryRowContext(ctx, `SELECT stage FROM revocations WHERE watermark_seq=?`, seq).Scan(&current); err != nil {
		return err
	}
	if current == stage {
		return nil
	}
	if stageOrder(stage) != stageOrder(current)+1 {
		return errors.New("revocation stage must advance one step")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE revocations SET stage=? WHERE watermark_seq=?`, stage, seq); err != nil {
		return err
	}
	return tx.Commit()
}

const latestWatermarkSQL = `SELECT coalesce(max(watermark_seq),0) FROM revocations`

// LatestWatermark returns the highest issued tombstone sequence, or zero for an
// empty archive. Changes to disposition stages preserve the sequence.
func (s *Store) LatestWatermark(ctx context.Context) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, latestWatermarkSQL).Scan(&seq)
	return seq, err
}

const revocationColumns = `watermark_seq,space,target_event_id,source_instance,source_key,stage,reason,created_at`

func scanRevocation(row interface{ Scan(...any) error }) (RevocationRecord, error) {
	var r RevocationRecord
	var createdAt string
	if err := row.Scan(&r.WatermarkSeq, &r.SpaceID, &r.TargetEventID, &r.SourceInstance, &r.SourceKey,
		&r.Stage, &r.Reason, &createdAt); err != nil {
		return r, err
	}
	var err error
	r.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
	return r, err
}

// RevocationsSince returns the current stage of tombstones with sequence greater
// than after. Use zero to export all stages as well as all read blocks.
func (s *Store) RevocationsSince(ctx context.Context, after int64) ([]RevocationRecord, error) {
	if after < 0 {
		return nil, errors.New("invalid revocation watermark")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+revocationColumns+` FROM revocations WHERE watermark_seq>? ORDER BY watermark_seq`, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []RevocationRecord
	for rows.Next() {
		r, err := scanRevocation(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

// ReplayRevocations applies ordered tombstones for this archive in one
// transaction. A restore coordinator must verify the feed's authority and
// freshness and apply it through the required watermark before serving reads.
func (s *Store) ReplayRevocations(ctx context.Context, records []RevocationRecord) error {
	lock, err := s.deliveryLock(ctx, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var latest, previous int64
	if err := tx.QueryRowContext(ctx, latestWatermarkSQL).Scan(&latest); err != nil {
		return err
	}
	for _, r := range records {
		if r.WatermarkSeq <= previous || stageOrder(r.Stage) < 0 ||
			!validRevocationTarget(r.SpaceID, r.TargetEventID, r.Reason) || r.CreatedAt.IsZero() ||
			!validTime(r.CreatedAt.UTC().Format(time.RFC3339Nano)) {
			return fmt.Errorf("invalid revocation replay record at sequence %d", r.WatermarkSeq)
		}
		previous = r.WatermarkSeq
		if r.WatermarkSeq <= latest {
			if err := reconcileRevocation(ctx, tx, r); err != nil {
				return err
			}
			continue
		}
		if r.WatermarkSeq-latest != 1 {
			return fmt.Errorf("revocation replay gap after sequence %d", latest)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO revocations(`+revocationColumns+`) VALUES (?,?,?,?,?,?,?,?)`,
			r.WatermarkSeq, r.SpaceID, r.TargetEventID, r.SourceInstance, r.SourceKey, r.Stage, r.Reason,
			r.CreatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		latest = r.WatermarkSeq
	}
	return tx.Commit()
}

func reconcileRevocation(ctx context.Context, tx *sql.Tx, r RevocationRecord) error {
	current, err := scanRevocation(tx.QueryRowContext(ctx, `SELECT `+revocationColumns+` FROM revocations WHERE watermark_seq=?`, r.WatermarkSeq))
	if err != nil {
		return err
	}
	if current.SpaceID != r.SpaceID || current.TargetEventID != r.TargetEventID || current.SourceInstance != r.SourceInstance ||
		current.SourceKey != r.SourceKey || current.Reason != r.Reason || !current.CreatedAt.Equal(r.CreatedAt) {
		return fmt.Errorf("revocation replay conflicts at sequence %d", r.WatermarkSeq)
	}
	if stageOrder(r.Stage) <= stageOrder(current.Stage) {
		return nil
	}
	_, err = tx.ExecContext(ctx, `UPDATE revocations SET stage=? WHERE watermark_seq=?`, r.Stage, r.WatermarkSeq)
	return err
}
