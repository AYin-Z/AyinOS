package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type persona struct {
	ID                string   `json:"id"`
	DisplayName       string   `json:"display_name"`
	RolePrompt        string   `json:"role_prompt"`
	DefaultModelRoute string   `json:"default_model_route"`
	PreferredSkills   []string `json:"preferred_skills"`
	ResponseStyle     string   `json:"response_style"`
}
type projection struct {
	SurfaceCap string   `json:"surface_cap"`
	Spaces     []string `json:"default_spaces"`
	Rank       *int     `json:"max_egress_rank"`
	Tools      []string `json:"allowed_mcp_tools"`
}
type skillSkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}
type envoy struct {
	Skipped []skillSkip `json:"skipped_skills,omitempty"`
	Persona persona     `json:"persona"`
	IAM     projection  `json:"iam_projection"`
}
type skill struct {
	ID        string   `json:"id"`
	Lifecycle string   `json:"lifecycle"`
	Tools     []string `json:"required_mcp_tools"`
	Triggers  []string `json:"triggers"`
	Floor     *int     `json:"egress_floor"`
	Body      string   `json:"-"`
}
type registry struct {
	Envoys []envoy `json:"envoys"`
	skills map[string]skill
}

var registryID = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)
var spaceSelector = regexp.MustCompile(`^[a-z][a-z0-9_-]*:([a-zA-Z0-9_.:-]+|\*)$`)

func validNames(values []string, pattern *regexp.Regexp) bool {
	for _, v := range values {
		if !pattern.MatchString(v) {
			return false
		}
	}
	return values != nil
}

var invalidRegistry = errors.New("invalid registry declaration")

// The registry uses two-space mappings, strings, decimal ranks and inline
// string lists. Reject unsupported YAML syntax instead of guessing its type.
func registryString(s string) (string, error) {
	if strings.HasPrefix(s, "\"") {
		v, err := strconv.Unquote(s)
		if err != nil || strings.TrimSpace(v) == "" {
			return "", invalidRegistry
		}
		return v, nil
	}
	if s == "" || strings.ContainsAny(s, "{}[],#&!|\"'\\\t\r") || strings.Contains(s, ": ") || strings.ContainsAny(s[:1], "*-?@>%`") || s == "true" || s == "false" || s == "null" || s == "~" {
		return "", invalidRegistry
	}
	return s, nil
}
func registryValue(s string) (any, error) {
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		result := []string{}
		if body := strings.TrimSpace(s[1 : len(s)-1]); body != "" {
			for _, item := range strings.Split(body, ",") {
				v, err := registryString(strings.TrimSpace(item))
				if err != nil || slices.Contains(result, v) {
					return nil, invalidRegistry
				}
				result = append(result, v)
			}
		}
		return result, nil
	}
	if i, err := strconv.Atoi(s); err == nil && strconv.Itoa(i) == s {
		return i, nil
	}
	return registryString(s)
}
func decodeRegistry(data string, target any) error {
	if !utf8.ValidString(data) || strings.ContainsRune(data, 0) {
		return invalidRegistry
	}
	fields := map[string]any{}
	levels := []map[string]any{fields}
	for i, line := range strings.Split(data, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(trimmed)
		level := indent / 2
		key, tail, ok := strings.Cut(trimmed, ":")
		if !ok || !registryID.MatchString(key) || indent%2 != 0 || level >= len(levels) {
			return fmt.Errorf("line %d: %w", i+1, invalidRegistry)
		}
		levels = levels[:level+1]
		m := levels[level]
		if _, dup := m[key]; dup {
			return fmt.Errorf("duplicate field %s", key)
		}
		if tail == "" {
			child := map[string]any{}
			m[key] = child
			levels = append(levels, child)
			continue
		}
		if !strings.HasPrefix(tail, " ") {
			return invalidRegistry
		}
		v, err := registryValue(strings.TrimSpace(tail))
		if err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		m[key] = v
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(target)
}
func loadRegistry(dir string) (registry, error) {
	var r registry
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	files := root.FS()
	var iam struct {
		Class  string `json:"ring_classification"`
		Envoys map[string]struct {
			IAM projection `json:"iam_projection"`
		} `json:"envoys"`
	}
	load := func(name string, v any) error {
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		if err := decodeRegistry(string(data), v); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	}
	if err := load("iam/envoys.yaml", &iam); err != nil {
		return r, err
	}
	if iam.Class != "ring0_human_only" || len(iam.Envoys) == 0 {
		return r, invalidRegistry
	}
	r.skills = map[string]skill{}
	dirs, err := fs.ReadDir(files, "skills")
	if err != nil {
		return r, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			return r, fmt.Errorf("invalid skill directory %s", d.Name())
		}
		file := path.Join("skills", d.Name(), "SKILL.md")
		data, err := fs.ReadFile(files, file)
		if err != nil {
			return r, err
		}
		text, ok := strings.CutPrefix(string(data), "---\n")
		front, body, end := strings.Cut(text, "\n---\n")
		var s skill
		if !ok || !end || !utf8.Valid(data) || strings.TrimSpace(body) == "" || decodeRegistry(front, &s) != nil || !registryID.MatchString(s.ID) || s.ID != d.Name() || s.Lifecycle != "active" || s.Floor == nil || *s.Floor < 0 || *s.Floor > 3 || !validNames(s.Tools, registryID) || !validNames(s.Triggers, registryID) || len(s.Triggers) == 0 {
			return r, fmt.Errorf("%s: %w", file, invalidRegistry)
		}
		s.Body = body
		r.skills[s.ID] = s
	}
	names, err := fs.Glob(files, "envoys/*.yaml")
	if err != nil {
		return r, err
	}
	if len(names) != len(iam.Envoys) {
		return r, errors.New("persona/IAM set mismatch")
	}
	for _, name := range names {
		var p persona
		if err := load(name, &p); err != nil {
			return r, err
		}
		policy, ok := iam.Envoys[p.ID]
		cap := policy.IAM
		if !ok || !registryID.MatchString(p.ID) || path.Base(name) != p.ID+".yaml" || p.DisplayName == "" || p.RolePrompt == "" || p.DefaultModelRoute == "" || p.ResponseStyle == "" || len(p.PreferredSkills) == 0 || cap.SurfaceCap != "T0_TRUSTED_API" || cap.Rank == nil || *cap.Rank < 0 || *cap.Rank > 2 || len(cap.Spaces) == 0 || !validNames(cap.Spaces, spaceSelector) || !validNames(cap.Tools, registryID) {
			return r, fmt.Errorf("%s: invalid persona or missing IAM projection", name)
		}
		var skipped []skillSkip
		active := make([]string, 0, len(p.PreferredSkills))
		for _, id := range p.PreferredSkills {
			s, ok := r.skills[id]
			if !ok {
				return r, fmt.Errorf("%s: unknown skill %s", name, id)
			}
			for _, tool := range s.Tools {
				if !slices.Contains(cap.Tools, tool) {
					return r, fmt.Errorf("%s: skill %s exceeds IAM tools", name, id)
				}
			}
			if *s.Floor > *cap.Rank {
				skipped = append(skipped, skillSkip{id, "egress_floor_exceeds_max_egress_rank"})
				continue
			}
			active = append(active, id)
		}
		p.PreferredSkills = active
		r.Envoys = append(r.Envoys, envoy{Persona: p, IAM: cap, Skipped: skipped})
	}
	return r, nil
}
