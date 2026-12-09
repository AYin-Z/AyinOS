package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ayinos/cmd/internal/registry"
	"ayinos/vessel"
)

const defaultManifestPath = "docs/generated/system-manifest.md"

type workspaceModule struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	TierOne bool   `json:"tier_one"`
}

type systemManifest struct {
	CockpitRoutes        []string                  `json:"cockpit_api_routes"`
	Envoys               []registry.Envoy          `json:"envoys"`
	Modules              []workspaceModule         `json:"modules"`
	RegistryWorkspaceSHA string                    `json:"registry_workspace_sha256"`
	Egress               vessel.EgressManifest     `json:"ring0_egress_policy"`
	Runtime              map[string]string         `json:"runtime"`
	Skills               map[string]registry.Skill `json:"skills"`
}

func inspect(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("inspect", flag.ContinueOnError)
	repo := flags.String("repo", ".", "repository directory")
	asJSON := flags.Bool("json", false, "print canonical JSON")
	export := flags.String("export-docs", "", "write Markdown to path, or - for stdout")
	// flag does not support optional values. Normalize a bare --export-docs
	// before parsing, leaving subsequent options for FlagSet.
	normalized := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--export-docs" || arg == "-export-docs" {
			if i+1 == len(args) || (args[i+1] != "-" && strings.HasPrefix(args[i+1], "-")) {
				arg += "=" + defaultManifestPath
			}
		}
		normalized = append(normalized, arg)
	}
	if err := flags.Parse(normalized); err != nil {
		return err
	}
	if flags.NArg() != 0 || *asJSON && *export != "" {
		return errors.New("usage: ayinos inspect [--repo dir] [--json | --export-docs [path|-]]")
	}
	m, err := compileManifest(*repo)
	if err != nil {
		return err
	}
	if *asJSON {
		// encoding/json sorts map keys. Convert struct fields into object
		// keys as well so nested projections have the same canonical order.
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		var tree map[string]any
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&tree); err != nil {
			return err
		}
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(tree)
	}
	doc := m.markdown()
	if *export == "" || *export == "-" {
		_, err := io.WriteString(out, doc)
		return err
	}
	dest := *export
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(*repo, dest)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	// Publish a complete file even when another reader is running the gate.
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".system-manifest-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(doc); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Chmod(0644); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func compileManifest(repo string) (systemManifest, error) {
	var m systemManifest
	root, err := os.OpenRoot(repo)
	if err != nil {
		return m, err
	}
	defer root.Close()
	files := root.FS()
	if m.Modules, err = workspaceModules(files); err != nil {
		return m, err
	}
	policy, err := vessel.LoadEgressPolicy(filepath.Join(repo, "registry/providers/egress-policy.yaml"))
	if err != nil {
		return m, fmt.Errorf("egress-policy.yaml: %w", err)
	}
	m.Egress = policy.Manifest()
	catalog, err := registry.Read(filepath.Join(repo, "registry"))
	if err != nil {
		return m, err
	}
	m.Envoys, m.Skills = catalog.Envoys, catalog.Skills
	if m.CockpitRoutes, err = cockpitRoutes(files); err != nil {
		return m, err
	}
	if m.Runtime, err = runtimeSettings(files); err != nil {
		return m, err
	}
	m.RegistryWorkspaceSHA, err = registryWorkspaceDigest(files)
	return m, err
}

// Include registry text (including skill bodies) and workspace directives that
// have no table column. Hash relative names and individual content hashes.
func registryWorkspaceDigest(files fs.FS) (string, error) {
	digest := sha256.New()
	add := func(name string) error {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(digest, "%x  %s\n", sha256.Sum256(data), name)
		return err
	}
	if err := add("go.work"); err != nil {
		return "", err
	}
	err := fs.WalkDir(files, "registry", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		// Only declarative sources participate. Editor files, local caches
		// and other checkout-specific artifacts must not affect the digest.
		if strings.HasPrefix(entry.Name(), ".") || (path.Ext(name) != ".md" && path.Ext(name) != ".yaml") {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: expected regular registry file", name)
		}
		return add(name)
	})
	return fmt.Sprintf("%x", digest.Sum(nil)), err
}

