//go:build linux

package main

import (
	"fmt"
	"os"
	"strings"
)

// checkPlatform reports whether the Linux-only measurement facilities are
// available.
func checkPlatform() error { return nil }

// readProcStatus reads /proc/<pid>/status and extracts VmRSS/VmHWM.
func readProcStatus(pid int) (procStatus, error) {
	if pid <= 0 {
		return procStatus{}, fmt.Errorf("invalid pid %d", pid)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return procStatus{}, err
	}
	return parseProcStatus(data), nil
}

// wrapCommand applies taskset -c <cpus> around the command when cpus is set.
// It returns the executable name and arguments to pass to exec.Command.
func wrapCommand(name string, args []string, cpus string) (string, []string, error) {
	cpus = strings.TrimSpace(cpus)
	if cpus == "" {
		return name, args, nil
	}
	if _, err := parseCPUCount(cpus); err != nil {
		return "", nil, err
	}
	wrapped := make([]string, 0, len(args)+3)
	wrapped = append(wrapped, "-c", cpus, name)
	wrapped = append(wrapped, args...)
	return "taskset", wrapped, nil
}
