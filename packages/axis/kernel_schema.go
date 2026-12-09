package axis

import (
	"database/sql"
	"fmt"
)

// Version 2 adds independently keyed orchestration records. No v0.1 table
// is renamed or rebuilt, so its foreign keys, budget and receipts stay intact.
func migrateAxis(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 3 {
		return fmt.Errorf("unsupported axis schema version %d", version)
	}
	if version < 2 {
		if _, err = tx.Exec(ledgerSchema + controlSchema + kernelSchema + legacyProjection); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err = tx.Exec(`CREATE TABLE run_writers(run_id TEXT PRIMARY KEY REFERENCES v2_runs(id), principal TEXT NOT NULL CHECK(principal!=''), lease_id TEXT NOT NULL REFERENCES leases(id)) STRICT`); err != nil {
			return err
		}
	}
	if err = migrateEvolution(tx); err != nil {
		return err
	}
	if _, err = tx.Exec(orchestrationSchema); err != nil {
		return err
	}
	if err := migrateGateApprovals(tx); err != nil {
		return err
	}
	var violations int
	if err = tx.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("axis migration found %d foreign key violations", violations)
	}
	if _, err = tx.Exec("PRAGMA user_version=3"); err != nil {
		return err
	}
	return tx.Commit()
}

const kernelSchema = `
CREATE TABLE iam_meta (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 grant_epoch INTEGER NOT NULL CHECK(typeof(grant_epoch)='integer' AND grant_epoch>=0)
) STRICT;
INSERT INTO iam_meta VALUES(1,0);
CREATE TABLE spaces (
 id TEXT PRIMARY KEY CHECK(id!=''), kind TEXT NOT NULL CHECK(kind IN ('owner','social_friend','project','research','external','system','eval')),
 max_egress_rank INTEGER NOT NULL CHECK(typeof(max_egress_rank)='integer' AND max_egress_rank IN (0,1,2,3)),
 isolation_mode TEXT NOT NULL DEFAULT 'strict' CHECK(isolation_mode IN ('strict','inherit_parent')),
 created_at TEXT NOT NULL, CHECK(kind!='external' OR max_egress_rank=0)
) WITHOUT ROWID;
CREATE TABLE space_edges (
 parent_space_id TEXT NOT NULL REFERENCES spaces(id),
 child_space_id TEXT NOT NULL REFERENCES spaces(id),
 edge_kind TEXT NOT NULL CHECK(edge_kind IN ('subspace_of','includes_readonly')),
 max_egress_rank INTEGER NOT NULL DEFAULT 3 CHECK(typeof(max_egress_rank)='integer' AND max_egress_rank IN (0,1,2,3)),
 PRIMARY KEY(parent_space_id,child_space_id), CHECK(parent_space_id!=child_space_id)
) WITHOUT ROWID;
CREATE TABLE space_grants (
 principal_id TEXT NOT NULL CHECK(principal_id!=''), space_id TEXT NOT NULL REFERENCES spaces(id),
 role TEXT NOT NULL CHECK(role IN ('read_summary','read_full','write','curate','admin')),
 max_egress_rank INTEGER NOT NULL CHECK(typeof(max_egress_rank)='integer' AND max_egress_rank IN (0,1,2,3)),
 grant_epoch INTEGER NOT NULL CHECK(typeof(grant_epoch)='integer' AND grant_epoch>=0), revoked_at TEXT,
 PRIMARY KEY(principal_id,space_id,role)
) WITHOUT ROWID;
CREATE TABLE matters (
 id TEXT PRIMARY KEY CHECK(id!=''), title TEXT NOT NULL CHECK(title!=''), domain TEXT NOT NULL CHECK(domain!=''),
 asset_domain TEXT NOT NULL DEFAULT 'personal' CHECK(asset_domain IN ('personal','local_host','external_prod')),
 space_id TEXT NOT NULL REFERENCES spaces(id),
 state TEXT NOT NULL DEFAULT 'open' CHECK(state IN ('open','waiting_human','paused','done','failed','archived')),
 budget_limit_microusd INTEGER NOT NULL DEFAULT 0 CHECK(typeof(budget_limit_microusd)='integer' AND budget_limit_microusd>=0),
 budget_spent_microusd INTEGER NOT NULL DEFAULT 0 CHECK(typeof(budget_spent_microusd)='integer' AND budget_spent_microusd>=0),
 token_limit INTEGER NOT NULL DEFAULT 0 CHECK(typeof(token_limit)='integer' AND token_limit>=0),
 token_spent INTEGER NOT NULL DEFAULT 0 CHECK(typeof(token_spent)='integer' AND token_spent>=0),
 max_egress_rank INTEGER NOT NULL CHECK(typeof(max_egress_rank)='integer' AND max_egress_rank IN (0,1,2,3)),
 evolution_json TEXT CHECK(evolution_json IS NULL OR json_valid(evolution_json)),
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE v2_runs (
 id TEXT PRIMARY KEY CHECK(id!=''), matter_id TEXT NOT NULL REFERENCES matters(id),
 parent_run_id TEXT, strategy TEXT NOT NULL CHECK(strategy!=''),
 state TEXT NOT NULL DEFAULT 'running' CHECK(state IN ('queued','running','waiting_children','waiting_gate','handoff','succeeded','failed','canceled')),
 taint_egress_rank INTEGER NOT NULL DEFAULT 0 CHECK(typeof(taint_egress_rank)='integer' AND taint_egress_rank IN (0,1,2,3)),
 writer_epoch INTEGER NOT NULL DEFAULT 1 CHECK(typeof(writer_epoch)='integer' AND writer_epoch>=1),
 route_floor INTEGER NOT NULL DEFAULT 0 CHECK(typeof(route_floor)='integer' AND route_floor BETWEEN 0 AND 3),
 context_bucket TEXT NOT NULL DEFAULT '',
 experiment_id TEXT, treatment_arm TEXT, seed INTEGER CHECK(seed IS NULL OR typeof(seed)='integer'), epoch_idx INTEGER CHECK(epoch_idx IS NULL OR typeof(epoch_idx)='integer'),
 state_blob TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(state_blob)),
 checkpoint_seq INTEGER NOT NULL DEFAULT 0 CHECK(typeof(checkpoint_seq)='integer' AND checkpoint_seq>=0),
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL, UNIQUE(id,matter_id),
 FOREIGN KEY(parent_run_id,matter_id) REFERENCES v2_runs(id,matter_id)
) WITHOUT ROWID;
CREATE TRIGGER monotonic_run_taint BEFORE UPDATE OF taint_egress_rank ON v2_runs
 WHEN new.taint_egress_rank < old.taint_egress_rank BEGIN SELECT RAISE(ABORT,'run taint cannot decrease'); END;
CREATE TABLE run_input_spaces (
 run_id TEXT NOT NULL REFERENCES v2_runs(id), space_id TEXT NOT NULL REFERENCES spaces(id),
 PRIMARY KEY(run_id,space_id)
) STRICT;
CREATE TABLE steps (
 id TEXT PRIMARY KEY CHECK(id!=''), run_id TEXT NOT NULL REFERENCES v2_runs(id), kind TEXT NOT NULL CHECK(kind!=''),
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','leased','running','succeeded','failed','timed_out','canceled')),
 adapter_kind TEXT NOT NULL CHECK(adapter_kind!=''),
 egress_rank INTEGER NOT NULL CHECK(typeof(egress_rank)='integer' AND egress_rank IN (0,1,2,3)),
 metadata_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(metadata_json)), started_at TEXT, finished_at TEXT
) WITHOUT ROWID;
CREATE TABLE leases (
 id TEXT PRIMARY KEY CHECK(id!=''), step_id TEXT NOT NULL REFERENCES steps(id),
 kind TEXT NOT NULL CHECK(kind IN ('subprocess','in_process')),
 state TEXT NOT NULL CHECK(state IN ('reserved','running','released')),
 boot_id TEXT NOT NULL CHECK(boot_id!=''), owner_instance_id TEXT NOT NULL CHECK(owner_instance_id!=''),
 cgroup_path TEXT UNIQUE, pid INTEGER CHECK(pid>0), start_ticks INTEGER CHECK(start_ticks>0),
 expires_mono_ns INTEGER NOT NULL CHECK(expires_mono_ns>=0), created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 CHECK((kind='in_process' AND cgroup_path IS NULL AND pid IS NULL AND start_ticks IS NULL)
 OR (kind='subprocess' AND cgroup_path IS NOT NULL AND length(cgroup_path)>0
 AND (pid IS NULL)=(start_ticks IS NULL)
 AND (state!='reserved' OR pid IS NULL)
 AND (state!='running' OR pid IS NOT NULL)))
) STRICT;
CREATE UNIQUE INDEX active_step_lease ON leases(step_id) WHERE state!='released';
` + blackboardSchema + `
CREATE TABLE declassification_sources (
 ref_id TEXT NOT NULL REFERENCES blackboard_entries(ref_id), source_ref TEXT NOT NULL REFERENCES blackboard_entries(ref_id),
 human_subject TEXT NOT NULL, receipt TEXT NOT NULL, PRIMARY KEY(ref_id,source_ref)
) STRICT;
`

