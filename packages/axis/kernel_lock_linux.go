package axis

import (
	"errors"
	"os"
	"syscall"
)

// Flock the directory inode so the writer lock has the same lifetime as the FD.
func lockKernelDir(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}
