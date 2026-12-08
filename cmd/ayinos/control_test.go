package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlCommands(t *testing.T) {
	for _, tc := range []struct {
		op                 string
		args               []string
		path, field, value string
	}{
		{"envoys", nil, "envoys", "", ""},
		{"run", []string{"supervisor_dag", "--plan", `{"dag":{"nodes":[{"id":"child"}]}}`}, "runs", "strategy", "supervisor_dag"},
		{"attach", []string{"r/node/a/1", "--epoch", "1", "--summary", "takeover"}, "runs/r%2Fnode%2Fa%2F1/attach", "summary", "takeover"},
		{"adopt", []string{".", "--to", "architect"}, "matters/adopt", "target_envoy", "architect"},
		{"handoff", []string{"r", "--epoch", "2", "--summary", "checkpoint"}, "runs/r/handoff", "summary", "checkpoint"},
		{"cancel", []string{"r", "--reason", "stop"}, "runs/r/cancel", "reason", "stop"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.EscapedPath() != "/api/v1/"+tc.path || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
					t.Errorf("unexpected request %s %v", r.URL, r.Header)
				}
				if tc.field != "" {
					var b map[string]any
					if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b[tc.field] != tc.value || r.Method != "POST" {
						t.Errorf("body %v: %v", b, err)
					}
				} else if r.Method != "GET" {
					t.Errorf("method %s", r.Method)
				}
				w.Write([]byte(`{"ok":true}`))
			}))
			defer server.Close()
			var out bytes.Buffer
			args := append([]string{"--addr", server.URL, tc.op}, tc.args...)
			if err := run(args, &out); err != nil || strings.TrimSpace(out.String()) != `{"ok":true}` {
				t.Fatal(out.String(), err)
			}
		})
	}
}

func TestControlSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cockpit.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/envoys" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Write([]byte(`{"envoys":[]}`))
	})}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	defer func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	for _, args := range [][]string{{"envoys", "--socket", path}, {"envoys", "--addr", "unix://" + path}} {
		var out bytes.Buffer
		if err := run(args, &out); err != nil || out.String() != `{"envoys":[]}` {
			t.Fatal(out.String(), err)
		}
	}
}