func workspaceModules(files fs.FS) ([]workspaceModule, error) {
	data, err := fs.ReadFile(files, "go.work")
	if err != nil {
		return nil, err
	}
	const tierPrefix = "// Tier 1 (zero sibling imports): "
	var tiers []string
	dirs := make(map[string]bool)
	var block string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, tierPrefix); ok {
			if tiers != nil {
				return nil, errors.New("duplicate Tier 1 declaration in go.work")
			}
			tiers = strings.Fields(value)
		}
		body, _, _ := strings.Cut(line, "//")
		fields := strings.Fields(body)
		if len(fields) == 0 {
			continue
		}
		if len(fields) == 1 && fields[0] == ")" {
			block = ""
			continue
		}
		if block == "" && len(fields) == 2 && fields[1] == "(" {
			block = fields[0]
			continue
		}
		dir := strings.TrimSpace(body)
		if block == "" && fields[0] == "use" {
			dir = strings.TrimSpace(strings.TrimPrefix(dir, "use"))
		} else if block != "use" {
			continue
		}
		if strings.HasPrefix(dir, "\"") {
			dir, err = strconv.Unquote(dir)
			if err != nil {
				return nil, err
			}
		}
		dir = path.Clean(dir)
		if !fs.ValidPath(dir) || dirs[dir] {
			return nil, fmt.Errorf("invalid or duplicate workspace module %q", dir)
		}
		dirs[dir] = true
	}
	if block != "" || len(tiers) == 0 || len(dirs) == 0 {
		return nil, errors.New("incomplete go.work workspace or Tier 1 declaration")
	}
	for _, dir := range tiers {
		if !dirs[dir] {
			return nil, fmt.Errorf("Tier 1 module %s missing from workspace", dir)
		}
	}
	var modules []workspaceModule
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		file := path.Join(dir, "go.mod")
		data, err := fs.ReadFile(files, file)
		if err != nil {
			return nil, err
		}
		name := ""
		for _, line := range strings.Split(string(data), "\n") {
			stmt, _, _ := strings.Cut(line, "//")
			if f := strings.Fields(stmt); len(f) == 2 && f[0] == "module" {
				name = strings.Trim(f[1], "\"")
				break
			}
		}
		if name == "" {
			return nil, fmt.Errorf("%s: missing module directive", file)
		}
		modules = append(modules, workspaceModule{name, dir, slices.Contains(tiers, dir)})
	}
	return modules, nil
}

func stringLiteral(expr ast.Expr) (string, error) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", errors.New("expected a literal Cockpit route")
	}
	return strconv.Unquote(lit.Value)
}

func routePatterns(expr ast.Expr, parents []ast.Node) ([]string, error) {
	if id, ok := expr.(*ast.Ident); ok {
		// Resolve the identifier passed to Handle against its enclosing
		// range. Unrelated literals in handlers never become API routes.
		for _, parent := range slices.Backward(parents) {
			loop, ok := parent.(*ast.RangeStmt)
			if !ok {
				continue
			}
			bound, ok := loop.Value.(*ast.Ident)
			if !ok || id.Obj == nil || bound.Obj != id.Obj {
				continue
			}
			values, ok := loop.X.(*ast.CompositeLit)
			if !ok {
				break
			}
			var result []string
			for _, elt := range values.Elts {
				pattern, err := stringLiteral(elt)
				if err != nil {
					return nil, err
				}
				result = append(result, pattern)
			}
			return result, nil
		}
	}
	pattern, err := stringLiteral(expr)
	return []string{pattern}, err
}

func cockpitRoutes(files fs.FS) ([]string, error) {
	const name = "packages/web/cockpit_v2.go"
	data, err := fs.ReadFile(files, name)
	if err != nil {
		return nil, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), name, data, 0)
	if err != nil {
		return nil, err
	}
	functions := map[string]*ast.FuncDecl{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
			functions[fn.Name.Name] = fn
		}
	}
	entry := functions["NewCockpit"]
	if entry == nil || entry.Body == nil || len(entry.Body.List) == 0 {
		return nil, fmt.Errorf("%s: missing NewCockpit", name)
	}
	ret, ok := entry.Body.List[len(entry.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil, fmt.Errorf("%s: cannot identify the returned browser mux", name)
	}
	mux, ok := ret.Results[0].(*ast.Ident)
	if !ok || mux.Obj == nil {
		return nil, fmt.Errorf("%s: expected NewCockpit to return a named mux", name)
	}
	routes := map[string]bool{}
	visited := map[*ast.Object]bool{}
	var collect func(*ast.FuncDecl, *ast.Object) error
	collect = func(fn *ast.FuncDecl, binding *ast.Object) error {
		if visited[binding] {
			return nil
		}
		visited[binding] = true
		var scanErr error
		ast.PreorderStack(fn.Body, nil, func(node ast.Node, stack []ast.Node) bool {
			if _, nested := node.(*ast.FuncLit); nested || scanErr != nil {
				return false
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if receiver, ok := sel.X.(*ast.Ident); ok && receiver.Obj == binding {
					if (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") || len(call.Args) != 2 {
						scanErr = fmt.Errorf("unsupported mux operation %s", sel.Sel.Name)
						return false
					}
					var patterns []string
					patterns, scanErr = routePatterns(call.Args[0], stack)
					if scanErr != nil {
						return false
					}
					for _, pattern := range patterns {
						method, route, ok := strings.Cut(pattern, " ")
						if !ok || method == "" || !strings.HasPrefix(route, "/") {
							scanErr = fmt.Errorf("invalid route %q", pattern)
							break
						}
						if strings.HasPrefix(route, "/api/") {
							routes[pattern] = true
						}
					}
					return false
				}
			}
			// Follow registrations only when the browser mux is actually
			// forwarded. LocalCockpit has its own independent mux.
			for i, arg := range call.Args {
				id, ok := arg.(*ast.Ident)
				if !ok || id.Obj != binding {
					continue
				}
				callee, ok := call.Fun.(*ast.Ident)
				if !ok || functions[callee.Name] == nil {
					scanErr = errors.New("cannot resolve browser mux helper")
					return false
				}
				helper := functions[callee.Name]
				var params []*ast.Ident
				for _, field := range helper.Type.Params.List {
					params = append(params, field.Names...)
				}
				if i >= len(params) || params[i].Obj == nil || helper.Body == nil {
					scanErr = fmt.Errorf("cannot resolve mux parameter of %s", callee.Name)
					return false
				}
				scanErr = collect(helper, params[i].Obj)
				if scanErr != nil {
					return false
				}
			}
			return true
		})
		return scanErr
	}
	if err := collect(entry, mux.Obj); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(routes) == 0 {
		return nil, fmt.Errorf("%s: no browser API routes", name)
	}
	return slices.Sorted(maps.Keys(routes)), nil
}

