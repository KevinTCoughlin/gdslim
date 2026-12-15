//go:build unix && !linux

package proc

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
)

// startTime returns when the process pid started, as ps(1) says it (to
// the second).
func startTime(pid int) (string, error) {
	ps, err := exec.LookPath("ps")
	if err != nil {
		return "", err
	}
	out, err := exec.Command(ps, "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	start := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if start == "" && (err == nil || errors.As(err, &exit)) {
		// ps lists nothing, and exits 1, for a pid no process has.
		return "", errNoProcess
	}
	if err != nil {
		return "", err
	}
	return start, nil
}
