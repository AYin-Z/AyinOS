package axis

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type RepositoryBinding struct {
	GitDir        string     `json:"-"`
	SourceSpaceID string     `json:"source_space_id"`
	MinEgressRank EgressRank `json:"min_egress_rank"`
}

// DispatchSelector resolves an actual provider inside the Axis commit fence.
// The host may read its independent policy/health stores, but must never
// call back into the kernel or acquire a lock held across a kernel call.
type DispatchSelector func(context.Context, StrategyReadView, RunInput, string, DispatchStep) (DispatchRoute, error)

type DispatchRoute struct {
	RouteCandidate
	EvolutionID, TreatmentArm string
}

type KernelOptions struct {
	// CgroupRoot is the host sandbox root recorded when reserving subprocess leases.
	CgroupRoot      string
	SelectDispatch  DispatchSelector
	Repositories    map[string]RepositoryBinding
	Profile         InstanceProfile
	DataDir         string
	ProductionRoots []string
	DomainClock     DomainClock
	RuntimeClock    RuntimeMonotonicClock
	RevocationFence RevocationFence
	BeforePromotion func(context.Context, string, EgressRank) error
}

type kernelRequest struct {
	ctx    context.Context
	apply  func(*sql.Tx) error
	result chan error
}

// Kernel serializes control decisions and owns its database until Close.
type Kernel struct {
	cgroupRoot         string
	selectDispatch     DispatchSelector
	repositories       map[string]RepositoryBinding
	db                 *sql.DB
	profile            InstanceProfile
	clock              DomainClock
	runtime            RuntimeMonotonicClock
	bootID, instanceID string
	fence              RevocationFence
	beforePromotion    func(context.Context, string, EgressRank) error
	lock               *os.File

	strategyMu sync.RWMutex
	strategies map[string]OrchestrationStrategy

	delivery sync.RWMutex // orders external byte delivery against authority transitions
	writers  sync.RWMutex // orders PTY input against lease release and writer handoff
	mu       sync.RWMutex
	closed   bool
	requests chan kernelRequest
	done     chan struct{}
	closeErr error
}

func OpenKernel(opts KernelOptions) (*Kernel, error) {
	if err := opts.Profile.ValidateDataDir(opts.DataDir, opts.ProductionRoots...); err != nil {
		return nil, err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil, err
	}
	bootID := strings.TrimSpace(string(boot))
	if bootID == "" {
		return nil, errors.New("missing boot identity")
	}
	instance, err := id()
	if err != nil {
		return nil, err
	}
	if opts.CgroupRoot == "" {
		opts.CgroupRoot = "/sys/fs/cgroup/ayinos"
	}
	k := &Kernel{cgroupRoot: opts.CgroupRoot, selectDispatch: opts.SelectDispatch, repositories: maps.Clone(opts.Repositories), profile: opts.Profile, clock: opts.DomainClock, runtime: opts.RuntimeClock, fence: opts.RevocationFence, beforePromotion: opts.BeforePromotion,
		bootID: bootID, instanceID: instance, requests: make(chan kernelRequest), done: make(chan struct{})}
	if k.clock == nil {
		k.clock = SystemDomainClock{}
	}
	if k.runtime == nil {
		k.runtime = SystemRuntimeMonotonicClock{}
	}
	k.lock, err = lockKernelDir(opts.DataDir)
	if err != nil {
		return nil, err
	}
	if opts.Profile == ProfilePrivateBench {
		k.db, err = sql.Open("sqlite", ":memory:?_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)")
		if err != nil {
			return nil, errors.Join(err, k.lock.Close())
		}
		k.db.SetMaxOpenConns(1)
		if err := migrateAxis(k.db); err != nil {
			return nil, errors.Join(err, k.db.Close(), k.lock.Close())
		}
	} else {
		path := filepath.Join(opts.DataDir, "axis.db")
		if opts.Profile != ProfileProd {
			// Claim a fresh database even if another isolated launcher raced validation.
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return nil, errors.Join(err, k.lock.Close())
			}
			if err = file.Close(); err != nil {
				return nil, errors.Join(err, k.lock.Close())
			}
		}
		ledger, err := Open(path)
		if err != nil {
			return nil, errors.Join(err, k.lock.Close())
		}
		k.db = ledger.db
	}
	k.strategies = make(map[string]OrchestrationStrategy)
	go k.serve()
	return k, nil
}

func (k *Kernel) DomainClock() DomainClock { return k.clock }

func (k *Kernel) Profile() InstanceProfile { return k.profile }

func (k *Kernel) serve() {
	defer close(k.done)
	for req := range k.requests {
		req.result <- k.transaction(req.ctx, req.apply)
	}
}

func (k *Kernel) transaction(ctx context.Context, apply func(*sql.Tx) error) error {
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = apply(tx); err != nil {
		return err
	}
	return tx.Commit()
}

var ErrKernelClosed = errors.New("axis kernel closed")

func (k *Kernel) submit(ctx context.Context, apply func(*sql.Tx) error) error {
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.closed {
		return ErrKernelClosed
	}
	req := kernelRequest{ctx, apply, make(chan error)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case k.requests <- req:
		// Once admitted, return the actual transaction outcome, including on cancellation.
		return <-req.result
	}
}

func (k *Kernel) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.closed {
		k.closed = true
		close(k.requests)
		<-k.done
		k.closeErr = k.db.Close()
		if k.lock != nil {
			k.closeErr = errors.Join(k.closeErr, k.lock.Close())
		}
	}
	return k.closeErr
}

func (k *Kernel) timestamp() string { return k.clock.Now().UTC().Format(time.RFC3339Nano) }

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrTransition
	}
	return nil
}
