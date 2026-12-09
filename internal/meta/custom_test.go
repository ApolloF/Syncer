package meta

import (
	"path/filepath"
	"testing"

	"github.com/ApolloF/syncer/internal/accounts"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/syncthing"
)

// A save folder outside the known roots (next to the game on another drive)
// is published without its path, and another PC never adds it by itself: its
// user chooses where it is there.
func TestCustomFolders(t *testing.T) {
	dir := `Z:\Games\GTA6` // checkLocal is stubbed: it needn't exist
	old := checkLocal
	checkLocal = func(p string) error {
		if paths.Within(dir, p) {
			return nil
		}
		return paths.CheckLocal(p)
	}
	defer func() { checkLocal = old }()

	s := store.Settings{Mods: map[string]store.ModFolder{}}
	fs := []syncthing.Folder{
		{ID: "gta6", Label: "GTA 6", Path: filepath.Join(dir, `CNF\data\7952987A\saves`)},
		{ID: "windows", Label: "Windows", Path: `C:\Windows\System32`},
	}
	got := publishable(fs, s, accounts.State{}, "ME", func(string) int64 { return 0 })
	if len(got) != 1 || got[0].ID != "gta6" || got[0].Root != paths.Custom || got[0].Rel != "" {
		t.Fatalf("published %+v, want only gta6 as a custom folder without a path", got)
	}

	yes := func(string) bool { return true }
	sf := SharedFolder{ID: "gta6", Label: "GTA 6", Root: paths.Custom}
	ign := store.Settings{Ignored: map[string]bool{"gta6": true}}
	bo := store.Settings{BackupOnly: map[string]store.LocalFolder{"gta6--pc": {ID: "gta6--pc", SyncID: "gta6"}}}
	withRel := sf
	withRel.Rel = `..\..\Windows`
	for _, c := range []struct {
		name string
		sf   SharedFolder
		s    store.Settings
		want string
	}{
		{"waits for a folder", sf, store.Settings{}, SkipChoose},
		{"removed here", sf, ign, SkipRemoved},
		{"backed up only here", sf, bo, SkipBackupOnly},
		{"a path from the peer", withRel, store.Settings{}, SkipUnsafe},
	} {
		p, reason := Adoptable(c.sf, c.s, yes, nil)
		if reason != c.want || p != "" {
			t.Errorf("%s: Adoptable = %q, %q; want no path and %q", c.name, p, reason, c.want)
		}
	}

	// Two folders that each wait for a folder (no path yet) are both offered.
	av := dropOuter([]Avail{{SharedFolder: sf, Reason: SkipChoose}, {SharedFolder: SharedFolder{ID: "other", Root: paths.Custom}, Reason: SkipChoose}})
	if len(av) != 2 {
		t.Fatalf("dropOuter kept %d, want 2", len(av))
	}
}
