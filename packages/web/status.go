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
	_ "github.com/mattn/go-sqlite3"
)

// PrepareReference pins a search result selected by immutable event ID to the
// action and its trace. Approval and acceptance are separate axis decisions.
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
	record, err := archive.Get(ctx, space, eventID)
	if err != nil {
		return axis.Action{}, err
	}
	reference, _ := json.Marshal([]string{space, eventID, record.Envelope.Source.Version})
	action.Hash = fmt.Sprintf("%x", sha256.Sum256(reference))
	prepared, err := l.Prepare(ctx, action)
	if err != nil {
		return axis.Action{}, err
	}
	trace := lens.Trace{ID: prepared.ID, Domain: "offline-reference", Reference: eventID, Detail: string(reference), RecordedAt: time.Now()}
	if err = traces.Put(ctx, trace); err != nil {
		existing, readErr := traces.Get(ctx, prepared.ID)
		if readErr != nil || existing.Domain != trace.Domain || existing.Detail != trace.Detail || existing.Reference != eventID {
			return axis.Action{}, err
		}
	}
	return prepared, nil
}

type Status struct {
	db     *sql.DB
	traces *lens.Store
}

func OpenStatus(axisPath string, traces *lens.Store) (*Status, error) {
	abs, err := filepath.Abs(axisPath)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	return &Status{db, traces}, nil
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
	var id, hash string
	err := s.db.QueryRowContext(r.Context(), `SELECT tasks.id,tasks.state,a.id,a.hash,coalesce(b.decider,''),a.receipt,coalesce(ac.decider,'')
 FROM actions a JOIN run_actions ra ON ra.action=a.id JOIN runs ON runs.id=ra.run JOIN tasks ON tasks.id=runs.task
 LEFT JOIN approval_bindings b ON b.action=a.id LEFT JOIN deliveries d ON d.run=runs.id LEFT JOIN acceptances ac ON ac.artifact=d.artifact
 WHERE a.business_key=?`, r.URL.Query().Get("action")).Scan(&v.Task, &v.State, &id, &hash, &v.Approver, &v.Receipt, &v.Accepted)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "账本读取失败", 500)
		return
	}
	trace, err := s.traces.Get(r.Context(), id)
	var ref []string
	if err != nil || trace.Domain != "offline-reference" || fmt.Sprintf("%x", sha256.Sum256([]byte(trace.Detail))) != hash || json.Unmarshal([]byte(trace.Detail), &ref) != nil || len(ref) != 3 || ref[1] != trace.Reference {
		http.Error(w, "引用尚未核实", 503)
		return
	}
	v.Event, v.Version = ref[1], ref[2]
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, v)
}
