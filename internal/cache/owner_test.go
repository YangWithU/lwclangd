package cache

import (
	"os"
	"path/filepath"
	"testing"
)

func deadPID(t *testing.T) int {
	t.Helper()
	for pid := 1 << 30; pid > 1<<29; pid-- {
		if !IsAlive(pid) {
			return pid
		}
	}
	t.Fatal("no dead pid found")
	return 0
}

func TestIsAlive(t *testing.T) {
	if !IsAlive(os.Getpid()) {
		t.Error("IsAlive(self) = false")
	}
	if IsAlive(deadPID(t)) {
		t.Error("IsAlive(dead) = true")
	}
	if IsAlive(0) || IsAlive(-1) {
		t.Error("IsAlive(non-positive) = true")
	}
}

func TestAcquireOwner(t *testing.T) {
	dir := t.TempDir()
	dead := ownerName(deadPID(t))
	if err := os.WriteFile(filepath.Join(dir, dead), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	release, err := AcquireOwner(dir)
	if err != nil {
		t.Fatalf("AcquireOwner: %v", err)
	}
	own := filepath.Join(dir, ownerName(os.Getpid()))
	if _, err := os.Stat(own); err != nil {
		t.Fatalf("owner file not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, dead)); !os.IsNotExist(err) {
		t.Errorf("dead owner file not cleaned: %v", err)
	}
	if !hasLiveOwner(dir) {
		t.Error("hasLiveOwner = false after AcquireOwner")
	}
	release()
	release()
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Errorf("owner file still present after release: %v", err)
	}
	if hasLiveOwner(dir) {
		t.Error("hasLiveOwner = true after release")
	}
}
