package strata

import (
	"context"
	"errors"
)

var ErrProjection = errors.New("evidence unavailable to recipient")

// Projection fixes the archive space and most permissive recipient policy
// before any record or search result is returned.
type Projection struct {
	store   *Store
	space   string
	project bool
}

func (s *Store) PublicProjection(space string) Projection {
	return Projection{store: s, space: space}
}

func (s *Store) ProjectProjection(space string) Projection {
	return Projection{store: s, space: space, project: true}
}

// Check the entire source lineage, including corrections and earlier versions.
const visible = ` AND NOT EXISTS (
 SELECT 1 FROM events lineage
 WHERE lineage.space=e.space AND lineage.instance=e.instance AND lineage.epoch=e.epoch AND lineage.source_key=e.source_key
 AND coalesce(json_extract(CAST(lineage.body AS TEXT),'$.privacy_tier'),'') NOT IN ('public', ?)
 )`

func (p Projection) tier() string {
	if p.project {
		return "project"
	}
	return "public"
}

func (p Projection) Get(ctx context.Context, id string) (Record, error) {
	if p.store == nil || p.space == "" {
		return Record{}, ErrProjection
	}
	r, err := scan(p.store.db.QueryRowContext(ctx, "SELECT e.body,e.text FROM events e WHERE e.space=? AND e.id=?"+
		legacyEnvelope+activeEvent+visible, p.space, id, p.tier()))
	if err != nil {
		return Record{}, ErrProjection
	}
	return r, nil
}

func (p Projection) Search(ctx context.Context, query string) ([]Record, error) {
	if p.store == nil || p.space == "" {
		return nil, ErrProjection
	}
	rows, err := p.store.db.QueryContext(ctx, `SELECT e.body,e.text FROM search f JOIN events e ON e.space=f.space AND e.id=f.id
 WHERE search MATCH ? AND e.space=?`+legacyEnvelope+activeEvent+visible+" ORDER BY e.id LIMIT 100", query, p.space, p.tier())
	if err != nil {
		return nil, ErrProjection
	}
	defer rows.Close()
	var result []Record
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, ErrProjection
		}
		result = append(result, r)
	}
	if rows.Err() != nil {
		return nil, ErrProjection
	}
	return result, nil
}
