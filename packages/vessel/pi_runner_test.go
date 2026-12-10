//go:build linux

package vessel

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"ayinos/axis"
)

func TestPiCancellationAndNamespace(t *testing.T) {
	if _, err := os.Stat("/usr/bin/node"); errors.Is(err, os.ErrNotExist) {
		t.Skip("system Node unavailable")
	}
	dir := t.TempDir()
	// The descendant holds an exclusive lock until its namespace is reaped.
	bin := filepath.Join(t.TempDir(), "fixture")
	script := `#!/usr/bin/node
const fs=require("node:fs");
const cp=require("node:child_process");
if (fs.existsSync("/srv/data/ayinos/axis.db")) process.exit(2);
fs.writeFileSync("/step/environment",Object.keys(process.env).sort().join("\n"));
cp.spawn("/usr/bin/flock",["/step/lock","/bin/sh","-c","touch /step/ready; exec sleep 120"],{detached:true});
setInterval(()=>{},60000);
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "synthetic-not-inherited")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	a := PiHarnessAdapter{Binary: bin, Step: PiStep{Directory: dir, Endpoint: "http://" + ln.Addr().String(), Token: "scoped-fixture", Model: "fixture"}}
	h, err := a.Start(ctx, axis.DispatchEnvelope{MatterID: "matter", RunID: "run", StepID: "step", LeaseID: "lease", WriterEpoch: 1, Goal: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err = os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("process did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	vars, err := os.ReadFile(filepath.Join(dir, "environment"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(strings.Split(string(vars), "\n"), []string{"AYINOS_STEP_MCP_URL", "AYINOS_STEP_TOKEN", "HOME", "NO_COLOR", "PATH", "PI_CODING_AGENT_DIR"}) {
		t.Fatal("unexpected Pi environment", string(vars))
	}
	lock, err := os.Open(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("fixture descendant did not hold lock", err)
	}
	if err = h.Cancel(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal("orphan holds fixture lock", err)
	}
}

func TestPiAgentEndReapsLingeringProcess(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fixture")
	script := `#!/bin/sh
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"done"}}'
echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","usage":{"totalTokens":7}}}'
echo '{"type":"agent_end"}'
exec sleep 120
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a := PiHarnessAdapter{Binary: bin, Step: PiStep{Directory: t.TempDir(), Endpoint: "http://127.0.0.1:12345", Model: "fixture"}}
	reply, tokens, err := a.run(ctx, "fixture")
	if err != nil || reply != "done" || tokens != 7 {
		t.Fatal(reply, tokens, err)
	}
}
