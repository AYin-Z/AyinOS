package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

const defaultSocket = "/srv/data/ayinos/run/cockpit.sock"

func directDrive(op string, args []string, out io.Writer) error {
	f := flag.NewFlagSet(op, flag.ContinueOnError)
	socket := f.String("socket", "", "Cockpit Unix socket (default "+defaultSocket+")")
	addr := f.String("addr", "", "local control endpoint, e.g. unix:///path/to/cockpit.sock")
	var payload string
	if op != "envoys" {
		f.StringVar(&payload, "json", "", "complete JSON request body")
	}
	var id, matter, space, goal, strategy, plan, repo, envoy, summary, lease, reason string
	var epoch int64
	if op == "run" || op == "adopt" {
		f.StringVar(&id, "run-id", "", "new run ID")
		f.StringVar(&matter, "matter", "", "matter ID")
		f.StringVar(&space, "space", "", "space for a new matter")
		f.StringVar(&goal, "goal", "", "run goal")
		f.StringVar(&strategy, "strategy", "single_agent", "single_agent or supervisor_dag")
		f.StringVar(&plan, "plan", "", "JSON run plan, including DAG nodes")
		if op == "adopt" {
			f.StringVar(&repo, "repo", "", "dirty Git worktree")
			f.StringVar(&envoy, "to", "", "target Envoy ID")
		}
	} else if op != "envoys" {
		f.StringVar(&id, "run-id", "", "run to control")
		if op == "cancel" {
			f.StringVar(&reason, "reason", "human cancellation", "reason recorded by Axis")
		} else {
			f.Int64Var(&epoch, "epoch", 0, "expected writer epoch")
			f.StringVar(&lease, "lease", "", "current executor lease ID")
			f.StringVar(&summary, "summary", "", "human checkpoint summary")
		}
	}
	// Accept the object first (adopt . --to architect) as well as after flags.
	var pos string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pos = args[0]
		args = args[1:]
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() == 1 && pos == "" {
		pos = f.Arg(0)
	} else if f.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	route := "/api/v1/envoys"
	method := http.MethodGet
	var request io.Reader
	if op != "envoys" {
		method = http.MethodPost
		fields := map[string]any{}
		switch op {
		case "run", "adopt":
			route = "/api/v1/runs"
			if op == "adopt" {
				route = "/api/v1/matters/adopt"
				if repo == "" {
					repo = pos
				}
				if repo != "" {
					abs, err := filepath.Abs(repo)
					if err != nil {
						return err
					}
					fields["repo_path"] = abs
				}
				fields["target_envoy"] = envoy
			} else if pos != "" {
				strategy = pos
			}
			fields["strategy"] = strategy
			fields["run_id"] = id
			fields["matter_id"] = matter
			fields["space_id"] = space
			p := map[string]json.RawMessage{}
			if plan != "" {
				if err := json.Unmarshal([]byte(plan), &p); err != nil || p == nil {
					return errors.New("expected a JSON plan object")
				}
			}
			if goal != "" {
				encoded, err := json.Marshal(goal)
				if err != nil {
					return err
				}
				p["goal"] = encoded
			}
			fields["plan"] = p
		default:
			if id == "" {
				id = pos
			}
			if id == "" {
				return errors.New("missing run ID")
			}
			route = "/api/v1/runs/" + url.PathEscape(id) + "/" + op
			if op == "cancel" {
				fields["reason"] = reason
			} else {
				fields["expected_writer_epoch"] = epoch
				fields["summary"] = summary
				fields["lease_id"] = lease
			}
		}
		if payload != "" {
			if !json.Valid([]byte(payload)) {
				return errors.New("invalid JSON request")
			}
			request = strings.NewReader(payload)
		} else {
			b, err := json.Marshal(fields)
			if err != nil {
				return err
			}
			request = bytes.NewReader(b)
		}
	} else if pos != "" {
		return errors.New("unexpected envoys argument")
	}
	if *socket != "" && *addr != "" {
		return errors.New("choose one control address")
	}
	endpoint := "http://cockpit"
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	sock := *socket
	switch {
	case strings.HasPrefix(*addr, "unix://"):
		sock = strings.TrimPrefix(*addr, "unix://")
	case filepath.IsAbs(*addr):
		sock = *addr
	case *addr != "":
		endpoint = strings.TrimRight(*addr, "/")
	case sock == "":
		sock = defaultSocket
	}
	if sock != "" {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}
	}
	client := http.Client{Transport: tr, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest(method, endpoint+route, request)
	if err != nil {
		return err
	}
	if request != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if err != nil {
			return err
		}
		return fmt.Errorf("%s: %s %s", op, resp.Status, strings.TrimSpace(string(b)))
	}
	_, err = io.Copy(out, resp.Body)
	return err
}
