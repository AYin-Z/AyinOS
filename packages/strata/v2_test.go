package strata

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func openV2TestStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, path+"-cas", "user")
	requireV2(t, err)
	t.Cleanup(func() { requireV2(t, s.Close()) })
	return s
}

func requireV2(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func v2Envelope(id int, key string) EnvelopeV2 {
	const stamp = "2026-01-01T00:00:00Z"
	return EnvelopeV2{
		SchemaVersion: "2.0", SpaceID: "owner:personal", EventID: fmt.Sprintf("018f0000-0000-7000-8000-%012x", id),
		EventType: "env.user.note", Source: Source{Instance: "fixture", Key: key, Version: "first"},
		OccurredAt: stamp, ReceivedAt: stamp, CommittedAt: stamp, Modality: "text", Blobs: []Blob{},
		AuthorityRank: 50,
	}
}

func TestPutV2ChunkLimitAndCAS(t *testing.T) {
	t.Parallel()
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "strata.db"))
	ctx := t.Context()
	e := v2Envelope(1, "large-text")
	chunk := strings.Repeat("界", MaxChunkRunes)
	for _, text := range []string{chunk + "界", "\x00" + chunk, "invalid\xff"} {
		if err := s.PutV2(ctx, e, text); err == nil {
			t.Fatal("accepted an invalid or oversized chunk")
		}
	}
	for _, rank := range []int{-1, 4} {
		invalid := e
		invalid.EgressRank = rank
		if err := s.PutV2(ctx, invalid, chunk); err == nil {
			t.Fatalf("accepted egress rank %d", rank)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO event_meta(space,id,egress_rank,authority_rank) VALUES (?,?,1.5,50)`, e.SpaceID, e.EventID); err == nil {
		t.Fatal("SQLite accepted fractional egress rank")
	}
	var events, metadata, indexed int
	requireV2(t, s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM events),(SELECT count(*) FROM event_meta),
		(SELECT count(*) FROM search)`).Scan(&events, &metadata, &indexed))
	if events != 0 || metadata != 0 || indexed != 0 {
		t.Fatalf("rejected write left rows behind: %d %d %d", events, metadata, indexed)
	}
	original := []byte(chunk + " remainder")
	blobID := fmt.Sprintf("sha256:%x", sha256.Sum256(original))
	requireV2(t, s.PutOriginal(ctx, blobID, original))
	object, err := s.Status(ctx, blobID)
	requireV2(t, err)
	e.Blobs = append(e.Blobs, object)
	requireV2(t, s.PutV2(ctx, e, chunk))
	requireV2(t, s.PutV2(ctx, e, chunk))
	if err := s.PutV2(ctx, e, "different chunk"); !errors.Is(err, ErrConflict) {
		t.Fatalf("immutable retry: %v", err)
	}
	records, err := s.QueryActive(ctx, QueryFilter{SpaceIDs: []string{e.SpaceID}, MaxEgressRank: EgressShareable, Limit: 2})
	requireV2(t, err)
	if len(records) != 1 || records[0].Envelope.Blobs[0].ID != blobID || records[0].Text != chunk {
		t.Fatal("stored chunk lost its CAS reference or text")
	}
}

func TestQueryActiveFiltersBeforeLimit(t *testing.T) {
	t.Parallel()
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "strata.db"))
	ctx := t.Context()
	old := v2Envelope(1, "corrected")
	withdrawn := v2Envelope(2, "withdrawn")
	private := v2Envelope(3, "local")
	private.EgressRank = EgressLocalOnly
	otherSpace := v2Envelope(4, "other")
	otherSpace.SpaceID = "project:other"
	correction := v2Envelope(5, old.Source.Key)
	correction.Source.Version, correction.CorrectsVersion = "second", old.Source.Version
	correction.AuthorityRank, correction.EgressRank = 100, EgressTrustedAPI
	live := v2Envelope(6, "live")
	live.EgressRank = EgressOwnerCloud
	for _, e := range []EnvelopeV2{old, withdrawn, private, otherSpace, correction, live} {
		requireV2(t, s.PutV2(ctx, e, "schedule"))
	}
	_, err := s.Revoke(ctx, withdrawn.SpaceID, withdrawn.EventID, "withdrawn fixture")
	requireV2(t, err)
	filter := QueryFilter{SpaceIDs: []string{old.SpaceID}, MaxEgressRank: EgressOwnerCloud, Query: "schedule", Limit: 1}
	assertActiveIDs(t, s, filter, live.EventID)
	filter.Limit, filter.MaxEgressRank = 20, EgressTrustedAPI
	assertActiveIDs(t, s, filter, correction.EventID, live.EventID)
	filter.MaxEgressRank = EgressLocalOnly
	assertActiveIDs(t, s, filter, private.EventID, correction.EventID, live.EventID)
	filter.SpaceIDs = append(filter.SpaceIDs, otherSpace.SpaceID)
	assertActiveIDs(t, s, filter, private.EventID, otherSpace.EventID, correction.EventID, live.EventID)
	_, err = s.Revoke(ctx, correction.SpaceID, correction.EventID, "withdraw correction")
	requireV2(t, err)
	filter.Query = ""
	assertActiveIDs(t, s, filter, private.EventID, otherSpace.EventID, live.EventID)
	filter.SpaceIDs = nil
	assertActiveIDs(t, s, filter)
}

