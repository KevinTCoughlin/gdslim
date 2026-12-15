//go:build !linux

package sandbox

import (
	"context"
	"fmt"
	"runtime"
	"strings"
)

// Detect returns the runner for -sandbox mode on this machine, and notes
// for the person running the server. Sandboxes and limits are Linux only:
// here commands run as they are.
func Detect(_ context.Context, mode string) (Runner, []string, error) {
	switch mode {
	case Auto, None:
		return Runner{}, nil, nil
	case Bwrap:
		return Runner{}, nil, fmt.Errorf("-sandbox bwrap: bwrap sandboxes are Linux only, and this is %s", runtime.GOOS)
	}
	return Runner{}, nil, fmt.Errorf("-sandbox %q: want one of %s", mode, strings.Join(Modes, ", "))
}

// Watch has no scope to follow on this system.
func (r Runner) Watch(string) func() Usage { return func() Usage { return Usage{} } }
