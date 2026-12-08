package axis

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"
)

// SourceRefs names the immutable versions used to produce an entry, in addition
// to the producer's durably recorded inputs. Empty producer IDs map to SQL NULL.
type BlackboardEntry struct {
	EvolutionVerdict                                  SLOVerdict `json:",omitempty"`
	RefID, MatterID, ProducerRunID, Kind, SpaceID     string
	EgressRank                                        EgressRank
	Summary, ContentURI, ContentSHA256, SupersedesRef string
	SourceRefs                                        []string
}

func (k *Kernel) WriteBlackboard(ctx context.Context, actor Identity, entry BlackboardEntry) error {
	return k.writeBlackboard(ctx, actor, entry, "")
}

// PublishDeclassified is the separate L2 human confirmation entry point. Its
// trusted transport authenticates the signer and verifies the approval receipt
// for this exact new output, source versions, rank and destination.
func (k *Kernel) PublishDeclassified(ctx context.Context, actor Identity, entry BlackboardEntry, receipt string) error {
	if !actor.human() || entry.Kind != "declassification" || entry.ProducerRunID != "" || len(entry.SourceRefs) == 0 || receipt == "" || entry.SupersedesRef != "" {
		return ErrAccessDenied
	}
	return k.writeBlackboard(ctx, actor, entry, receipt)
}

func (k *Kernel) writeBlackboard(ctx context.Context, actor Identity, b BlackboardEntry, receipt string) error {
	k.delivery.Lock()
	defer k.delivery.Unlock()
	return k.submit(ctx, func(tx *sql.Tx) error { return k.writeBlackboardTx(ctx, tx, actor, b, receipt) })
}

func (k *Kernel) writeBlackboardTx(ctx context.Context, tx *sql.Tx, actor Identity, b BlackboardEntry, receipt string) error {
	return k.insertBlackboardTx(ctx, tx, actor, b, receipt, false)
}

func (k *Kernel) insertBlackboardTx(ctx context.Context, tx *sql.Tx, actor Identity, b BlackboardEntry, receipt string, chat bool) error {
	if !actor.valid() || !b.EgressRank.valid() {
		return ErrAccessDenied
	}
	if !utf8.ValidString(b.Summary) || strings.ContainsRune(b.Summary, 0) || utf8.RuneCountInString(b.Summary) > 800 {
		return ErrTransition
	}
	if (b.ContentURI == "") != (b.ContentSHA256 == "") || (b.ContentSHA256 != "" && !validDigest(b.ContentSHA256)) {
		return ErrTransition
	}
	switch b.Kind {
	case "human_message", "assistant_message":
		if !chat {
			return ErrAccessDenied
		} // Transcript roles are attested by the coordinator at settlement.
	case "evolution_log", "gate_receipt":
		return ErrAccessDenied // Reserved for the kernel verdict writer.
	case "declassification":
		if receipt == "" {
			return ErrAccessDenied
		}
	case "human_override", "human_worktree_delta":
		if !actor.human() {
			return ErrAccessDenied
		}
	default:
		if b.ProducerRunID == "" {
			return ErrAccessDenied
		}
	}

	var matterSpace string
	var cap EgressRank
	err := tx.QueryRowContext(ctx, `SELECT space_id,max_egress_rank FROM matters WHERE id=?`, b.MatterID).Scan(&matterSpace, &cap)
	if err != nil {
		return err
	}
	if matterSpace != b.SpaceID {
		return ErrAccessDenied
	}
	if b.ProducerRunID != "" {
		if actor.id != "run:"+b.ProducerRunID && !chat && !(actor.human() && (b.Kind == "human_override" || b.Kind == "human_worktree_delta")) {
			return ErrAccessDenied
		}
		var taint EgressRank
		var mixed bool
		err = tx.QueryRowContext(ctx, `SELECT taint_egress_rank,EXISTS(SELECT 1 FROM run_input_spaces WHERE run_id=r.id AND space_id!=?)
			 FROM v2_runs r WHERE id=? AND matter_id=? AND state='running'`, b.SpaceID, b.ProducerRunID, b.MatterID).Scan(&taint, &mixed)
		if err != nil {
			return err
		}
		if mixed {
			return ErrAccessDenied
		}
		b.EgressRank = max(b.EgressRank, taint)
	}
	if err := validateBlackboardSources(ctx, tx, actor, &b, receipt != ""); err != nil {
		return err
	}
	if b.EgressRank > cap {
		return ErrAccessDenied
	}
	if err := requireGrant(ctx, tx, GrantKey{actor.id, b.SpaceID, "write"}, b.EgressRank); err != nil {
		return err
	}
	if b.ProducerRunID != "" {
		if err := k.promote(ctx, tx, b.ProducerRunID, b.EgressRank); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO blackboard_entries
		 (ref_id,matter_id,producer_run_id,kind,space_id,egress_rank,summary,content_uri,content_sha256,supersedes_ref,created_at)
		 VALUES(?,?,nullif(?,''),?,?,?,?,?,?,nullif(?,''),?)`, b.RefID, b.MatterID, b.ProducerRunID, b.Kind, b.SpaceID, b.EgressRank,
		b.Summary, b.ContentURI, b.ContentSHA256, b.SupersedesRef, k.timestamp())
	if err != nil {
		return err
	}
	if receipt != "" {
		for _, ref := range b.SourceRefs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO declassification_sources VALUES(?,?,?,?)`, b.RefID, ref, actor.id, receipt); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateBlackboardSources(ctx context.Context, tx *sql.Tx, actor Identity, b *BlackboardEntry, declassifying bool) error {
	refs := b.SourceRefs
	if b.SupersedesRef != "" {
		refs = append(append([]string(nil), refs...), b.SupersedesRef)
	}
	for _, ref := range refs {
		var space, matter, uri, digest string
		var rank EgressRank
		err := tx.QueryRowContext(ctx, `SELECT space_id,matter_id,egress_rank,content_uri,content_sha256
			 FROM blackboard_entries WHERE ref_id=?`, ref).Scan(&space, &matter, &rank, &uri, &digest)
		if err != nil {
			return err
		}
		if declassifying {
			if err := requireGrant(ctx, tx, GrantKey{actor.id, space, "curate"}, rank); err != nil {
				return err
			}
			if b.ContentURI != "" && (b.ContentURI == uri || b.ContentSHA256 == digest) {
				return ErrAccessDenied
			}
		} else {
			if space != b.SpaceID || (ref == b.SupersedesRef && matter != b.MatterID) {
				return ErrAccessDenied
			}
			b.EgressRank = max(b.EgressRank, rank)
		}
		if err := requireGrant(ctx, tx, GrantKey{actor.id, space, "read_full"}, rank); err != nil {
			return err
		}
	}

	return nil
}
