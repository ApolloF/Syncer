package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/tasks"
)

// The --api helper has no window: what scripts change through it must not
// try to tell one, or Wails would end the process.
func TestHeadlessChangesNeedNoWindow(t *testing.T) {
	roaming := t.TempDir()
	t.Cleanup(paths.SetRootForTest(paths.Roaming, roaming))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir())) // no Syncthing here
	registered, deleted := 0, 0
	oldRegister, oldDelete := registerResumeTask, deleteResumeTask
	registerResumeTask = func(tasks.Spec) error { registered++; return nil }
	deleteResumeTask = func() error { deleted++; return nil }
	t.Cleanup(func() { registerResumeTask, deleteResumeTask = oldRegister, oldDelete })

	a := NewApp()
	a.ctx, a.headless = context.Background(), true
	save := filepath.Join(roaming, "Game", "Saves")
	if err := os.MkdirAll(save, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.AddBackupOnly("Game", save); err != nil {
		t.Fatal(err)
	}
	id := ""
	for k, lf := range store.LoadSettings().BackupOnly {
		if lf.Path == save {
			id = k
		}
	}
	if id == "" {
		t.Fatal("the folder wasn't added")
	}
	if err := a.SetExclusions(id, []string{"*.log"}); err != nil {
		t.Fatal(err)
	}
	if got := store.LoadSettings().Exclude[dismissKey(save)]; !slices.Equal(got, []string{"*.log"}) {
		t.Errorf("skipped = %v", got)
	}
	if err := a.SetFolderBackup(id, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Pause(time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if !store.LoadSettings().Paused() || registered != 1 {
		t.Errorf("paused = %v, resume task registered %d times", store.LoadSettings().Paused(), registered)
	}
	if err := a.Resume(); err != nil {
		t.Fatal(err)
	}
	if store.LoadSettings().Paused() || deleted != 1 {
		t.Errorf("paused = %v, resume task deleted %d times", store.LoadSettings().Paused(), deleted)
	}

	// Without the window's context it stays quiet too.
	a.headless = false
	a.emit("changed")
}
