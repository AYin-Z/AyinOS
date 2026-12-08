package axis

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type InstanceProfile string

const (
	ProfileProd         InstanceProfile = "prod"
	ProfileEval         InstanceProfile = "eval"
	ProfileDemo         InstanceProfile = "demo"
	ProfilePrivateBench InstanceProfile = "private-bench"
)

// ProfileCapabilities is a value snapshot consumed by the launcher and adapters.
type ProfileCapabilities struct {
	ProductionAccess, ExternalActions                        bool
	SyntheticFixtures, CassetteReplay, CassetteRecord, Chaos bool
	FrozenPrivateSnapshot, ApprovedDirectInference           bool
}

func (p InstanceProfile) Capabilities() (ProfileCapabilities, error) {
	switch p {
	case ProfileProd:
		return ProfileCapabilities{ProductionAccess: true, ExternalActions: true, ApprovedDirectInference: true}, nil
	case ProfileEval:
		return ProfileCapabilities{SyntheticFixtures: true, CassetteReplay: true, CassetteRecord: true, Chaos: true}, nil
	case ProfileDemo:
		return ProfileCapabilities{SyntheticFixtures: true, CassetteReplay: true}, nil
	case ProfilePrivateBench:
		return ProfileCapabilities{FrozenPrivateSnapshot: true, ApprovedDirectInference: true}, nil
	default:
		return ProfileCapabilities{}, fmt.Errorf("unknown instance profile %q", p)
	}
}

// ValidateDataDir accepts an existing launcher-owned directory. Isolated instances
// start in an empty private directory. productionRoots adds installation-specific
// roots to the built-in production paths.
func (p InstanceProfile) ValidateDataDir(dir string, productionRoots ...string) error {
	if _, err := p.Capabilities(); err != nil {
		return err
	}
	if dir == "" {
		return errors.New("missing data directory")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected data directory")
	}
	if p == ProfileProd {
		return nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	real, err = filepath.Abs(real)
	if err != nil {
		return err
	}
	if real != abs || info.Mode().Perm()&0077 != 0 {
		return errors.New("isolated profile requires a private directory without aliases")
	}
	for _, root := range append([]string{"/srv/data/ayinos", "/srv/apps/ayinos"}, productionRoots...) {
		if root == "" {
			return errors.New("empty production root")
		}
		canonical, err := filepath.Abs(root)
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
			canonical = resolved
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		rel, err := filepath.Rel(canonical, real)
		if err != nil {
			return err
		}
		if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("isolated profile refuses production root %q", root)
		}
	}
	if _, err := os.Lstat(filepath.Join(real, "secrets")); err == nil {
		return errors.New("isolated profile refuses secrets")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("isolated profile requires an empty data directory")
	}
	return nil
}
