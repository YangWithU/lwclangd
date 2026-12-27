//go:build !linux

package main

import (
	"errors"
	"strings"
)

var errLinuxOnly = errors.New("lwbench: linux only")

// checkPlatform reports that lwbench measurements are Linux only.
func checkPlatform() error { return errLinuxOnly }

// readProcStatus is unavailable outside Linux.
func readProcStatus(pid int) (procStatus, error) { return procStatus{}, errLinuxOnly }

// wrapCommand rejects CPU pinning outside Linux; the rest of the command is
// passed through unchanged so callers fail on checkPlatform first.
func wrapCommand(name string, args []string, cpus string) (string, []string, error) {
	if strings.TrimSpace(cpus) != "" {
		return "", nil, errLinuxOnly
	}
	return name, args, nil
}