const blackboardSchema = `
CREATE TABLE blackboard_entries (
 ref_id TEXT PRIMARY KEY CHECK(ref_id!=''), matter_id TEXT NOT NULL REFERENCES matters(id), producer_run_id TEXT,
 kind TEXT NOT NULL CHECK(kind!=''), space_id TEXT NOT NULL REFERENCES spaces(id),
 egress_rank INTEGER NOT NULL CHECK(typeof(egress_rank)='integer' AND egress_rank IN (0,1,2,3)),
 summary TEXT NOT NULL CHECK(instr(summary,char(0))=0 AND length(summary)<=800),
 content_uri TEXT NOT NULL DEFAULT '', content_sha256 TEXT NOT NULL DEFAULT '',
 supersedes_ref TEXT REFERENCES blackboard_entries(ref_id), created_at TEXT NOT NULL,
 evolution_verdict TEXT CHECK(evolution_verdict IN ('PROMOTED','ROLLED_BACK','INCONCLUSIVE')),
 CHECK(producer_run_id IS NOT NULL OR kind IN ('human_override','human_worktree_delta','declassification','evolution_log')),
 FOREIGN KEY(producer_run_id,matter_id) REFERENCES v2_runs(id,matter_id)
) WITHOUT ROWID;
CREATE INDEX blackboard_matter ON blackboard_entries(matter_id,created_at);
`

