//go:build !unix && !windows

package proc

import "errors"

// startTime can't tell on this system, so every recorded process is taken
// to be running.
func startTime(int) (string, error) { return "", errors.ErrUnsupported }
