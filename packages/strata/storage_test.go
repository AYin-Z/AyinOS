package strata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestConcurrentFirstOpen(t *testing.T) {
	dir := t.TempDir()
	path, root := filepath.Join(dir, "archive"), filepath.Join(dir, "objects")
	type result struct {
		domain string
		store  *Store
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, domain := range []string{"user", "system"} {
		go func() {
			<-start
			s, err := Open(path, root, domain)
			results <- result{domain, s, err}
		}()
	}
	close(start)
	var winner string
	for range 2 {
		r := <-results
		if r.err == nil {
			defer r.store.Close()
			if winner != "" {
				t.Fatal("both domains opened the same database")
			}
			winner = r.domain
		} else if !errors.Is(r.err, ErrDomainMismatch) {
			t.Fatalf("%s: %v", r.domain, r.err)
		}
	}
	if winner == "" {
		t.Fatal("neither domain opened the database")
	}
	reopened := openTestStore(t, path, root, winner)
	var rows int
	if err := reopened.db.QueryRow("SELECT count(*) FROM archive_domain WHERE id=1").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("domain binding rows: %d, %v", rows, err)
	}
}

func TestOpenRejectsMixedLegacyDomains(t *testing.T) {
	dir := t.TempDir()
	path, root := filepath.Join(dir, "archive"), filepath.Join(dir, "objects")
	db, err := sql.Open("sqlite", path)
	checkStorage(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE metadata(domain TEXT NOT NULL);
		INSERT INTO metadata VALUES ('user'),('system');`)
	checkStorage(t, err)
	for _, domain := range []string{"user", "system"} {
		s, err := Open(path, root, domain)
		if s != nil {
			_ = s.Close()
		}
		if !errors.Is(err, ErrDomainMismatch) {
			t.Fatalf("mixed legacy domains opened as %s: %v", domain, err)
		}
	}
	var rows int
	checkStorage(t, db.QueryRow("SELECT count(*) FROM metadata").Scan(&rows))
	if rows != 2 {
		t.Fatalf("rejected migration modified the legacy domains: %d", rows)
	}
}

func TestLegacyReplicaMigration(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path, root := filepath.Join(dir, "archive"), filepath.Join(dir, "objects")
	db, err := sql.Open("sqlite", path)
	checkStorage(t, err)
	defer db.Close()
	data := []byte("legacy original")
	id := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	checkStorage(t, os.Mkdir(root, 0700))
	checkStorage(t, os.WriteFile(filepath.Join(root, id[7:]), data, 0600))
	_, err = db.Exec(`CREATE TABLE metadata(domain TEXT NOT NULL);
		INSERT INTO metadata VALUES ('user'),('user');
		CREATE TABLE objects(id TEXT PRIMARY KEY,receipt TEXT NOT NULL,replicas BLOB NOT NULL);
		INSERT INTO objects VALUES (?,?,?)`, id, "independent_replica_verified",
		[]byte(`[{"location_ref":"legacy/copy","failure_domain":"claimed","verified_at":"2026-01-01T00:00:00Z"}]`))
	checkStorage(t, err)

	for range 2 {
		s := openTestStore(t, path, root, "user")
		b, err := s.Status(ctx, id)
		checkStorage(t, err)
		want := Replica{Location: "legacy/copy", FailureDomain: unknownFailureDomain, VerifiedAt: "2026-01-01T00:00:00Z"}
		if b.Receipt != "local_durable" || len(b.Replicas) != 1 || b.Replicas[0] != want {
			t.Fatalf("legacy receipt migration: %+v", b)
		}
	}
}

func TestRegisteredReplicaFailureDomains(t *testing.T) {
	ctx := t.Context()
	s, id, data := replicaFixture(t)
	same := replicaFile(t, t.TempDir(), data)
	remote := replicaFile(t, t.TempDir(), data)
	checkStorage(t, s.RegisterStorageTarget(ctx, filepath.Dir(same), "local"))
	checkStorage(t, s.RegisterStorageTarget(ctx, filepath.Dir(remote), "remote"))

	// A registered destination alone is insufficient, and registering the
	// original later does not upgrade an earlier proof.
	checkStorage(t, s.VerifyReplica(ctx, id, remote, "made-up-source", "made-up-destination"))
	assertReplicaStatus(t, s, id, "local_durable", 1)
	checkStorage(t, s.RegisterStorageTarget(ctx, s.root, "local"))
	checkStorage(t, s.VerifyReplica(ctx, id, same, "claimed-source", "claimed-independent"))
	b := assertReplicaStatus(t, s, id, "local_durable", 2)
	for _, replica := range b.Replicas {
		if replica.Location == same && replica.FailureDomain != "local" {
			t.Fatalf("same-target proof used caller's domain: %+v", replica)
		}
	}

	// The registrations here are synthetic operator attestations.
	checkStorage(t, s.VerifyReplica(ctx, id, remote, "ignored", "ignored"))
	assertReplicaStatus(t, s, id, "independent_replica_verified", 2)
	alternate := filepath.Join(filepath.Dir(remote), "another-copy")
	checkStorage(t, os.WriteFile(alternate, data, 0600))
	checkStorage(t, s.VerifyReplica(ctx, id, alternate, "", ""))
	assertReplicaStatus(t, s, id, "independent_replica_verified", 2)
}

func TestConcurrentReplicaProofs(t *testing.T) {
	ctx := t.Context()
	s, id, data := replicaFixture(t)
	other := openTestStore(t, filepath.Join(filepath.Dir(s.root), "archive"), s.root, "user")
	first, second := replicaFile(t, t.TempDir(), data), replicaFile(t, t.TempDir(), data)
	checkStorage(t, s.RegisterStorageTarget(ctx, s.root, "local"))
	checkStorage(t, s.RegisterStorageTarget(ctx, filepath.Dir(first), "local"))
	checkStorage(t, other.RegisterStorageTarget(ctx, filepath.Dir(second), "remote"))

	start := make(chan struct{})
	results := make(chan error, 2)
	for store, path := range map[*Store]string{s: first, other: second} {
		go func() {
			<-start
			results <- store.VerifyReplica(ctx, id, path, "", "")
		}()
	}
	close(start)
	for range 2 {
		checkStorage(t, <-results)
	}
	b := assertReplicaStatus(t, other, id, "independent_replica_verified", 2)
	locations := map[string]bool{b.Replicas[0].Location: true, b.Replicas[1].Location: true}
	if !locations[first] || !locations[second] {
		t.Fatalf("proofs lost: %+v", b.Replicas)
	}
}

func openTestStore(t *testing.T, path, root, domain string) *Store {
	t.Helper()
	s, err := Open(path, root, domain)
	checkStorage(t, err)
	t.Cleanup(func() { checkStorage(t, s.Close()) })
	return s
}

func replicaFixture(t *testing.T) (*Store, string, []byte) {
	t.Helper()
	dir := t.TempDir()
	s := openTestStore(t, filepath.Join(dir, "archive"), filepath.Join(dir, "objects"), "user")
	data := []byte("replica fixture")
	id := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	checkStorage(t, s.PutOriginal(t.Context(), id, data))
	return s, id, data
}

func replicaFile(t *testing.T, dir string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, "replica")
	checkStorage(t, os.WriteFile(path, data, 0600))
	return path
}

func assertReplicaStatus(t *testing.T, s *Store, id, receipt string, proofCount int) Blob {
	t.Helper()
	b, err := s.Status(context.Background(), id)
	if err != nil || b.Receipt != receipt || len(b.Replicas) != proofCount {
		t.Fatalf("want receipt %s with %d proofs, got %+v: %v", receipt, proofCount, b, err)
	}
	return b
}

func checkStorage(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
