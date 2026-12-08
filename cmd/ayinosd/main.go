package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"ayinos/axis"
	"ayinos/feishu"
	"ayinos/vessel"
	"ayinos/web"
)

type config struct {
	domainClock                        axis.DomainClock
	feishuEnv, evolutionLogDir         string
	feishuConfig                       *feishu.Config
	offlineHarness                     string
	repositoryFile                     string
	profile                            axis.InstanceProfile
	sandboxOptions                     vessel.S1SandboxOptions
	ptyInputSink                       web.PTYInputSink
	registryDir, snapshotDir, cassette string
	dir, policy, listen, previewListen string
}

func parseArgs(args []string) (config, error) {
	var c config
	flags := flag.NewFlagSet("ayinosd", flag.ContinueOnError)
	profile := flags.String("profile", "prod", "prod | eval | demo | private-bench")
	flags.StringVar(&c.dir, "data-dir", "/srv/data/ayinos", "existing instance data directory")
	flags.StringVar(&c.registryDir, "registry-dir", "", "Envoy, IAM and skill registry directory (default ./registry or <data-dir>/registry)")
	flags.StringVar(&c.offlineHarness, "offline-s1-harness", "", "eval-only fixture executable inside S1 for committed harness commands")
	flags.StringVar(&c.repositoryFile, "adopt-repositories", "", "host-owned JSON map keyed by canonical worktree root, requiring canonical absolute git_dir, source_space_id and min_egress_rank")
	flags.StringVar(&c.sandboxOptions.CgroupRoot, "cgroup-root", "", "lease cgroup v2 root (default: discover systemd delegation, then "+vessel.DefaultCgroupRoot+")")
	flags.StringVar(&c.policy, "egress-policy", "", "Ring-0 policy path")
	flags.StringVar(&c.listen, "listen", "127.0.0.1:8780", "Cockpit loopback address")
	flags.StringVar(&c.previewListen, "preview-listen", "127.0.0.1:8781", "Preview loopback address")
	flags.StringVar(&c.snapshotDir, "snapshot-dir", "", "frozen Strata snapshot directory for private-bench")
	flags.StringVar(&c.cassette, "cassette", "", "offline synthetic response fixture for demo")
	flags.StringVar(&c.feishuEnv, "feishu-env", "", "private Feishu app configuration")
	flags.StringVar(&c.evolutionLogDir, "evolution-log-dir", "", "private Ring-2 audit directory (default <data-dir>/evolution-logs)")
	if err := flags.Parse(args); err != nil {
		return c, err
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
	return c, nil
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