// Legacy execution and settlement remain owned by the v0.1 ledger. Project its
// IDs for inspection while withholding dispatch authority from historical runs.
const legacyProjection = `
CREATE VIEW legacy_matter_projection AS
 SELECT 'legacy:'||id AS id, 'Legacy task '||id AS title, CASE state
 WHEN 'accepted' THEN 'done' WHEN 'stopped' THEN 'archived' ELSE 'paused' END AS state FROM tasks;
CREATE VIEW legacy_run_projection AS
 SELECT id,'legacy:'||task AS matter_id, CASE state
 WHEN 'succeeded' THEN 'succeeded' WHEN 'stopped_verified' THEN 'canceled' ELSE 'waiting_gate' END AS state FROM runs;
INSERT INTO spaces(id,kind,max_egress_rank,created_at) VALUES('system:legacy','system',3,CURRENT_TIMESTAMP);
INSERT INTO matters(id,title,domain,space_id,max_egress_rank,state,created_at,updated_at)
 SELECT id,title,'user.task','system:legacy',3,state,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM legacy_matter_projection;
INSERT INTO v2_runs(id,matter_id,strategy,state,taint_egress_rank,created_at,updated_at)
 SELECT id,matter_id,'legacy',state,3,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM legacy_run_projection;
CREATE TRIGGER legacy_matter_insert AFTER INSERT ON tasks BEGIN
 INSERT INTO matters(id,title,domain,space_id,max_egress_rank,state,created_at,updated_at)
 SELECT id,title,'user.task','system:legacy',3,state,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM legacy_matter_projection WHERE id='legacy:'||new.id;
END;
CREATE TRIGGER legacy_matter_update AFTER UPDATE OF state ON tasks BEGIN
 UPDATE matters SET state=(SELECT state FROM legacy_matter_projection WHERE id=matters.id),updated_at=CURRENT_TIMESTAMP
 WHERE id='legacy:'||new.id;
END;
CREATE TRIGGER legacy_run_insert AFTER INSERT ON runs BEGIN
 INSERT INTO v2_runs(id,matter_id,strategy,state,taint_egress_rank,created_at,updated_at)
 SELECT id,matter_id,'legacy',state,3,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP FROM legacy_run_projection WHERE id=new.id;
END;
CREATE TRIGGER legacy_run_update AFTER UPDATE OF state ON runs BEGIN
 UPDATE v2_runs SET state=(SELECT state FROM legacy_run_projection WHERE id=new.id),updated_at=CURRENT_TIMESTAMP WHERE id=new.id;
END;
`

