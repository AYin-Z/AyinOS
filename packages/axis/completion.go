package axis

import (
	"context"
	"database/sql"
	"errors"
)

const controlSchema = `
CREATE TABLE IF NOT EXISTS task_versions(task TEXT PRIMARY KEY REFERENCES tasks(id), revision INTEGER NOT NULL);
INSERT OR IGNORE INTO task_versions SELECT id,1 FROM tasks;
CREATE TRIGGER IF NOT EXISTS register_version AFTER INSERT ON tasks BEGIN INSERT INTO task_versions VALUES(new.id,1); END;
CREATE TRIGGER IF NOT EXISTS bump_version AFTER UPDATE OF state ON tasks WHEN new.state != old.state BEGIN UPDATE task_versions SET revision=revision+1 WHERE task=new.id; END;
CREATE TABLE IF NOT EXISTS commands(key TEXT PRIMARY KEY,owner TEXT NOT NULL,payload TEXT NOT NULL,task TEXT NOT NULL REFERENCES tasks(id));
CREATE TABLE IF NOT EXISTS session_actions(action TEXT PRIMARY KEY REFERENCES actions(id),session TEXT NOT NULL REFERENCES sessions(id),executor TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS run_actions(action TEXT PRIMARY KEY REFERENCES actions(id), run TEXT NOT NULL REFERENCES runs(id));
` + actionRunSchema + `
CREATE TABLE IF NOT EXISTS action_versions(action TEXT PRIMARY KEY REFERENCES actions(id), revision INTEGER NOT NULL);
INSERT OR IGNORE INTO action_versions SELECT id,1 FROM actions;
CREATE TRIGGER IF NOT EXISTS register_action_version AFTER INSERT ON actions BEGIN
 INSERT INTO action_versions VALUES(new.id,1);
END;
CREATE TRIGGER IF NOT EXISTS bump_action_version AFTER UPDATE OF state,decision ON actions
 WHEN new.state != old.state OR new.decision != old.decision BEGIN
 UPDATE action_versions SET revision=revision+1 WHERE action=new.id;
END;
CREATE TABLE IF NOT EXISTS action_references(
 action TEXT PRIMARY KEY REFERENCES actions(id), query_action TEXT NOT NULL REFERENCES actions(id), digest TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS run_gate_policies(
 run TEXT PRIMARY KEY REFERENCES runs(id), generation INTEGER NOT NULL, digest TEXT NOT NULL, executor TEXT NOT NULL, UNIQUE(run,generation,digest)
);
CREATE TABLE IF NOT EXISTS run_gate_evidence(
 run TEXT NOT NULL, generation INTEGER NOT NULL, digest TEXT NOT NULL,
 stage TEXT NOT NULL CHECK(stage IN ('review','test','build','publish','verify')), actor TEXT NOT NULL CHECK(actor!=''),
 PRIMARY KEY(run,stage), FOREIGN KEY(run,generation,digest) REFERENCES run_gate_policies(run,generation,digest)
);
CREATE TABLE IF NOT EXISTS approval_bindings(action TEXT PRIMARY KEY REFERENCES actions(id),decider TEXT NOT NULL, revision INTEGER);
CREATE TRIGGER IF NOT EXISTS bind_approval AFTER UPDATE OF decision ON actions WHEN new.decision='approved' BEGIN
 INSERT INTO approval_bindings SELECT new.id,CASE WHEN new.level='L2' THEN new.principal ELSE 'policy' END,
 (SELECT revision FROM run_actions JOIN runs ON runs.id=run_actions.run JOIN task_versions ON task_versions.task=runs.task WHERE run_actions.action=new.id);
END;
CREATE TABLE IF NOT EXISTS terminal_receipts(run TEXT PRIMARY KEY REFERENCES runs(id),artifact TEXT,excess INTEGER NOT NULL,actual INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS deliveries(run TEXT PRIMARY KEY REFERENCES terminal_receipts(run),artifact TEXT UNIQUE NOT NULL);
CREATE TABLE IF NOT EXISTS acceptances(artifact TEXT PRIMARY KEY REFERENCES deliveries(artifact),decider TEXT NOT NULL);
`

