package main

import "testing"

func TestParseProcStatus(t *testing.T) {
	input := []byte("Name:\tfake\nVmPeak:\t 9999 kB\nVmRSS:\t 1234 kB\nVmHWM:\t 5678 kB\nThreads:\t1\n")
	st := parseProcStatus(input)
	if st.RSSKB != 1234 || st.HWMKB != 5678 {
		t.Fatalf("parseProcStatus = %+v, want RSS=1234 HWM=5678", st)
	}

	missing := parseProcStatus([]byte("Name:\tfake\nVmRSS:\t 42 kB\n"))
	if missing.RSSKB != 42 || missing.HWMKB != 0 {
		t.Errorf("missing VmHWM = %+v, want RSS=42 HWM=0", missing)
	}

	noSuffix := parseProcStatus([]byte("VmRSS: 77\nVmHWM: 88\n"))
	if noSuffix.RSSKB != 77 || noSuffix.HWMKB != 88 {
		t.Errorf("without kB suffix = %+v, want 77/88", noSuffix)
	}

	malformed := parseProcStatus([]byte("VmRSS:\nVmHWM:\tnot-a-number kB\nnonsense line\nVmRSS:\t-5 kB\n"))
	if malformed.RSSKB != 0 || malformed.HWMKB != 0 {
		t.Errorf("malformed input = %+v, want zeros", malformed)
	}

	garbage := parseProcStatus([]byte{0xff, 0xfe, ':', '\n'})
	if garbage.RSSKB != 0 || garbage.HWMKB != 0 {
		t.Errorf("garbage input = %+v, want zeros", garbage)
	}
}
