package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"ayinos/axis"
	"ayinos/cmd/internal/registry"
	"ayinos/lens"
	"ayinos/strata"
	"ayinos/vessel"
	"ayinos/web"
)

type providerSentinel interface {
	DestinationClearance(string) (vessel.EgressRank, error)
	ValidateHotSwap(context.Context, string, string) error
	Client(string, string, vessel.EgressRank) *http.Client
}

type application struct {
	piBin                string
	deepSeekEndpoint     string
	localModelEndpoint   string
	piSlots              chan struct{}
	piSteps              sync.Map // lease ID -> piLifetime
	providers            providerConfig
	previewDomain        string
	lifetime             context.Context
	cockpitDB            *sql.DB
	stream               web.StreamHub
	rsi                  *rsiController
	evolutionLogDir      string
	kernel               *axis.Kernel
	offlineHarness       string
	registry             registry.Catalog
	packs                axis.DefaultContextPackAssembler
	control              controlLock
	user                 *strata.Reader
	traces               *lens.Store
	tokens               *vessel.TokenRegistry
	mcp                  *vessel.MCPGateway
	feishu               *liveFeishu
	cockpitOrigin        string
	repositories         map[string]axis.RepositoryBinding
	sentinel             providerSentinel
	sandbox              *vessel.S1Sandbox
	previews             previewRequests
	runDir               string
	cockpit, previewHTTP net.Listener
	servers              []*http.Server
	listeners            []net.Listener
	closeStores          []func() error
	serveErr             chan error
	serving              sync.WaitGroup
	stopHTTP             context.CancelFunc
}

func localListener(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host == "" || host == "localhost" {
		host = "127.0.0.1"
	}
	if !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("expected loopback listen address")
	}
	return net.Listen("tcp", net.JoinHostPort(host, port))
}

func loadRepositoryBindings(file string) (map[string]axis.RepositoryBinding, error) {
	if file == "" {
		return nil, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var raw map[string]struct {
		GitDir string           `json:"git_dir"`
		Source string           `json:"source_space_id"`
		Floor  *axis.EgressRank `json:"min_egress_rank"`
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		return nil, errors.New("invalid repository bindings")
	}
	bindings := make(map[string]axis.RepositoryBinding, len(raw))
	for root, v := range raw {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, err
		}
		if canonical != root || root == "/" || !filepath.IsAbs(root) || v.Source == "" || v.Floor == nil || *v.Floor < 0 || *v.Floor > axis.T0LocalOnly {
			return nil, errors.New("invalid repository binding")
		}
		if !filepath.IsAbs(v.GitDir) || filepath.Clean(v.GitDir) != v.GitDir {
			return nil, fmt.Errorf("register repository %s: git_dir must be a canonical absolute path", root)
		}
		gitDir, err := vessel.ResolveGitDir(canonical)
		if err != nil {
			return nil, fmt.Errorf("register repository %s: %w", canonical, err)
		}
		if gitDir != v.GitDir {
			return nil, fmt.Errorf("register repository %s: Git metadata directory differs from registered git_dir", root)
		}
		bindings[canonical] = axis.RepositoryBinding{GitDir: v.GitDir, SourceSpaceID: v.Source, MinEgressRank: *v.Floor}
	}
	return bindings, nil
}