func runtimeSettings(files fs.FS) (map[string]string, error) {
	const name = "ops/systemd/ayinosd.service"
	data, err := fs.ReadFile(files, name)
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	var section string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\\\n", " "), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
			continue
		}
		if section != "[Service]" {
			continue
		}
		key, val, _ := strings.Cut(line, "=")
		switch key {
		case "Delegate", "DelegateSubgroup":
			settings[key] = val
		case "ExecStart":
			args := strings.Fields(val)
			for i, arg := range args {
				option, value, assigned := strings.Cut(arg, "=")
				switch option {
				case "--listen", "--preview-listen":
					if !assigned && i+1 < len(args) {
						value = args[i+1]
					}
					if _, port, err := net.SplitHostPort(value); err != nil {
						return nil, fmt.Errorf("%s: invalid address for %s: %w", name, option, err)
					} else if _, err := strconv.ParseUint(port, 10, 16); err != nil {
						return nil, fmt.Errorf("%s: invalid port for %s: %w", name, option, err)
					}
					settings[option] = value
				}
			}
		}
	}
	for _, key := range []string{"--listen", "--preview-listen", "Delegate", "DelegateSubgroup"} {
		if settings[key] == "" {
			return nil, fmt.Errorf("%s: missing %s", name, key)
		}
	}
	return settings, nil
}

func (m systemManifest) markdown() string {
	var b strings.Builder
	b.WriteString("# AyinOS Compiled System Manifest\n\n> **DO NOT EDIT.** Regenerate from the repository with `ayinos inspect --export-docs`.\n")
	escape := strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", " ", "\r", " ")
	row := func(cells ...string) {
		for _, cell := range cells {
			b.WriteString("| ")
			b.WriteString(escape.Replace(cell))
			b.WriteString(" ")
		}
		b.WriteString("|\n")
	}
	table := func(title string, columns ...string) {
		b.WriteString("\n## " + title + "\n\n")
		row(columns...)
		row(strings.Fields(strings.Repeat("--- ", len(columns)))...)
	}
	list := func(values []string) string {
		if len(values) == 0 {
			return "—"
		}
		return strings.Join(values, ", ")
	}
	table("Modules & Tier Boundaries", "Module", "Workspace path", "Tier 1 boundary")
	for _, mod := range m.Modules {
		boundary := "—"
		if mod.TierOne {
			boundary = "Zero sibling imports"
		}
		row(mod.Name, mod.Path, boundary)
	}
	table("Ring-0 Egress Policy", "Provider", "Kind", "Endpoint", "Max egress rank")
	for _, id := range slices.Sorted(maps.Keys(m.Egress.Providers)) {
		p := m.Egress.Providers[id]
		row(id, p.Kind, p.Endpoint, strconv.Itoa(int(p.MaxEgressRank)))
	}
	b.WriteString("\nDefault policy `" + m.Egress.DefaultPolicy + "`. Blocked hosts `" + strings.Join(m.Egress.BlockedHosts, "`, `") + "`.\n")
	table("Envoys & IAM Projections", "Envoy", "Default route", "Surface cap", "Max egress rank", "Allowed MCP tools", "Default spaces")
	for _, e := range m.Envoys {
		row(e.Persona.ID, e.Persona.DefaultModelRoute, e.IAM.SurfaceCap, strconv.Itoa(*e.IAM.Rank), list(e.IAM.Tools), list(e.IAM.Spaces))
	}
	table("Declarative Skills", "Skill", "Lifecycle", "Triggers", "Required MCP tools", "Egress floor")
	for _, id := range slices.Sorted(maps.Keys(m.Skills)) {
		s := m.Skills[id]
		row(id, s.Lifecycle, list(s.Triggers), list(s.Tools), strconv.Itoa(*s.Floor))
	}
	table("Cockpit API Routes", "Method", "Browser API path")
	for _, pattern := range m.CockpitRoutes {
		method, route, _ := strings.Cut(pattern, " ")
		row(method, "`"+route+"`")
	}
	table("Runtime Ports & Systemd Delegation", "Unit setting or daemon flag", "Configured value")
	for _, key := range slices.Sorted(maps.Keys(m.Runtime)) {
		row(key, m.Runtime[key])
	}
	b.WriteString("\nRegistry and workspace source digest (SHA-256) `" + m.RegistryWorkspaceSHA + "`.\n")
	return b.String()
}
