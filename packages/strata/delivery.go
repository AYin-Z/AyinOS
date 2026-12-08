package strata

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// A separate inode coordinates independent archive handles, including restore
// writers in other processes. Closing the descriptor releases the fence.
func (s *Reader) deliveryLock(ctx context.Context, exclusive bool) (*os.File, error) {
	f, err := os.OpenFile(s.fencePath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(err, f.Close())
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), f.Close())
		case <-time.After(time.Millisecond):
		}
	}
}

type VersionRef struct {
	SpaceID   string `json:"space_id"`
	EventID   string `json:"event_id"`
	SourceKey string `json:"source_key"`
	Version   string `json:"version"`
}

// WithActiveVersions reuses the query's lineage and tombstone predicates.
// No database connection is retained during the bounded delivery callback.
func (s *Reader) WithActiveVersions(ctx context.Context, refs []VersionRef, clearance int, deliver func() error) error {
	if s.fencePath != "" {
		lock, err := s.deliveryLock(ctx, false)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	for _, r := range refs {
		var active bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events e LEFT JOIN event_meta m ON m.space=e.space AND m.id=e.id
   WHERE e.space=? AND e.id=? AND e.source_key=? AND e.version=? AND coalesce(m.egress_rank,3)<=?`+activeEvent+")", r.SpaceID, r.EventID, r.SourceKey, r.Version, clearance).Scan(&active)
		if err != nil {
			return err
		}
		if !active {
			return errors.New("inactive or unavailable event version")
		}
	}
	return deliver()
}
