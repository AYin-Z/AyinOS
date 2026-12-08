package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ayinos/axis"
	"ayinos/lens"
)

// The controller is offline when both receipts land. The failure rate at
// restart (1/2) passes; its first persisted prefix (1/1) must still latch.
func TestCanaryRecoversFirstGuardrailBreach(t *testing.T) {
	ctx := t.Context()
	c := testConfig(t, "prod")
	clock := axis.NewVirtualClock(time.Now().UTC())
	c.domainClock = clock
	a, err := start(c)
	requireOK(t, err)
	defer func() {
		if a != nil {
			requireOK(t, a.close())
		}
	}()
	const space = "owner:personal"
	contract := axis.EvolutionContract{EvolutionID: "EVO-prefix", SpaceID: space, Ring: axis.Ring2Declarative, Hypothesis: "choose passing routes", BaselineWindow: "7d", TriggerEvidence: []string{"training"}, TargetSLO: axis.SLOCondition{Metric: "first_pass_rate", Op: ">=", Threshold: .5, MinSampleSize: 2}, GuardrailSLOs: []axis.SLOCondition{{Metric: "crash_or_timeout_rate", Op: "<=", Threshold: .75}}, ObservationWindowHours: 1, CanaryRatio: 1, RollbackTargetRev: "baseline"}
	requireOK(t, a.kernel.CreateMatter(ctx, axis.Matter{ID: "project", Domain: "system.evolution", SpaceID: space, Title: "pilot"}))
	client := socketClient(t, filepath.Join(a.runDir, "cockpit.sock"))
	submit := func(raw []byte, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", "http://unix/api/v1/matters/project/evaluate-ring2", bytes.NewReader(raw))
		requireOK(t, err)
		req.Close = true
		resp, err := client.Do(req)
		requireOK(t, err)
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("expected %d, got %s", status, resp.Status)
		}
	}
	payload, err := json.Marshal(map[string]any{"contract": contract, "diff_summary": "policy", "gate_summary": "verified"})
	requireOK(t, err)
	submit(bytes.Replace(payload, []byte(`"median_latency_ms":0,`), nil, 1), 400)
	submit(bytes.Replace(payload, []byte(`"diff_summary":`), []byte(`"samples":[{"run_id":"fake","first_pass":true}],"diff_summary":`), 1), 400)
	submit(payload, 204)
	for _, id := range []string{"before", "after"} {
		requireOK(t, a.kernel.StartMatterRun(ctx, axis.Matter{ID: id, Domain: "user.task", Title: id, SpaceID: space}, axis.StartRunInput{RunInput: axis.RunInput{MatterID: id, ID: id, Strategy: "single_agent"}, Plan: axis.RunPlan{Goal: "traffic"}}))
	}
	rows, err := a.kernel.CanaryCohorts(ctx, contract.EvolutionID)
	requireOK(t, err)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	client.CloseIdleConnections()
	requireOK(t, a.close())
	a = nil
	writer, err := lens.Open(filepath.Join(c.dir, "lens.db"))
	requireOK(t, err)
	good := `{"first_pass":true,"latency_ms":1,"token_cost":1,"crash_or_timeout":false}`
	for i, row := range rows {
		raw := good
		if i == 0 {
			raw = strings.ReplaceAll(strings.Replace(good, `"first_pass":true`, `"first_pass":false`, 1), `"crash_or_timeout":false`, `"crash_or_timeout":true`)
		}
		requireOK(t, writer.RecordStepSignal(ctx, lens.StepSignal{SignalID: row.RunID, RunID: row.RunID, StepID: row.StepID, ContextBucket: row.SpaceID, ModelRoute: row.ModelRoute, ProxySignalsJSON: json.RawMessage(raw), RecordedAt: clock.Now()}))
	}
	requireOK(t, writer.Close())
	clock.Advance(time.Hour)
	a, err = start(c)
	requireOK(t, err)
	var verdict string
	requireOK(t, a.cockpitDB.QueryRow("SELECT verdict FROM pilot_outcomes WHERE id=?", contract.EvolutionID).Scan(&verdict))
	if verdict != string(axis.SLORolledBack) {
		t.Fatal(verdict)
	}
}
