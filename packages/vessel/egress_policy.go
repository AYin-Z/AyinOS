// Package vessel enforces the capabilities assigned to a dispatched step.
package vessel

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type EgressRank int

const (
	T2Shareable EgressRank = iota
	T1OwnerCloud
	T0TrustedAPI
	T0LocalOnly
)

func (r EgressRank) valid() bool { return r >= T2Shareable && r <= T0LocalOnly }

var (
	rankNames  = [...]string{"T2_SHAREABLE", "T1_OWNER_CLOUD", "T0_TRUSTED_API", "T0_LOCAL_ONLY"}
	identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	errPolicy  = errors.New("invalid Ring-0 egress policy")
)

type providerPolicy struct {
	host           string
	local          bool
	kind, endpoint string
	MaxEgressRank  EgressRank
}

// EgressPolicy is immutable after validation.
type EgressPolicy struct {
	defaultPolicy string
	providers     map[string]providerPolicy
	blocked       map[string]bool
}

func LoadEgressPolicy(path string) (*EgressPolicy, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseEgressPolicy(f)
}

func dnsName(s string) bool {
	if len(s) > 253 || s == "" {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (p *EgressPolicy) blocks(host string) bool {
	if p.blocked[host] {
		return true
	}
	for pattern := range p.blocked {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok && strings.HasPrefix(host, prefix) {
			return true
		}
	}
	return false
}

// ParseEgressPolicy accepts the registry's indentation-based YAML subset.
// Comments occupy whole lines. Aliases, implicit collections, escapes,
// duplicate keys and unsupported fields are errors.
func ParseEgressPolicy(r io.Reader) (*EgressPolicy, error) {
	top := map[string]string{}
	ranks := map[string]string{}
	providers := map[string]map[string]string{}
	p := &EgressPolicy{providers: map[string]providerPolicy{}, blocked: map[string]bool{}}
	var section, id string
	scan := bufio.NewScanner(r)
	for line := 1; scan.Scan(); line++ {
		raw := scan.Text()
		body := strings.TrimLeft(raw, " ")
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		bad := fmt.Errorf("%w at line %d", errPolicy, line)
		if strings.ContainsAny(body, "\t\r") {
			return nil, bad
		}
		indent := len(raw) - len(body)
		if indent == 2 && section == "blocked_hosts" {
			entry, ok := strings.CutPrefix(body, "- ")
			host, valid := scalar(entry)
			if !ok || !valid || !dnsName(strings.TrimSuffix(host, ".*")) || p.blocked[host] {
				return nil, bad
			}
			p.blocked[host] = true
			continue
		}
		key, rest, ok := strings.Cut(body, ":")
		if !ok || !identifier.MatchString(key) {
			return nil, bad
		}
		value := ""
		if rest != "" {
			tail, spaced := strings.CutPrefix(rest, " ")
			value, ok = scalar(tail)
			if !spaced || !ok {
				return nil, bad
			}
		}
		var fields map[string]string
		switch {
		case indent == 0:
			if key == "schema_version" && rest != ` "1.0"` {
				return nil, bad
			}
			section, id, fields = key, "", top
			switch key {
			case "schema_version", "ring_classification", "default_policy":
				if value == "" {
					return nil, bad
				}
			case "egress_ranks", "providers", "blocked_hosts":
				if value != "" {
					return nil, bad
				}
			default:
				return nil, bad
			}
		case indent == 2 && section == "egress_ranks":
			fields = ranks
		case indent == 2 && section == "providers":
			if value != "" || providers[key] != nil {
				return nil, bad
			}
			id = key
			providers[id] = map[string]string{}
			continue
		case indent == 4 && section == "providers" && id != "":
			if key == "max_egress_rank" && rest != " "+value {
				return nil, bad
			}
			switch key {
			case "kind", "max_egress_rank", "endpoint", "tls_sni_pin":
				if value == "" {
					return nil, bad
				}
			default:
				return nil, bad
			}
			fields = providers[id]
		default:
			return nil, bad
		}
		if _, dup := fields[key]; dup {
			return nil, bad
		}
		fields[key] = value
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if len(top) != 6 || top["schema_version"] != "1.0" || top["ring_classification"] != "ring0_human_only" ||
		top["default_policy"] != "fail_closed_deny" || len(ranks) != 4 || len(providers) == 0 ||
		!p.blocked["memos.memtensor.cn"] || !p.blocked["relay.*"] {
		return nil, errPolicy
	}
	for i, name := range rankNames {
		if ranks[fmt.Sprint(i)] != name {
			return nil, errPolicy
		}
	}
	for id, fields := range providers {
		provider, err := parseProvider(fields)
		if err != nil || p.blocks(provider.host) {
			return nil, fmt.Errorf("%w: provider %s", errPolicy, id)
		}
		p.providers[id] = provider
	}
	p.defaultPolicy = top["default_policy"]
	return p, nil
}

func scalar(s string) (string, bool) {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	return s, s != "" && !strings.ContainsAny(s, " \"'#&!{}[],|>\x60\\\t\r")
}

func parseProvider(f map[string]string) (providerPolicy, error) {
	r := f["max_egress_rank"]
	if len(r) != 1 || r[0] < '0' || r[0] > '3' {
		return providerPolicy{}, errPolicy
	}
	p := providerPolicy{kind: f["kind"], endpoint: f["endpoint"], MaxEgressRank: EgressRank(r[0] - '0'), host: f["tls_sni_pin"]}
	switch f["kind"] {
	case "local_loopback":
		u, err := url.Parse(f["endpoint"])
		if err != nil || len(f) != 3 || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || f["endpoint"] != "http://"+u.Host {
			return providerPolicy{}, errPolicy
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return providerPolicy{}, errPolicy
		}
		p.local = true
		return p, nil
	case "official_compliant_direct":
		if p.MaxEgressRank > T0TrustedAPI {
			return providerPolicy{}, errPolicy
		}
	case "owner_cloud":
		if p.MaxEgressRank > T1OwnerCloud {
			return providerPolicy{}, errPolicy
		}
	default:
		return providerPolicy{}, errPolicy
	}
	if !dnsName(p.host) || net.ParseIP(p.host) != nil || f["endpoint"] != "https://"+p.host {
		return providerPolicy{}, errPolicy
	}
	return p, nil
}

// ProviderClearances returns just the configured routing identities and ceilings.
func (p *EgressPolicy) ProviderClearances() map[string]EgressRank {
	out := make(map[string]EgressRank, len(p.providers))
	for id, policy := range p.providers {
		out[id] = policy.MaxEgressRank
	}
	return out
}

// ProviderDeclaration is the public configuration of one validated route.
type ProviderDeclaration struct {
	Endpoint      string     `json:"endpoint"`
	Kind          string     `json:"kind"`
	MaxEgressRank EgressRank `json:"max_egress_rank"`
}

// EgressManifest is a detached, read-only projection of the Ring-0 registry.
type EgressManifest struct {
	BlockedHosts  []string                       `json:"blocked_hosts"`
	DefaultPolicy string                         `json:"default_policy"`
	Providers     map[string]ProviderDeclaration `json:"providers"`
}

func (p *EgressPolicy) Manifest() EgressManifest {
	providers := make(map[string]ProviderDeclaration, len(p.providers))
	for id, policy := range p.providers {
		providers[id] = ProviderDeclaration{policy.endpoint, policy.kind, policy.MaxEgressRank}
	}
	return EgressManifest{slices.Sorted(maps.Keys(p.blocked)), p.defaultPolicy, providers}
}
