//go:build unix && !linux

package proc

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// startTime returns when the process pid started, as ps(1) says it (to
// the second). A zombie, which has exited but not been waited for, counts
// as gone.
func startTime(pid int) (string, error) {
	ps, err := exec.LookPath("ps")
	if err != nil {
		return "", err
	}
	out, err := exec.Command(ps, "-o", "state=,lstart=", "-p", strconv.Itoa(pid)).Output()
	line := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if line == "" && (err == nil || errors.As(err, &exit)) {
		// ps lists nothing, and exits 1, for a pid no process has.
		return "", errNoProcess
	}
	if err != nil {
		return "", err
	}
	state, start := line, ""
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		state = line[:i]
		start = strings.TrimSpace(line[i:])
	}
	if strings.HasPrefix(state, "Z") || strings.HasPrefix(state, "X") {
		return "", errNoProcess
	}
	if start == "" {
		return "", fmt.Errorf("ps -o state=,lstart= -p %d: unexpected output %q", pid, line)
	}
	return start, nil
}
