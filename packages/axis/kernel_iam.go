package axis

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type EgressRank int

const (
	T2Shareable EgressRank = iota
	T1OwnerCloud
	T0TrustedAPI
	T0LocalOnly
)

func (r EgressRank) valid() bool { return r >= T2Shareable && r <= T0LocalOnly }

var ErrAccessDenied = errors.New("space access denied")

type Space struct {
	ID, Kind      string
	MaxEgressRank EgressRank
	InheritParent bool
}

type SpaceEdge struct {
	ParentSpaceID, ChildSpaceID, Kind string
	MaxEgressRank                     EgressRank
}

type GrantKey struct{ PrincipalID, SpaceID, Role string }

type SpaceGrant struct {
	GrantKey
	MaxEgressRank EgressRank
}

type AccessDecision struct {
	Allowed    bool
	GrantEpoch int64
}

func (k *Kernel) CreateSpace(ctx context.Context, s Space) error {
	if s.Kind == "eval" && k.profile != ProfileEval {
		return ErrAccessDenied
	}
	mode := "strict"
	if s.InheritParent {
		mode = "inherit_parent"
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO spaces(id,kind,max_egress_rank,isolation_mode,created_at) VALUES(?,?,?,?,?)`, s.ID, s.Kind, s.MaxEgressRank, mode, k.timestamp())
		return err
	})
}

// LinkSpaces rejects cycles and paths over four edges, including paths through
// ancestors of the parent and descendants of the child.
func (k *Kernel) LinkSpaces(ctx context.Context, e SpaceEdge) error {
	return k.submit(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO space_edges VALUES(?,?,?,?)`, e.ParentSpaceID, e.ChildSpaceID, e.Kind, e.MaxEgressRank)
		if err != nil {
			return err
		}
		var tooDeep bool
		err = tx.QueryRowContext(ctx, `WITH RECURSIVE paths(id,depth) AS (
		 SELECT child_space_id,1 FROM space_edges UNION
		 SELECT child_space_id,depth+1 FROM paths JOIN space_edges ON parent_space_id=id WHERE depth<5)
		 SELECT EXISTS(SELECT 1 FROM paths WHERE depth=5)`).Scan(&tooDeep)
		if err != nil {
			return err
		}
		if tooDeep {
			return ErrTransition
		}
		return nil
	})
}

func (k *Kernel) GrantSpace(ctx context.Context, g SpaceGrant) error {
	if g.SpaceID == "system:legacy" {
		return ErrAccessDenied
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		return changed(tx.ExecContext(ctx, `INSERT INTO space_grants(principal_id,space_id,role,max_egress_rank,grant_epoch)
		 VALUES(?,?,?,?,(SELECT grant_epoch FROM iam_meta WHERE singleton=1))
		 ON CONFLICT(principal_id,space_id,role) DO UPDATE SET revoked_at=NULL,
		 grant_epoch=excluded.grant_epoch,max_egress_rank=excluded.max_egress_rank WHERE space_grants.revoked_at IS NOT NULL`,
			g.PrincipalID, g.SpaceID, g.Role, g.MaxEgressRank))
	})
}

func (k *Kernel) RevokeGrant(ctx context.Context, key GrantKey) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	// The delivery lock serializes revocations and blocks mount admission and
	// byte delivery. Leave the single SQLite writer available for lease recovery.
	if k.fence != nil {
		var next int64
		err := k.submit(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT grant_epoch+1 FROM iam_meta WHERE singleton=1
			 AND EXISTS(SELECT 1 FROM space_grants WHERE principal_id=? AND space_id=? AND role=? AND revoked_at IS NULL)`,
				key.PrincipalID, key.SpaceID, key.Role).Scan(&next)
		})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTransition
		}
		if err != nil {
			return err
		}
		if err := k.fence.BeforeRevoke(ctx, key, next); err != nil {
			return err
		}
	}
	return k.submit(ctx, func(tx *sql.Tx) error {
		var epoch int64
		err := tx.QueryRowContext(ctx, `UPDATE iam_meta SET grant_epoch=grant_epoch+1 WHERE singleton=1 RETURNING grant_epoch`).Scan(&epoch)
		if err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `UPDATE space_grants SET grant_epoch=?,revoked_at=?
		 WHERE principal_id=? AND space_id=? AND role=? AND revoked_at IS NULL`, epoch, k.timestamp(), key.PrincipalID, key.SpaceID, key.Role))
	})
}

func (k *Kernel) EvaluateSpaceACL(ctx context.Context, key GrantKey, rank EgressRank) (AccessDecision, error) {
	var decision AccessDecision
	err := k.submit(ctx, func(tx *sql.Tx) error {
		var err error
		decision, err = evaluateGrant(ctx, tx, key, rank)
		return err
	})
	if err != nil {
		return AccessDecision{}, err
	}
	return decision, nil
}

// Each hop intersects both space ceilings, the edge ceiling and the grant.
// Evaluating at the requested rank lets UNION deduplicate equivalent paths.
func evaluateGrant(ctx context.Context, tx *sql.Tx, key GrantKey, rank EgressRank) (AccessDecision, error) {
	var d AccessDecision
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE visible(id) AS (
	 SELECT g.space_id FROM space_grants g JOIN spaces s ON s.id=g.space_id
	 WHERE g.principal_id=?1 AND g.role=?2 AND g.revoked_at IS NULL
	 AND ?3 BETWEEN 0 AND min(g.max_egress_rank,s.max_egress_rank)
	 UNION
	 SELECT s.id FROM visible v JOIN space_edges e ON e.parent_space_id=v.id JOIN spaces s ON s.id=e.child_space_id
	 WHERE s.isolation_mode='inherit_parent' AND ?3<=min(s.max_egress_rank,e.max_egress_rank)
	 AND (e.edge_kind='subspace_of' OR ?2 IN ('read_summary','read_full')))
	 SELECT EXISTS(SELECT 1 FROM visible WHERE id=?4),grant_epoch FROM iam_meta WHERE singleton=1`,
		key.PrincipalID, key.Role, rank, key.SpaceID).Scan(&d.Allowed, &d.GrantEpoch)
	return d, err
}

func requireGrant(ctx context.Context, tx *sql.Tx, key GrantKey, rank EgressRank) error {
	d, err := evaluateGrant(ctx, tx, key, rank)
	if err != nil {
		return err
	}
	if !d.Allowed {
		return ErrAccessDenied
	}
	return nil
}

// WithGrantEpoch keeps authority stable during bounded delivery. The SQLite
// writer only reads the epoch and completes its transaction before the visit.
func (k *Kernel) WithGrantEpoch(ctx context.Context, visit func(int64) error) error {
	if !k.delivery.TryRLock() {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for !k.delivery.TryRLock() {
			select {
			case <-wait.Done():
				return wait.Err()
			case <-tick.C:
			}
		}
	}
	defer k.delivery.RUnlock()
	var epoch int64
	err := k.submit(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT grant_epoch FROM iam_meta WHERE singleton=1").Scan(&epoch)
	})
	if err != nil {
		return err
	}
	return visit(epoch)
}
