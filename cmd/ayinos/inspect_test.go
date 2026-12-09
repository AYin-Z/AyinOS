package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func inspectCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join("..", "..")
	if err := os.CopyFS(filepath.Join(dir, "registry"), os.DirFS(filepath.Join(repo, "registry"))); err != nil {
		t.Fatal(err)
	}
	modules, err := workspaceModules(os.DirFS(repo))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"go.work", "packages/web/cockpit_v2.go", "ops/systemd/ayinosd.service"}
	for _, mod := range modules {
		names = append(names, filepath.Join(mod.Path, "go.mod"))
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil {
			t.Fatal(err)
		}
		writeInspectFile(t, filepath.Join(dir, name), data)
	}
	return dir
}

func writeInspectFile(t *testing.T, dst string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestInspectExport(t *testing.T) {
	dir := inspectCheckout(t)
	stdout := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := run(append([]string{"inspect", "--repo", dir}, args...), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	md := stdout("--export-docs", "-")
	for _, args := range [][]string{{"--export-docs"}, {"--export-docs"}, {"--export-docs", "other.md"}} {
		if out := stdout(args...); out != "" {
			t.Fatalf("file export wrote %q to stdout", out)
		}
		name := defaultManifestPath
		if len(args) == 2 {
			name = args[1]
		}
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != md {
			t.Fatalf("%s differs from stdout: %v", name, err)
		}
	}
	// A checkout with a different absolute location must give the same result.
	data, err := os.ReadFile(filepath.Join("..", "..", defaultManifestPath))
	if err != nil || string(data) != md {
		t.Fatalf("tracked manifest differs: %v", err)
	}
	if strings.Contains(md, dir) || strings.Contains(md, "/home/") {
		t.Fatal("host path in manifest")
	}
	first := stdout("--json")
	if first != stdout("--json") {
		t.Fatal("unstable JSON")
	}
	var manifest systemManifest
	if err := json.Unmarshal([]byte(first), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Egress.DefaultPolicy != "fail_closed_deny" ||
		!slices.Contains(manifest.Egress.BlockedHosts, "relay.*") ||
		!slices.Contains(manifest.CockpitRoutes, "GET /api/v1/health") ||
		!slices.ContainsFunc(manifest.Modules, func(m workspaceModule) bool { return m.TierOne && m.Name == "ayinos/axis" }) {
		t.Fatal("missing policy, route or boundary")
	}

	// A skill's prose is authoritative even when none of its table cells change.
	skillIDs := slices.Sorted(maps.Keys(manifest.Skills))
	if len(skillIDs) == 0 {
		t.Fatal("no declared skills")
	}
	skillPath := filepath.Join(dir, "registry/skills", skillIDs[0], "SKILL.md")
	skill, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatal(err)
	}
	writeInspectFile(t, skillPath, append(skill, []byte("\nRevised instructions.\n")...))
	if stdout("--export-docs", "-") == md {
		t.Fatal("skill body drift went undetected")
	}
}

func TestInspectReadsSelectedCheckout(t *testing.T) {
	dir := t.TempDir()
	// Use a miniature independent checkout so valid changes to the real
	// declarations do not require updating hardcoded expectations.
	for name, data := range map[string]string{
		"go.work":        "// Tier 1 (zero sibling imports): fixture\nuse ./fixture\n",
		"fixture/go.mod": "module ayinos/fixture\n",
		"registry/envoys/test.yaml": "id: test\ndisplay_name: Fixture\nrole_prompt: Read\nresponse_style: Brief\n" +
			"default_model_route: fixture\npreferred_skills: [sample]\n",
		"registry/iam/envoys.yaml": "ring_classification: ring0_human_only\nenvoys:\n  test:\n    iam_projection:\n" +
			"      surface_cap: T0_TRUSTED_API\n      default_spaces: [fixture:space]\n      max_egress_rank: 1\n      allowed_mcp_tools: [fixture.tool]\n",
		"registry/skills/sample/SKILL.md": "---\nid: sample\nlifecycle: retired\nrequired_mcp_tools: []\ntriggers: [fixture]\negress_floor: 1\n---\nBody\n",
		"registry/providers/egress-policy.yaml": `schema_version: "1.0"
ring_classification: ring0_human_only
default_policy: fail_closed_deny
egress_ranks:
  0: T2_SHAREABLE
  1: T1_OWNER_CLOUD
  2: T0_TRUSTED_API
  3: T0_LOCAL_ONLY
providers:
  fixture-official:
    endpoint: https://example.test
    tls_sni_pin: example.test
    max_egress_rank: 1
    kind: owner_cloud
blocked_hosts:
  - memos.memtensor.cn
  - "relay.*"
`,
		"ops/systemd/ayinosd.service": "[Service]\nExecStart=/fixture/server --listen=127.0.0.1:9999 --preview-listen 127.0.0.1:9998\nDelegate=yes\nDelegateSubgroup=fixture\n",
		"packages/web/cockpit_v2.go":  "package web\nfunc NewCockpit() any { m := newMux(); m.HandleFunc(\"GET /api/fixture\", handler); return m }\n",
	} {
		writeInspectFile(t, filepath.Join(dir, name), []byte(data))
	}
	var out bytes.Buffer
	if err := run([]string{"inspect", "--export-docs", "--repo", dir}, &out); err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join(dir, defaultManifestPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"test | fixture", "fixture.tool", "sample | retired", "fixture-official", "127.0.0.1:9999", "ayinos/fixture"} {
		if !bytes.Contains(doc, []byte(want)) {
			t.Errorf("missing compiled change %q", want)
		}
	}
	if err := os.Remove(filepath.Join(dir, "registry/iam/envoys.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"inspect", "--repo", dir, "--export-docs"}, &out); err == nil {
		t.Fatal("exported incomplete registry")
	}
	current, err := os.ReadFile(filepath.Join(dir, defaultManifestPath))
	if err != nil || !bytes.Equal(doc, current) {
		t.Fatalf("failed compile damaged existing file: %v", err)
	}
}

func TestInspectBrowserRouteReachability(t *testing.T) {
	const src = "package web\n" + `
func NewCockpit() any {
	browser := newMux()
	browser.HandleFunc("GET /api/direct", func() { log("GET /api/decoy") })
	registerOrchestration(browser, handler)
	return browser
}
func registerOrchestration(r *Mux, h Handler) {
	for _, p := range []string{"POST /api/shared", "GET /api/shared"} { r.Handle(p, h) }
}
func LocalCockpit() { mux.Handle("POST /api/private", handler) }
`
	routes := func(code string) ([]string, error) {
		files := fstest.MapFS{"packages/web/cockpit_v2.go": &fstest.MapFile{Data: []byte(code)}}
		return cockpitRoutes(files)
	}
	got, err := routes(src)
	if err != nil || !slices.Equal(got, []string{"GET /api/direct", "GET /api/shared", "POST /api/shared"}) {
		t.Fatalf("routes %v: %v", got, err)
	}
	got, err = routes(strings.Replace(src, "registerOrchestration(browser, handler)", "", 1))
	if err != nil || !slices.Equal(got, []string{"GET /api/direct"}) {
		t.Fatalf("disconnected helper: %v, %v", got, err)
	}
	for _, change := range [][2]string{{"r.Handle(p, h)", "r.Handle(dynamic(), h)"}, {"registerOrchestration(browser, handler)", "other.Register(browser, handler)"}} {
		if _, err := routes(strings.Replace(src, change[0], change[1], 1)); err == nil {
			t.Error("silently accepted unsupported registration")
		}
	}
}
