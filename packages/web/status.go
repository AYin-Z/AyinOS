// Package web provides the offline task status handler. It opens no listener.
package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"ayinos/axis"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	_ "modernc.org/sqlite"
)

// PrepareReference pins a search result selected by immutable event ID to the
// action in Axis. Approval and acceptance are separate axis decisions.
func PrepareReference(ctx context.Context, l *axis.Ledger, archive *strata.Store, traces *lens.Store, lookupKey string, action axis.Action) (axis.Action, error) {
	lookup, err := l.Get(ctx, lookupKey)
	if err != nil {
		return axis.Action{}, err
	}
	if lookup.State != "confirmed" || lookup.Level != "L1" || lookup.Authorization != "local-search" || lookup.Run == "" || lookup.Run != action.Run {
		return axis.Action{}, errors.New("approved lookup receipt required")
	}
	var citation vessel.Citation
	if err = json.Unmarshal([]byte(lookup.Receipt), &citation); err != nil {
		return axis.Action{}, err
	}
	space, eventID := citation.Space, citation.Event
	record, err := archive.PublicProjection(space).Get(ctx, eventID)
	if err != nil {
		return axis.Action{}, err
	}
	reference, err := json.Marshal([]string{space, eventID, record.Envelope.Source.Version})
	if err != nil {
		return axis.Action{}, err
	}
	action.Hash = fmt.Sprintf("%x", sha256.Sum256(reference))
	binding := axis.ReferenceBinding{QueryActionID: lookup.ID, Digest: action.Hash}
	prepared, err := l.PrepareWithReference(ctx, action, binding)
	if err != nil {
		return axis.Action{}, err
	}
	if traces != nil {
		// Axis has committed the action. A telemetry failure can be repaired independently.
		_ = writeReferenceTrace(ctx, traces, prepared.ID, binding.QueryActionID)
	}
	return prepared, nil
}

// ReplayReferenceTrace restores telemetry for a committed Axis reference.
func ReplayReferenceTrace(ctx context.Context, l *axis.Ledger, traces *lens.Store, actionID string) error {
	if traces == nil {
		return errors.New("trace store required for replay")
	}
	binding, err := l.GetReferenceBinding(ctx, actionID)
	if err != nil {
		return err
	}
	return writeReferenceTrace(ctx, traces, actionID, binding.QueryActionID)
}

func writeReferenceTrace(ctx context.Context, traces *lens.Store, actionID, queryID string) error {
	trace := lens.Trace{ID: actionID, Domain: "public-reference-v1", Reference: queryID, RecordedAt: time.Now()}
	if err := traces.Put(ctx, trace); err != nil {
		existing, readErr := traces.Get(ctx, actionID)
		if readErr != nil || existing.Domain != trace.Domain || existing.Detail != trace.Detail || existing.Reference != trace.Reference {
			return err
		}
	}
	return nil
}

type Status struct {
	db      *sql.DB
	archive *strata.Store
}

func OpenStatus(axisPath string, _ *lens.Store, archive *strata.Store) (*Status, error) {
	if archive == nil {
		return nil, errors.New("status requires archive store")
	}
	abs, err := filepath.Abs(axisPath)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	return &Status{db: db, archive: archive}, nil
}
func (s *Status) Close() error { return s.db.Close() }

var page = template.Must(template.New("status").Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><title>任务状态</title><main><h1>任务状态</h1><dl><dt>任务</dt><dd>{{.Task}}</dd><dt>状态</dt><dd>{{.State}}</dd><dt>引用版本</dt><dd>{{.Event}} · {{.Version}}</dd><dt>审批人</dt><dd>{{.Approver}}</dd><dt>动作回执</dt><dd>{{.Receipt}}</dd><dt>验收人</dt><dd>{{.Accepted}}</dd></dl></main></html>`))

func (s *Status) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/status" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var v struct{ Task, State, Event, Version, Approver, Receipt, Accepted string }
	var hash string
	var citationJSON sql.NullString
	err := s.db.QueryRowContext(r.Context(), `SELECT tasks.id,tasks.state,a.hash,coalesce(b.decider,''),a.receipt,coalesce(ac.decider,''),q.receipt
 FROM actions a JOIN run_actions ra ON ra.action=a.id JOIN runs ON runs.id=ra.run JOIN tasks ON tasks.id=runs.task
 LEFT JOIN approval_bindings b ON b.action=a.id LEFT JOIN deliveries d ON d.run=runs.id LEFT JOIN acceptances ac ON ac.artifact=d.artifact
 LEFT JOIN action_references ref ON ref.action=a.id AND ref.digest=a.hash
 LEFT JOIN run_actions qr ON qr.action=ref.query_action AND qr.run=runs.id
 LEFT JOIN actions q ON q.id=qr.action AND q.state='confirmed' AND q.level='L1' AND q.authorization='local-search'
 WHERE a.business_key=?`, r.URL.Query().Get("action")).Scan(&v.Task, &v.State, &hash, &v.Approver, &v.Receipt, &v.Accepted, &citationJSON)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "账本读取失败", 500)
		return
	}
	var citation vessel.Citation
	if !citationJSON.Valid || json.Unmarshal([]byte(citationJSON.String), &citation) != nil {
		http.Error(w, "引用尚未核实", 503)
		return
	}
	record, err := s.archive.PublicProjection(citation.Space).Get(r.Context(), citation.Event)
	if err != nil {
		http.Error(w, "引用尚未核实", 503)
		return
	}
	reference, err := json.Marshal([]string{citation.Space, citation.Event, record.Envelope.Source.Version})
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(reference)) != hash {
		http.Error(w, "引用尚未核实", 503)
		return
	}
	v.Event, v.Version = citation.Event, record.Envelope.Source.Version
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, v)
}
