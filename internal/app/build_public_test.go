//go:build !personal

package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
)

// The public release has mods (a setting, off by default) and the launcher
// API, but not Google sign-in: its methods stay bound but inert.

func TestPublicBuildRefusesGoogleSignIn(t *testing.T) {
	a := &App{}
	if err := a.SignOutGoogle(); !errors.Is(err, errNotInBuild) {
		t.Errorf("SignOutGoogle: %v", err)
	}
	if _, err := a.SignInGoogle(); !errors.Is(err, errNotInBuild) {
		t.Errorf("SignInGoogle: %v", err)
	}
	if f := buildFeatures(); !f.Mods || f.GoogleSignIn || !f.Launchers || f.Personal {
		t.Errorf("features = %+v", f)
	}
}

func TestPublicBuildBackupWaitsForAFolderAfterGoogleSignIn(t *testing.T) {
	defer paths.SetRootForTest(paths.Roaming, t.TempDir())()
	defer paths.SetRootForTest(paths.Local, t.TempDir())()
	s := store.Settings{BackupBackend: "google"}
	if _, ok := backupTarget(s); ok {
		t.Error("backups have a target although the sign-in is gone")
	}
	if v := googleView(s); !v.Retired || v.Available {
		t.Errorf("googleView = %+v", v)
	}
	if err := googleSync(context.Background(), 0); err != nil {
		t.Errorf("googleSync: %v", err)
	}
	if _, err := store.UpdateSettings(func(s *store.Settings) { s.BackupBackend = "google" }); err != nil {
		t.Fatal(err)
	}
	if _, err := runBackup(context.Background(), nil, nil); !errors.Is(err, errGoogleRetired) {
		t.Errorf("runBackup err = %v, want errGoogleRetired", err)
	}
	if store.LoadState().LastBackup != nil {
		t.Error("a failed backup was recorded: it is just not set up")
	}
	if got := store.LoadSettings().BackupBackend; got != "google" {
		t.Errorf("backend = %q: the stored choice must stay for a build that has the sign-in", got)
	}
	// Choosing a folder, or Google Drive for desktop, takes it from there.
	for name, choose := range map[string]func() error{
		"folder":        func() error { return useBackupFolder(`D:\Backups`) },
		"Drive desktop": (&App{}).UseDriveApp,
	} {
		if _, err := store.UpdateSettings(func(s *store.Settings) { s.BackupBackend = "google" }); err != nil {
			t.Fatal(err)
		}
		if err := choose(); err != nil {
			t.Fatal(err)
		}
		if s := store.LoadSettings(); s.BackupBackend != "" || googleView(s).Retired {
			t.Errorf("%s: backend %q, still retired", name, s.BackupBackend)
		}
	}
}

func TestPublicBuildNotifiesOnceAboutRetiredGoogleBackups(t *testing.T) {
	s := store.Settings{BackupEnabled: true, BackupBackend: "google"}
	var keys []string
	for _, p := range problems(s, store.State{}, nil, nil, nil, nil, time.Now()) {
		keys = append(keys, p.key)
	}
	if !slices.Contains(keys, "once:google-retired") {
		t.Errorf("no notification about the Google sign-in: %v", keys)
	}
	s.BackupBackend = ""
	for _, p := range problems(s, store.State{}, nil, nil, nil, nil, time.Now()) {
		if p.key == "once:google-retired" {
			t.Error("notified although a folder is chosen")
		}
	}
}
