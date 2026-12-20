package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ApolloF/syncer/internal/backup"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
)

func TestBusy(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	a := NewApp()
	if op, _ := a.busyOp(); op != "" {
		t.Fatalf("busy before anything started: %q", op)
	}
	say, end := a.beginBusy(busySwitching, "Switching to Sara…")
	if !backup.YieldRequested() {
		t.Error("backups aren't asked to step aside")
	}
	say("Moving Baldur's Gate 3…")
	op, reason := a.busyOp()
	if op != busySwitching || reason != "Moving Baldur's Gate 3…" {
		t.Errorf("busyOp = %q, %q", op, reason)
	}
	// Another process reads the file.
	b, ok := readBusyFile()
	if !ok || b.Op != busySwitching || b.Detail != "Moving Baldur's Gate 3…" || b.PID != os.Getpid() {
		t.Errorf("file = %+v, %v", b, ok)
	}
	end()
	end() // twice is fine
	say("late")
	if op, _ := a.busyOp(); op != "" {
		t.Errorf("still busy after end: %q", op)
	}
	if _, err := os.Stat(busyFile()); !os.IsNotExist(err) {
		t.Error("file left behind")
	}
	if backup.YieldRequested() {
		t.Error("backups still asked to step aside")
	}
}

// A file left by a process that ended doesn't count.
func TestBusyFileOfEndedProcess(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	if err := store.WriteJSON(busyFile(), Busy{Op: busySwitching, Detail: "x", Since: time.Now(), PID: 0x7ffffff0}); err != nil {
		t.Fatal(err)
	}
	if _, ok := currentBusy(); ok {
		t.Error("a dead process's operation counts")
	}
}

func TestSetAside(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	dir := filepath.Join(t.TempDir(), "Larian Studios")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "save.lsv"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := setAside(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the folder is still there")
	}
	if b, err := os.ReadFile(filepath.Join(got, "save.lsv")); err != nil || string(b) != "mine" {
		t.Errorf("set aside in %s: %q, %v", got, b, err)
	}
}