func start(c config) (_ *application, err error) {
	// Validate the immutable profile before loading any resources. OpenKernel
	// repeats this check while claiming its own data directory.
	if err = c.validateLive(); err != nil {
		return nil, err
	}
	if c.previewDomain == "" {
		c.previewDomain = "localhost"
	}
	if err = c.profile.ValidateDataDir(c.dir); err != nil {
		return nil, err
	}
	if c.sandboxOptions.CgroupRoot == "" {
		root, ok := vessel.DiscoverDelegatedCgroupRoot()
		if !ok {
			root = vessel.DefaultCgroupRoot
		}
		c.sandboxOptions.CgroupRoot = root
	}
	if err := vessel.ValidateCgroupRoot(c.sandboxOptions.CgroupRoot); err != nil {
		return nil, err
	}
	if (c.feishuConfig != nil || c.feishuEnv != "") && (c.profile == axis.ProfileDemo || c.profile == axis.ProfilePrivateBench) {
		return nil, errors.New("Feishu unavailable in offline profile")
	}
	catalog, err := loadRegistry(c.registryDir)
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}
	policy, err := vessel.LoadEgressPolicy(c.policy)
	if err != nil {
		return nil, err
	}
	if c.snapshotDir != "" && c.profile != axis.ProfilePrivateBench || c.cassette != "" && c.profile != axis.ProfileDemo {
		return nil, errors.New("fixture conflicts with instance profile")
	}
	if c.offlineHarness != "" && (c.profile != axis.ProfileEval || !filepath.IsAbs(c.offlineHarness) || filepath.Clean(c.offlineHarness) != c.offlineHarness) {
		return nil, errors.New("offline S1 fixture requires eval profile and absolute executable path")
	}
	a := &application{piSlots: make(chan struct{}, 1), piBin: c.piBin, deepSeekEndpoint: policy.Manifest().Providers[deepSeekRoute].Endpoint, control: make(controlLock, 1), offlineHarness: c.offlineHarness, registry: catalog, runDir: filepath.Join(c.dir, "run"), serveErr: make(chan error, 4)}
	if local := policy.Manifest().Providers["local-gpu"]; local.Kind == "local_loopback" {
		a.localModelEndpoint = local.Endpoint
	}
	a.previewDomain = c.previewDomain
	a.cockpitOrigin = c.cockpitOrigin
	if c.providersEnv != "" {
		a.providers, err = LoadProvidersEnv(c.providersEnv)
		if err != nil {
			return nil, err
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, a.close())
		}
	}()
	if c.profile == axis.ProfileDemo {
		var fixture map[string]string
		if c.cassette != "" {
			data, err := os.ReadFile(c.cassette)
			if err != nil {
				return nil, fmt.Errorf("load cassette fixture: %w", err)
			}
			if err := json.Unmarshal(data, &fixture); err != nil {
				return nil, fmt.Errorf("invalid cassette fixture: %w", err)
			}
		}
		a.sentinel, err = vessel.NewDemoSentinel(policy, a.withRunRank, fixture)
	} else {
		a.sentinel, err = vessel.NewSentinel(policy, string(c.profile), nil, a.withRunRank)
	}
	if err != nil {
		return nil, err
	}
	fence := &sandboxFence{app: a}
	repos, err := loadRepositoryBindings(c.repositoryFile)
	if err != nil {
		return nil, err
	}
	a.repositories = repos
	a.kernel, err = axis.OpenKernel(axis.KernelOptions{CgroupRoot: c.sandboxOptions.CgroupRoot, DomainClock: c.domainClock, SelectDispatch: a.selectDispatch, Repositories: repos, Profile: c.profile, DataDir: c.dir, RevocationFence: fence, BeforePromotion: fence.promote})
	if err != nil {
		return nil, err
	}
	a.closeStores = append(a.closeStores, a.kernel.Close)
	for _, strategy := range []axis.OrchestrationStrategy{axis.SingleAgentStrategy{}, axis.SupervisorDAGStrategy{}} {
		if err := a.kernel.RegisterStrategy(strategy); err != nil {
			return nil, err
		}
	}
	if err := a.kernel.EnsureOwnerSpace(context.Background()); err != nil {
		return nil, err
	}
	a.packs = axis.DefaultContextPackAssembler{Kernel: a.kernel}

	if c.profile == axis.ProfilePrivateBench {
		a.user, err = strata.OpenSnapshot(c.snapshotDir, "user")
		if err != nil {
			return nil, err
		}
		a.closeStores = append(a.closeStores, a.user.Close)
		system, err := strata.OpenSnapshot(c.snapshotDir, "system")
		if err != nil {
			return nil, err
		}
		a.closeStores = append(a.closeStores, system.Close)
		a.traces, err = lens.OpenMemory()
		if err != nil {
			return nil, err
		}
	} else {
		user, system, err := strata.OpenDual(c.dir)
		if err != nil {
			return nil, err
		}
		a.user = user.Reader
		a.closeStores = append(a.closeStores, user.Close, system.Close)
		a.traces, err = lens.Open(filepath.Join(c.dir, "lens.db"))
		if err != nil {
			return nil, err
		}
	}
	a.closeStores = append(a.closeStores, a.traces.Close)
	root, err := filepath.Abs(filepath.Join(c.dir, "worktrees"))
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{root, a.runDir, filepath.Join(a.runDir, "previews")} {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("expected private directory: %s", dir)
		}
	}
	if err := a.initCockpit(c, policy); err != nil {
		return nil, err
	}
	c.sandboxOptions.RetainCgroupUntilRelease = true
	c.sandboxOptions.CgroupPrepared = a.kernel.MarkCgroupPrepared
	a.sandbox, err = vessel.NewS1SandboxWithOptions(root, mountRecorder{a.kernel}, c.sandboxOptions)
	if err != nil {
		return nil, err
	}
	fence.sandbox = a.sandbox
	if err := a.kernel.FailInterruptedChats(context.Background()); err != nil {
		return nil, err
	}
	if err := a.reconcileStaleLeases(context.Background()); err != nil {
		return nil, err
	}
	if err := a.kernel.FailInterruptedApprovals(context.Background()); err != nil {
		return nil, err
	}
	a.tokens = vessel.NewTokenRegistry(a.kernel)
	a.mcp, err = vessel.NewMCPGateway(a.tokens, a.envoyTools())
	if err != nil {
		return nil, err
	}

	a.cockpit, err = localListener(c.listen)
	if err != nil {
		return nil, err
	}
	a.listeners = append(a.listeners, a.cockpit)
	a.previewHTTP, err = localListener(c.previewListen)
	if err != nil {
		return nil, err
	}
	a.listeners = append(a.listeners, a.previewHTTP)
	var localControl net.Listener
	for _, name := range []string{"mcp.sock", "cockpit.sock"} {
		socket := filepath.Join(a.runDir, name)
		if c.profile == axis.ProfileProd {
			if err := removeStaleSocket(socket); err != nil {
				return nil, err
			}
		}
		uds, err := net.Listen("unix", socket)
		if err != nil {
			return nil, err
		}
		a.listeners = append(a.listeners, uds)
		if err := os.Chmod(socket, 0600); err != nil {
			return nil, err
		}
		if name == "cockpit.sock" {
			localControl = uds
		}
	}

	origin := "http://" + a.cockpit.Addr().String()
	if c.cockpitOrigin != "" {
		origin = c.cockpitOrigin
	}
	handlers := []http.Handler{
		web.NewCockpit(web.CockpitConfig{TrustedAccessEmail: c.trustedAccessEmail, MintOwnerSession: a.mintOwnerSession, Stream: &a.stream, DeliverEvent: a.deliverEvent, Origin: origin, Profile: string(c.profile), Orchestration: http.HandlerFunc(a.orchestration), Authorize: a.authorize, Authority: a, PTYInputSink: c.ptyInputSink}),
		web.NewPreview(web.PreviewConfig{Domain: c.previewDomain, CockpitOrigin: origin, Resolve: a.preview}),
		a.mcp, web.LocalCockpit(http.HandlerFunc(a.orchestration)),
	}
	httpCtx, stopHTTP := context.WithCancel(context.Background())
	a.lifetime, a.stopHTTP = httpCtx, stopHTTP
	a.serving.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-httpCtx.Done():
				return
			case <-tick.C:
				if err := a.rsi.EvaluateCanaries(httpCtx); err != nil && httpCtx.Err() == nil {
					log.Printf("evaluate active Ring-2 canaries: %v", err)
				}
			}
		}
	})
	if err := a.startFeishu(httpCtx, c); err != nil {
		return nil, err
	}
	for i, h := range handlers {
		srv := &http.Server{BaseContext: func(net.Listener) context.Context { return httpCtx }, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
		a.servers = append(a.servers, srv)
		listener := a.listeners[i]
		if listener == localControl {
			srv.ConnContext = unixOwnerContext
		}
		a.serving.Go(func() {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				a.serveErr <- err
			}
		})
	}
	return a, nil
}