func assertActiveIDs(t *testing.T, s *Store, filter QueryFilter, want ...string) {
	t.Helper()
	rows, err := s.QueryActive(t.Context(), filter)
	requireV2(t, err)
	var got []string
	for _, row := range rows {
		got = append(got, row.Envelope.EventID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("active IDs = %v, want %v", got, want)
	}
}

func TestQueryActiveLegacyFallbackAndMixedCorrection(t *testing.T) {
	t.Parallel()
	s := openV2TestStore(t, filepath.Join(t.TempDir(), "strata.db"))
	ctx := t.Context()
	correction := v2Envelope(2, "legacy")
	old := Envelope{
		"1.0", correction.SpaceID, v2Envelope(1, "").EventID, correction.EventType, correction.Source,
		correction.OccurredAt, correction.ReceivedAt, correction.CommittedAt, "public", "text", nil, []Blob{}, "",
	}
	requireV2(t, s.Put(ctx, old, "oldtext"))
	filter := QueryFilter{SpaceIDs: []string{old.SpaceID}, MaxEgressRank: EgressTrustedAPI, Limit: 1}
	assertActiveIDs(t, s, filter)
	filter.MaxEgressRank = EgressLocalOnly
	rows, err := s.QueryActive(ctx, filter)
	requireV2(t, err)
	if len(rows) != 1 || rows[0].Envelope.SchemaVersion != "1.0" || rows[0].Envelope.EgressRank != EgressLocalOnly ||
		rows[0].Envelope.AuthorityRank != LegacyAuthorityRank || rows[0].Envelope.MemoryLayer != "raw_event" {
		t.Fatalf("unexpected v1 fallback: %+v", rows)
	}
	correction.Source.Version, correction.CorrectsVersion = "second", old.Source.Version
	requireV2(t, s.PutV2(ctx, correction, "newtext"))
	assertActiveIDs(t, s, filter, correction.EventID)
	filter.Query = "oldtext"
	assertActiveIDs(t, s, filter)
	if _, err := s.Get(ctx, old.SpaceID, old.EventID); err != nil {
		t.Fatalf("legacy provenance unavailable: %v", err)
	}
	if _, err := s.PublicProjection(old.SpaceID).Get(ctx, old.EventID); !errors.Is(err, ErrProjection) {
		t.Fatalf("legacy projection exposed superseded content: %v", err)
	}
	_, err = s.Revoke(ctx, old.SpaceID, old.EventID, "withdraw legacy record")
	requireV2(t, err)
	if _, err := s.Get(ctx, old.SpaceID, old.EventID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("legacy Get exposed revoked content: %v", err)
	}
}

func TestReplayRevocationsRestoredSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := openV2TestStore(t, filepath.Join(dir, "source.db"))
	ctx := t.Context()
	old, live, late := v2Envelope(1, "withdraw"), v2Envelope(2, "keep"), v2Envelope(3, "late")
	requireV2(t, s.PutV2(ctx, old, "weather"))
	requireV2(t, s.PutV2(ctx, live, "weather"))
	restorePath := filepath.Join(dir, "restored.db")
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, restorePath)
	requireV2(t, err)
	seq, err := s.Revoke(ctx, old.SpaceID, old.EventID, "withdraw consent")
	requireV2(t, err)
	stale, err := s.RevocationsSince(ctx, 0)
	requireV2(t, err)
	if err := s.AdvanceRevocationStage(ctx, seq, RevocationBackupExpired); err == nil {
		t.Fatal("stage skipped without disposition")
	}
	for _, stage := range []RevocationStage{RevocationOnlinePurged, RevocationKeyOrMediaDisposed, RevocationBackupExpired} {
		requireV2(t, s.AdvanceRevocationStage(ctx, seq, stage))
		requireV2(t, s.AdvanceRevocationStage(ctx, seq, stage))
	}
	if err := s.AdvanceRevocationStage(ctx, seq, RevocationBlockedRead); err == nil {
		t.Fatal("stage moved backwards")
	}
	second, err := s.Revoke(ctx, late.SpaceID, late.EventID, "block before arrival")
	requireV2(t, err)
	records, err := s.RevocationsSince(ctx, 0)
	requireV2(t, err)
	if seq != 1 || second != 2 || len(records) != 2 || records[0].SourceInstance != old.Source.Instance || records[0].SourceKey != old.Source.Key {
		t.Fatalf("unexpected revocation sequence or provenance: %d %d %+v", seq, second, records)
	}
	restored := openV2TestStore(t, restorePath)
	filter := QueryFilter{SpaceIDs: []string{old.SpaceID}, MaxEgressRank: EgressLocalOnly, Query: "weather", Limit: 10}
	assertActiveIDs(t, restored, filter, old.EventID, live.EventID)
	gap := slices.Clone(records)
	gap[1].WatermarkSeq++
	if err := restored.ReplayRevocations(ctx, gap); err == nil {
		t.Fatal("accepted a gap in the revocation feed")
	}
	watermark, err := restored.LatestWatermark(ctx)
	requireV2(t, err)
	if watermark != 0 {
		t.Fatalf("failed replay partially committed watermark %d", watermark)
	}
	requireV2(t, restored.ReplayRevocations(ctx, records))
	requireV2(t, restored.ReplayRevocations(ctx, records))
	requireV2(t, restored.ReplayRevocations(ctx, stale))
	fork := slices.Clone(records)
	fork[0].Reason = "different receipt"
	if err := restored.ReplayRevocations(ctx, fork); err == nil {
		t.Fatal("accepted conflicting revocation history")
	}
	watermark, err = restored.LatestWatermark(ctx)
	requireV2(t, err)
	after, err := restored.RevocationsSince(ctx, 0)
	requireV2(t, err)
	if watermark != second || len(after) != 2 || after[0].Stage != RevocationBackupExpired {
		t.Fatalf("restored watermark or stage regressed: %d %+v", watermark, after)
	}
	requireV2(t, restored.PutV2(ctx, late, "weather"))
	// Neither the snapshot's withdrawn event nor the late arrival may reappear.
	assertActiveIDs(t, restored, filter, live.EventID)
	third, err := restored.Revoke(ctx, live.SpaceID, live.EventID, "withdraw after restore")
	requireV2(t, err)
	if third != second+1 {
		t.Fatalf("local sequence after replay = %d", third)
	}
	assertActiveIDs(t, restored, filter)
}

