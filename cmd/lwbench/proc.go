package main

import (
	"strconv"
	"strings"
)

// procStatus holds the memory fields read from /proc/<pid>/status.
type procStatus struct {
	RSSKB int64
	HWMKB int64
}

// parseProcStatus extracts VmRSS and VmHWM (in kB) from the text of
// /proc/<pid>/status. Missing, malformed or negative values are ignored and
// leave the corresponding field at zero. The "kB" suffix is optional.
func parseProcStatus(data []byte) procStatus {
	var st procStatus
	for _, line := range strings.Split(string(data), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key != "VmRSS" && key != "VmHWM" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || v < 0 {
			continue
		}
		if key == "VmRSS" {
			st.RSSKB = v
		} else {
			st.HWMKB = v
		}
	}
	return st
}
