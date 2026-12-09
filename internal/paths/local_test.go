package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckLocal(t *testing.T) {
	// A game's save folder next to its install, on another drive or outside
	// the profile.
	base := filepath.Join(filepath.VolumeName(Root(Home))+`\`, "SyncerCheckLocalTest")
	saves := filepath.Join(base, `Games\GTA6\CNF\data\7952987A\saves`)
	if err := os.MkdirAll(saves, 0o755); err != nil {
		t.Skipf("can't create %s: %v", saves, err)
	}
	defer os.RemoveAll(base)
	if err := CheckLocal(saves); err != nil {
		t.Fatalf("CheckLocal(%s) = %v, want ok", saves, err)
	}
	lib := filepath.Join(base, `Library\steamapps\common`)
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatal(err)
	}

	win := os.Getenv("SystemRoot")
	bad := []string{
		filepath.VolumeName(Root(Home)) + `\`, // a drive
		win,                                   // Windows
		filepath.Join(win, "System32"),        // in Windows
		os.Getenv("ProgramFiles"),             // Program Files itself
		filepath.Dir(Root(Home)),              // C:\Users
		filepath.Join(filepath.Dir(Root(Home)), "Other"), // another user's profile
		Root(Home),                              // the profile
		filepath.Join(Root(Local), "Syncthing"), // sensitive, inside a root
		filepath.Join(base, "Library"),          // holds steamapps
		lib,                                     // steamapps\common
		`\\server\share\saves`,                  // network
		`relative\saves`,                        // not a full path
		filepath.Join(base, `Games\GTA6\saves:stream`), // a stream
	}
	for _, p := range bad {
		if p == "" {
			continue
		}
		if err := CheckLocal(p); err == nil {
			t.Errorf("CheckLocal(%q) = nil, want an error", p)
		}
	}
	// Inside a root it is still CheckSyncable.
	if CheckLocal(Root(Documents)) == nil {
		t.Error("CheckLocal(Documents) = nil, want an error")
	}
}