// Additive orchestration tables share the v3 ledger format with older clients.
const actionRunSchema = `
CREATE TABLE IF NOT EXISTS orchestration_actions(action TEXT PRIMARY KEY REFERENCES actions(id),run TEXT NOT NULL REFERENCES v2_runs(id)) STRICT;
CREATE VIEW IF NOT EXISTS action_run_bindings AS
 SELECT action,run FROM run_actions UNION ALL SELECT action,run FROM orchestration_actions;
`

const orchestrationSchema = actionRunSchema + `
-- Only new reservations get a pre-launch marker. Legacy leases have unknown
-- launch state and always need physical exit evidence.
CREATE TABLE IF NOT EXISTS pre_cgroup_leases(lease TEXT PRIMARY KEY REFERENCES leases(id)) STRICT;
-- Admission is single-use. Keep its parent marker until the directory exists.
CREATE TABLE IF NOT EXISTS admitted_pre_cgroup(lease TEXT PRIMARY KEY REFERENCES pre_cgroup_leases(lease) ON DELETE CASCADE) STRICT;
CREATE TRIGGER IF NOT EXISTS clear_pre_cgroup AFTER UPDATE OF state ON leases WHEN new.state!='reserved'
 BEGIN DELETE FROM pre_cgroup_leases WHERE lease=new.id; END;

CREATE TABLE IF NOT EXISTS live_chat_leases(lease TEXT PRIMARY KEY REFERENCES leases(id)) STRICT;
CREATE TRIGGER IF NOT EXISTS close_chat_lease AFTER UPDATE OF state ON leases WHEN NEW.state='released' BEGIN
 DELETE FROM live_chat_leases WHERE lease=NEW.id;
END;
CREATE TABLE IF NOT EXISTS strategy_runs(
 run TEXT PRIMARY KEY REFERENCES v2_runs(id), plan TEXT NOT NULL CHECK(json_valid(plan)),
 ceiling INTEGER NOT NULL CHECK(ceiling BETWEEN 0 AND 3),
 money INTEGER NOT NULL CHECK(money>=0), tokens INTEGER NOT NULL CHECK(tokens>=0)
) STRICT;
CREATE TABLE IF NOT EXISTS strategy_commands(
 run TEXT NOT NULL REFERENCES strategy_runs(run), seq INTEGER NOT NULL, ordinal INTEGER NOT NULL,
 kind TEXT NOT NULL, args TEXT NOT NULL CHECK(json_valid(args)), lease TEXT REFERENCES leases(id),
 PRIMARY KEY(run,seq,ordinal)
) STRICT;
CREATE TABLE IF NOT EXISTS strategy_events(
 run TEXT NOT NULL REFERENCES strategy_runs(run), kind TEXT NOT NULL, source TEXT NOT NULL, payload TEXT NOT NULL,
 PRIMARY KEY(run,kind,source)
) STRICT;
CREATE TABLE IF NOT EXISTS strategy_joins(
 run TEXT PRIMARY KEY REFERENCES strategy_runs(run), join_id TEXT NOT NULL, members TEXT NOT NULL CHECK(json_valid(members)), needed INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS strategy_gates(
 run TEXT PRIMARY KEY REFERENCES strategy_runs(run), gate TEXT NOT NULL
) STRICT;
CREATE VIEW IF NOT EXISTS current_approval_gates AS
 SELECT r.id AS run,r.matter_id AS matter,g.gate,r.checkpoint_seq AS revision,r.writer_epoch,
 coalesce(json_extract(c.args,'$.step_id'),json_extract(r.state_blob,'$.step_id'),json_extract(r.state_blob,'$.blocked')) AS step
 FROM v2_runs r JOIN strategy_gates g ON g.run=r.id
 JOIN strategy_commands c ON c.run=r.id AND c.kind='RequestGate' AND json_extract(c.args,'$.id')=g.gate
 AND c.seq=(SELECT max(seq) FROM strategy_commands WHERE run=r.id AND kind='RequestGate')
 WHERE r.state='waiting_gate';
CREATE TABLE IF NOT EXISTS context_pack_inputs(
 run TEXT NOT NULL REFERENCES v2_runs(id),step TEXT NOT NULL,pack_sha256 TEXT NOT NULL,refs TEXT NOT NULL CHECK(json_valid(refs)),
 PRIMARY KEY(run,step,pack_sha256)
) STRICT;
CREATE TABLE IF NOT EXISTS run_cancellations(run TEXT PRIMARY KEY REFERENCES v2_runs(id),reason TEXT NOT NULL) STRICT;
CREATE TRIGGER IF NOT EXISTS orchestration_action_dispatch BEFORE UPDATE OF state ON actions
 WHEN new.state='dispatched' AND EXISTS(SELECT 1 FROM orchestration_actions a JOIN v2_runs r ON r.id=a.run
 WHERE a.action=new.id AND (r.state!='running' OR r.writer_epoch!=new.epoch))
 BEGIN SELECT RAISE(ABORT,'stale run action'); END;
CREATE TABLE IF NOT EXISTS worktree_baselines(ref TEXT PRIMARY KEY REFERENCES blackboard_entries(ref_id), manifest TEXT NOT NULL CHECK(json_valid(manifest))) STRICT;
CREATE TABLE IF NOT EXISTS blackboard_sequence(seq INTEGER PRIMARY KEY, ref TEXT NOT NULL UNIQUE REFERENCES blackboard_entries(ref_id)) STRICT;
INSERT INTO blackboard_sequence(ref) SELECT b.ref_id FROM blackboard_entries b WHERE NOT EXISTS
 (SELECT 1 FROM blackboard_sequence s WHERE s.ref=b.ref_id) ORDER BY julianday(b.created_at),b.created_at,b.ref_id;
CREATE TRIGGER IF NOT EXISTS blackboard_sequence_insert AFTER INSERT ON blackboard_entries BEGIN
 INSERT INTO blackboard_sequence(ref) VALUES(new.ref_id);
END;
-- A failed chat can retain a conservative quarantine rank after its lease
-- has been settled. Active runs always retain the strategy input ceiling.
DROP TRIGGER IF EXISTS strategy_taint_ceiling;
CREATE TRIGGER strategy_taint_ceiling BEFORE UPDATE OF taint_egress_rank ON v2_runs
 WHEN NOT (new.taint_egress_rank=3 AND old.state=new.state AND (old.state='failed' OR
 (old.state='waiting_children' AND json_extract(old.state_blob,'$.chat_failed')=1 AND EXISTS
 (SELECT 1 FROM steps s JOIN leases l ON l.step_id=s.id
  WHERE s.run_id=old.id AND s.id=json_extract(old.state_blob,'$.step_id') AND s.adapter_kind='pi' AND s.status='failed' AND l.state='released')))) AND new.taint_egress_rank>(SELECT ceiling FROM strategy_runs WHERE run=new.id)
 BEGIN SELECT RAISE(ABORT,'run egress ceiling exceeded'); END;
`

const gateApprovalSchema = `CREATE TABLE IF NOT EXISTS l2_approvals(
 id TEXT PRIMARY KEY, run TEXT NOT NULL, matter TEXT NOT NULL, gate TEXT NOT NULL, step TEXT NOT NULL,
 revision INTEGER NOT NULL, writer_epoch INTEGER NOT NULL, digest TEXT NOT NULL, title TEXT NOT NULL,
 host TEXT NOT NULL,path TEXT NOT NULL,rollback TEXT NOT NULL,expires_ms INTEGER NOT NULL,
 decision TEXT NOT NULL DEFAULT '' CHECK(decision IN ('','approve','reject')),
 actor TEXT NOT NULL DEFAULT '',delivery_id TEXT NOT NULL DEFAULT '',receipt TEXT REFERENCES blackboard_entries(ref_id), applied_at_ms INTEGER,
 FOREIGN KEY(run,matter) REFERENCES v2_runs(id,matter_id),
 CHECK((decision!='' OR receipt IS NULL) AND (decision='')=(applied_at_ms IS NULL))
) STRICT;
`
