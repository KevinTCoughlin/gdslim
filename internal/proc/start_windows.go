package proc

import (
	"errors"
	"strconv"
	"syscall"
)

const (
	// processQueryLimitedInformation is PROCESS_QUERY_LIMITED_INFORMATION,
	// which package syscall does not name.
	processQueryLimitedInformation = 0x1000
	// stillActive is STILL_ACTIVE, a running process's exit code.
	stillActive = 259
	// errInvalidParameter is ERROR_INVALID_PARAMETER, OpenProcess's error
	// for a pid no process has.
	errInvalidParameter = syscall.Errno(87)
)

// startTime returns when the process pid started: its creation time. A
// process that has exited, whose pid isn't free while a handle to it is
// open, counts as gone.
func startTime(pid int) (string, error) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if errors.Is(err, errInvalidParameter) {
		return "", errNoProcess
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return "", err
	}
	if code != stillActive {
		return "", errNoProcess
	}
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return strconv.FormatInt(created.Nanoseconds(), 10), nil
}