// CreateTaskOnce returns the durable task identifier as the command receipt.
func (l *Ledger) CreateTaskOnce(ctx context.Context, key, owner, payload string) (string, error) {
	if key == "" || owner == "" || payload == "" {
		return "", ErrTransition
	}
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	var who, body, task string
	e = tx.QueryRowContext(ctx, `SELECT owner,payload,task FROM commands WHERE key=?`, key).Scan(&who, &body, &task)
	if e == nil {
		if who != owner {
			return "", errors.New("COMMAND_OWNER_REQUIRED")
		}
		if body != payload {
			return "", ErrConflict
		}
		return task, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return "", e
	}
	task, e = id()
	if e != nil {
		return "", e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO tasks VALUES(?,?,'ready')`, task, owner); e != nil {
		return "", e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO commands VALUES(?,?,?,?)`, key, owner, payload, task); e != nil {
		return "", e
	}
	return task, tx.Commit()
}

// CompleteRun settles verified usage together with the delivery outbox entry.
func (l *Ledger) CompleteRun(ctx context.Context, run, outcome, artifact string, actual *int64) error {
	if outcome != "succeeded" && outcome != "stopped_verified" {
		return ErrTransition
	}
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var task, state string
	var reserved int64
	if e = tx.QueryRowContext(ctx, `SELECT task,state,reserved FROM runs WHERE id=?`, run).Scan(&task, &state, &reserved); e != nil {
		return e
	}
	if state != "running" && state != "stop_requested" && state != "unknown" {
		return ErrTransition
	}
	if actual == nil {
		if _, e = tx.ExecContext(ctx, `UPDATE runs SET state='unknown' WHERE id=?`, run); e != nil {
			return e
		}
		return tx.Commit()
	}
	if *actual < 0 {
		return ErrTransition
	}
	var unsettled bool
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM run_actions JOIN actions ON actions.id=run_actions.action WHERE run=? AND state NOT IN ('confirmed','failed','rejected'))`, run).Scan(&unsettled); e != nil {
		return e
	}
	if unsettled {
		return errors.New("ACTION_OBLIGATIONS_UNSETTLED")
	}
	if outcome == "succeeded" {
		if artifact == "" {
			return ErrTransition
		}
		var missingEvidence bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM run_gate_policies p LEFT JOIN task_versions v ON v.task=?
 WHERE p.run=? AND (p.generation IS NOT v.revision OR p.digest!=? OR
 (SELECT count(*) FROM run_gate_evidence g WHERE g.run=p.run
 AND g.generation=p.generation AND g.digest=p.digest AND g.actor!=''
 AND g.stage IN ('review','test','build','publish','verify')
 AND (g.stage!='review' OR g.actor!=p.executor))!=?))`, task, run, ArtifactDigest(artifact), len(gateStages)).Scan(&missingEvidence)
		if e != nil {
			return e
		}
		if missingEvidence {
			return ErrGateEvidence
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE budget SET reserved=reserved-?,spent=spent+? WHERE id=1`, reserved, *actual); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE runs SET state=?,reserved=0 WHERE id=?`, outcome, run); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO terminal_receipts VALUES(?,?,max(0,?-?),?)`, run, artifact, *actual, reserved, *actual); e != nil {
		return e
	}
	next := "stopped"
	if outcome == "succeeded" {
		next = "awaiting_acceptance"
		if _, e = tx.ExecContext(ctx, `INSERT INTO deliveries VALUES(?,?)`, run, artifact); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE tasks SET state=? WHERE id=?`, next, task); e != nil {
		return e
	}
	return tx.Commit()
}

func (l *Ledger) RecoverDelivery(ctx context.Context, run string) error {
	_, e := l.db.ExecContext(ctx, `INSERT INTO deliveries SELECT run,artifact FROM terminal_receipts JOIN runs ON runs.id=run WHERE run=? AND runs.state='succeeded' ON CONFLICT(run) DO NOTHING`, run)
	return e
}

func (l *Ledger) Accept(ctx context.Context, task, artifact string, actor Identity) error {
	if !actor.human() {
		return errors.New("TRUSTED_HUMAN_REQUIRED")
	}
	tx, e := l.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var owner, state string
	if e = tx.QueryRowContext(ctx, `SELECT owner,state FROM tasks WHERE id=?`, task).Scan(&owner, &state); e != nil {
		return e
	}
	if actor.id != owner {
		return errors.New("TASK_OWNER_REQUIRED")
	}
	if state != "awaiting_acceptance" {
		return ErrTransition
	}
	r, e := tx.ExecContext(ctx, `INSERT INTO acceptances SELECT artifact,? FROM deliveries JOIN runs ON runs.id=deliveries.run WHERE runs.task=? AND artifact=? AND runs.rowid=(SELECT max(rowid) FROM runs WHERE task=?)`, actor.id, task, artifact, task)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return ErrTransition
	}
	if _, e = tx.ExecContext(ctx, `UPDATE tasks SET state='accepted' WHERE id=?`, task); e != nil {
		return e
	}
	return tx.Commit()
}