func TestConcurrentRevocationOfSameEvent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "strata.db")
	stores := []*Store{openV2TestStore(t, path), openV2TestStore(t, path)}
	e := v2Envelope(1, "shared")
	ctx := t.Context()
	requireV2(t, stores[0].PutV2(ctx, e, "schedule"))
	var workers sync.WaitGroup
	for _, s := range stores {
		workers.Go(func() {
			if seq, err := s.Revoke(ctx, e.SpaceID, e.EventID, "withdrawn"); err != nil || seq != 1 {
				t.Errorf("concurrent revocation = %d, %v", seq, err)
			}
		})
	}
	workers.Wait()
	assertActiveIDs(t, stores[1], QueryFilter{SpaceIDs: []string{e.SpaceID}, MaxEgressRank: EgressLocalOnly, Limit: 1})
}

func TestOpenDualIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user, system, err := OpenDual(dir)
	requireV2(t, err)
	t.Cleanup(func() { requireV2(t, errors.Join(user.Close(), system.Close())) })
	ctx := t.Context()
	e := v2Envelope(1, "shared-id")
	requireV2(t, user.PutV2(ctx, e, "user"))
	systemEvent := e
	systemEvent.EventType, systemEvent.SpaceID = "env.system.note", "system:fixture"
	requireV2(t, system.PutV2(ctx, systemEvent, "system"))
	assertActiveIDs(t, system, QueryFilter{SpaceIDs: []string{e.SpaceID}, Limit: 1})
	assertActiveIDs(t, user, QueryFilter{SpaceIDs: []string{systemEvent.SpaceID}, Limit: 1})
	for _, name := range []string{"strata-user.db", "strata-system.db"} {
		_, err := os.Stat(filepath.Join(dir, name))
		requireV2(t, err)
	}
	data := []byte("user CAS bytes")
	id := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	requireV2(t, user.PutOriginal(ctx, id, data))
	if _, err := system.Status(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("system archive saw user CAS record: %v", err)
	}
	if _, err := os.Stat(filepath.Join(system.root, id[7:])); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("system CAS saw user object: %v", err)
	}

	aliased := t.TempDir()
	requireV2(t, os.Mkdir(filepath.Join(aliased, "cas-user"), 0700))
	requireV2(t, os.Symlink("cas-user", filepath.Join(aliased, "cas-system")))
	if u, sys, err := OpenDual(aliased); err == nil || u != nil || sys != nil {
		t.Fatal("OpenDual accepted an aliased CAS root")
	}
	aliasedDB := t.TempDir()
	requireV2(t, os.Symlink("strata-user.db", filepath.Join(aliasedDB, "strata-system.db")))
	if u, sys, err := OpenDual(aliasedDB); err == nil || u != nil || sys != nil {
		t.Fatal("OpenDual accepted an aliased database")
	}
}
