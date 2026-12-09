package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/vessel"
	"ayinos/web"
)

type config struct {
	providersEnv, cockpitOrigin, previewDomain, trustedAccessEmail string
	domainClock                                                    axis.DomainClock
	feishuEnv, evolutionLogDir                                     string
	feishuConfig                                                   *feishu.Config
	piBin, offlineHarness                                          string
	repositoryFile                                                 string
	profile                                                        axis.InstanceProfile
	sandboxOptions                                                 vessel.S1SandboxOptions
	ptyInputSink                                                   web.PTYInputSink
	registryDir, snapshotDir, cassette                             string
	dir, policy, listen, previewListen                             string
}

func parseArgs(args []string) (config, error) {
	var c config
	flags := flag.NewFlagSet("ayinosd", flag.ContinueOnError)
	profile := flags.String("profile", "prod", "prod | eval | demo | private-bench")
	flags.StringVar(&c.dir, "data-dir", "/srv/data/ayinos", "existing instance data directory")
	flags.StringVar(&c.registryDir, "registry-dir", "", "Envoy, IAM and skill registry directory (default ./registry or <data-dir>/registry)")
	flags.StringVar(&c.offlineHarness, "offline-s1-harness", "", "eval-only fixture executable inside S1 for committed harness commands")
	flags.StringVar(&c.piBin, "pi-bin", "", "Pi Envoy executable (prod or eval)")
	flags.StringVar(&c.repositoryFile, "adopt-repositories", "", "host-owned JSON map keyed by canonical worktree root, requiring canonical absolute git_dir, source_space_id and min_egress_rank")
	flags.StringVar(&c.sandboxOptions.CgroupRoot, "cgroup-root", "", "lease cgroup v2 root (default: discover systemd delegation, then "+vessel.DefaultCgroupRoot+")")
	flags.StringVar(&c.policy, "egress-policy", "", "Ring-0 policy path")
	flags.StringVar(&c.listen, "listen", "127.0.0.1:8780", "Cockpit loopback address")
	flags.StringVar(&c.previewListen, "preview-listen", "127.0.0.1:8781", "Preview loopback address")
	flags.StringVar(&c.snapshotDir, "snapshot-dir", "", "frozen Strata snapshot directory for private-bench")
	flags.StringVar(&c.cassette, "cassette", "", "offline synthetic response fixture for demo")
	flags.StringVar(&c.providersEnv, "providers-env", "", "private DeepSeek credentials file")
	flags.StringVar(&c.cockpitOrigin, "cockpit-origin", "", "public HTTPS Cockpit origin")
	flags.StringVar(&c.previewDomain, "preview-domain", "localhost", "base domain for isolated previews")
	flags.StringVar(&c.trustedAccessEmail, "trusted-access-email", "", "owner email verified by the trusted Access tunnel")
	flags.StringVar(&c.feishuEnv, "feishu-env", "", "private Feishu app configuration")
	flags.StringVar(&c.evolutionLogDir, "evolution-log-dir", "", "private Ring-2 audit directory (default <data-dir>/evolution-logs)")
	if err := flags.Parse(args); err != nil {
		return c, err
	}
	var emptyProvider bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "providers-env" && c.providersEnv == "" {
			emptyProvider = true
		}
	})
	if emptyProvider {
		return c, errors.New("providers-env requires a file path")
	}
	if flags.NArg() != 0 {
		return c, errors.New("unexpected daemon argument")
	}
	if c.registryDir == "" {
		c.registryDir = "registry"
		if _, err := os.Lstat(c.registryDir); errors.Is(err, os.ErrNotExist) {
			c.registryDir = filepath.Join(c.dir, "registry")
		} else if err != nil {
			return c, err
		}
	}
	if c.policy == "" {
		c.policy = filepath.Join(c.registryDir, "providers", "egress-policy.yaml")
	}
	c.profile = axis.InstanceProfile(*profile)
	if c.feishuEnv != "" && (c.profile == axis.ProfileDemo || c.profile == axis.ProfilePrivateBench) {
		return c, errors.New("Feishu unavailable in offline profile")
	}
	err := c.validateLive()
	return c, err
}

func run(ctx context.Context, args []string) error {
	c, err := parseArgs(args)
	if err != nil {
		return err
	}
	a, err := start(c)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Cockpit http://%s, Preview %s\n", a.cockpit.Addr(), a.previewHTTP.Addr())
	select {
	case <-ctx.Done():
	case err = <-a.serveErr:
	}
	return errors.Join(err, a.close())
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var dnsLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validDomain(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}
func (c *config) validateLive() error {
	if c.piBin != "" {
		if c.profile == axis.ProfileDemo || c.profile == axis.ProfilePrivateBench {
			return errors.New("Pi unavailable in offline profile")
		}
		p, err := filepath.Abs(c.piBin)
		if err != nil {
			return err
		}
		p, err = filepath.EvalSymlinks(p)
		if err != nil {
			return err
		}
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
			return errors.New("pi-bin requires an executable regular file")
		}
		if err := syscall.Access(p, 1); err != nil {
			return err
		}
		c.piBin = p
	}
	if c.providersEnv != "" && (c.profile == axis.ProfileDemo || c.profile == axis.ProfilePrivateBench) {
		return errors.New("live providers unavailable in offline profile")
	}
	if c.previewDomain != "" && !validDomain(c.previewDomain) {
		return errors.New("invalid preview domain")
	}
	c.previewDomain = strings.ToLower(c.previewDomain)
	if c.cockpitOrigin != "" {
		u, err := url.Parse(c.cockpitOrigin)
		if err != nil || u.Scheme != "https" || u.User != nil || c.cockpitOrigin != "https://"+u.Host || !(validDomain(u.Hostname()) || net.ParseIP(u.Hostname()) != nil) || strings.HasSuffix(u.Host, ":") {
			return errors.New("expected HTTPS Cockpit origin")
		}
		if strings.HasPrefix(u.Host, "[") && net.ParseIP(u.Hostname()) == nil {
			return errors.New("invalid IP literal in Cockpit origin")
		}
		if u.Port() != "" {
			n, err := strconv.Atoi(u.Port())
			if err != nil || n < 1 || n > 65535 {
				return errors.New("invalid Cockpit port")
			}
		}
		host := strings.ToLower(u.Host)
		c.cockpitOrigin = "https://" + strings.TrimSuffix(host, ":443")
		domain := c.previewDomain
		if domain == "" {
			domain = "localhost"
		}
		if strings.HasSuffix(strings.ToLower(u.Hostname()), ".preview."+strings.ToLower(domain)) {
			return errors.New("cockpit cannot share a preview origin")
		}
	}
	if c.trustedAccessEmail != "" {
		host, port, err := net.SplitHostPort(c.listen)
		addr, e := mail.ParseAddress(c.trustedAccessEmail)
		if err != nil || port != "8780" || !(host == "" || host == "localhost" || net.ParseIP(host).IsLoopback()) || c.profile != axis.ProfileProd || c.cockpitOrigin == "" || e != nil || addr.Address != c.trustedAccessEmail {
			return errors.New("trusted Access requires a single email, production HTTPS origin and loopback port 8780")
		}
	}
	return nil
}
