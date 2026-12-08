//go:build !linux

package axis

import (
	"errors"
	"os"
)

func lockKernelDir(string) (*os.File, error) {
	return nil, errors.New("axis kernel requires Linux boot identity and writer lock")
}
