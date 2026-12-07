package strata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const unknownFailureDomain = "unverified"

// RegisterStorageTarget records the failure domain of a directory whose
// backing storage has been verified by the operator. Call this from trusted
// deployment setup. Use the same domain identifier for targets that can fail
// together. The canonical directory is the target identity, and its domain
// binding is immutable. Register the original directory as well as replicas.
func (s *Store) RegisterStorageTarget(ctx context.Context, root, failureDomain string) error {
	if root == "" || failureDomain == "" || strings.TrimSpace(failureDomain) != failureDomain || failureDomain == unknownFailureDomain {
		return errors.New("storage target and verified failure domain required")
	}
	root, err := canonicalPath(root)
	if err != nil {
		return err
	}
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("storage target must be a directory")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO storage_targets VALUES (?,?) ON CONFLICT(root) DO NOTHING`, root, failureDomain); err != nil {
		return err
	}
	var existing string
	if err := tx.QueryRowContext(ctx, "SELECT failure_domain FROM storage_targets WHERE root=?", root).Scan(&existing); err != nil {
		return err
	}
	if existing != failureDomain {
		return errors.New("storage target failure domain mismatch")
	}
	return tx.Commit()
}

func canonicalPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

// VerifyReplica checks a second file and records its proof. The last two
// parameters are retained for compatibility. Failure domains are resolved from
// the registered directories containing the original and replica files.
func (s *Store) VerifyReplica(ctx context.Context, id, path, _, _ string) error {
	if !hash.MatchString(id) || path == "" {
		return errors.New("valid digest and replica path required")
	}
	path, err := canonicalPath(path)
	if err != nil {
		return err
	}
	localInfo, err := s.verifyOriginal(id)
	if err != nil {
		return err
	}
	info, matches, err := verifyFile(path, id)
	if err != nil {
		return err
	}
	if os.SameFile(localInfo, info) {
		return errors.New("replica is the local original")
	}
	if !matches {
		return errors.New("replica checksum mismatch")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var receipt string
	if err := tx.QueryRowContext(ctx, "SELECT receipt FROM objects WHERE id=?", id).Scan(&receipt); err != nil {
		return err
	}
	if receipt != "local_durable" {
		return errors.New("local durable original required")
	}

	targetRoot := filepath.Dir(path)
	var localDomain, replicaDomain sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT failure_domain FROM storage_targets WHERE root=?),
		(SELECT failure_domain FROM storage_targets WHERE root=?)`, s.root, targetRoot).Scan(&localDomain, &replicaDomain); err != nil {
		return err
	}
	targetID, domain := "path:"+path, unknownFailureDomain
	var independentFrom sql.NullString
	if replicaDomain.Valid {
		targetID, domain = "root:"+targetRoot, replicaDomain.String
		if localDomain.Valid && localDomain.String != domain {
			independentFrom = sql.NullString{String: s.root, Valid: true}
		}
		// A fresh proof for a registered target supersedes a byte-only
		// proof previously recorded for this same path.
		if _, err := tx.ExecContext(ctx, "DELETE FROM replica_proofs WHERE object_id=? AND target_id=?", id, "path:"+path); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO replica_proofs(object_id,target_id,location,failure_domain,verified_at,independent_from)
		VALUES (?,?,?,?,?,?)
		ON CONFLICT(object_id,target_id) DO UPDATE SET location=excluded.location,
			failure_domain=excluded.failure_domain,verified_at=excluded.verified_at,
			independent_from=excluded.independent_from`,
		id, targetID, path, domain, time.Now().UTC().Format(time.RFC3339Nano), independentFrom)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type objectQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Read the receipt and its proofs in one SQLite snapshot.
func objectStatus(ctx context.Context, db objectQuerier, id, root string) (Blob, error) {
	b := Blob{ID: id, Checksum: id, Replicas: []Replica{}}
	rows, err := db.QueryContext(ctx, `
		SELECT o.receipt,p.location,p.failure_domain,p.verified_at,coalesce(p.independent_from=?,0)
		FROM objects o LEFT JOIN replica_proofs p ON p.object_id=o.id
		WHERE o.id=? ORDER BY p.target_id`, root, id)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	var independent bool
	for rows.Next() {
		var location, domain, verifiedAt sql.NullString
		var proofIndependent bool
		if err := rows.Scan(&b.Receipt, &location, &domain, &verifiedAt, &proofIndependent); err != nil {
			return b, err
		}
		if location.Valid {
			b.Replicas = append(b.Replicas, Replica{Location: location.String, FailureDomain: domain.String, VerifiedAt: verifiedAt.String})
			independent = independent || proofIndependent
		}
	}
	if err := rows.Err(); err != nil {
		return b, err
	}
	if b.Receipt == "" {
		return b, sql.ErrNoRows
	}
	if b.Receipt == "local_durable" && independent {
		b.Receipt = "independent_replica_verified"
	}
	return b, nil
}

func (s *Store) Status(ctx context.Context, id string) (Blob, error) {
	if !hash.MatchString(id) {
		return Blob{}, errors.New("invalid digest")
	}
	b, err := objectStatus(ctx, s.db, id, s.root)
	if err != nil {
		return b, err
	}
	if b.Receipt == "local_durable" || b.Receipt == "independent_replica_verified" {
		_, err = s.verifyOriginal(id)
	}
	return b, err
}

func (s *Store) verifyOriginal(id string) (os.FileInfo, error) {
	info, matches, err := verifyFile(filepath.Join(s.root, id[7:]), id)
	if err != nil {
		return nil, fmt.Errorf("original unavailable: %w", err)
	}
	if !matches {
		return nil, errors.New("original corrupt")
	}
	return info, nil
}

// Stat and hash the same open file so a path replacement cannot substitute
// another inode between the identity and content checks.
func verifyFile(path, id string) (os.FileInfo, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("storage object must be a regular file")
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return nil, false, err
	}
	return info, fmt.Sprintf("sha256:%x", digest.Sum(nil)) == id, nil
}