func (a *application) reconcileStaleLeases(ctx context.Context) error {
	leases, err := a.kernel.ScanStaleLeases(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, lease := range leases {
		if lease.PreviousBoot || lease.Kind != "subprocess" {
			continue
		}
		if lease.CgroupPath == nil || filepath.Base(*lease.CgroupPath) != lease.ID || *lease.CgroupPath != a.sandbox.LeaseCgroupPath(lease.StepID, lease.ID) {
			failures = errors.Join(failures, fmt.Errorf("invalid cgroup for stale lease %s", lease.ID))
			continue
		}
		if lease.State == "reserved" && lease.PreCgroup {
			if _, err := os.Lstat(*lease.CgroupPath); errors.Is(err, os.ErrNotExist) {
				failures = errors.Join(failures, a.kernel.ReleaseLease(ctx, lease.ID, "canceled"))
				continue
			} else if err != nil {
				failures = errors.Join(failures, err)
				continue
			}
		}
		err := a.sandbox.ReconcileStaleCgroup(ctx, *lease.CgroupPath)
		if err == nil {
			err = a.kernel.ReleaseLease(ctx, lease.ID, "canceled")
		}
		if err == nil {
			err = a.sandbox.RetireEmptyCgroup(*lease.CgroupPath)
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("reconcile stale lease %s: %w", lease.ID, err))
		}
	}
	return failures
}

func (a *application) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	if a.stopHTTP != nil {
		a.stopHTTP()
	}
	for _, srv := range a.servers {
		if e := srv.Shutdown(ctx); e != nil {
			err = errors.Join(err, e, srv.Close())
		}
	}
	for _, l := range a.listeners {
		if e := l.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
			err = errors.Join(err, e)
		}
	}
	a.serving.Wait()
	if a.sandbox != nil {
		err = errors.Join(err, a.sandbox.RevokeAdmitted())
	}
	for i := len(a.closeStores) - 1; i >= 0; i-- {
		err = errors.Join(err, a.closeStores[i]())
	}
	return err
}

// Called under the exclusive instance lock in the private run directory.
func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSocket == 0 || st.Uid != uint32(os.Geteuid()) {
		return errors.New("unexpected Unix socket owner or type")
	}
	conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
	if err == nil {
		return errors.Join(errors.New("Unix listener active"), conn.Close())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) {
		return errors.New("Unix socket replaced")
	}
	return os.Remove(path)
}
