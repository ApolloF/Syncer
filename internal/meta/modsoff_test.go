package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ApolloF/syncer/internal/mods"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/syncthing"
)

// While mod support is off (the default), a PC leaves its mod folders as
// they are and adds none from other PCs.

func TestModSupportOffDoesNotAdoptModFolders(t *testing.T) {
	s := store.Settings{AutoAddMods: true}
	mod := SharedFolder{ID: "sky-mods", Label: "Skyrim (Vortex mods)", Root: "vortex:skyrimse", Rel: "staging", Kind: mods.KindStaging, ModGame: "skyrimse"}
	if _, reason := Adoptable(mod, s, func(string) bool { return true }, nil); reason != SkipModsOff {
		t.Errorf("mod folder reason = %q, want %q", reason, SkipModsOff)
	}
}

// pubFakeST answers the few calls Reconcile and Available make, with the
// given folders, and remembers the changes asked for.
type pubFakeST struct {
	mu      sync.Mutex
	folders []map[string]any
	changes []string
}

func newPubFakeST(t *testing.T, folders []map[string]any) (*pubFakeST, *syncthing.Client) {
	t.Helper()
	f := &pubFakeST{folders: folders}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		call := r.Method + " " + r.URL.Path
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case call == "GET /rest/system/status":
			reply(map[string]any{"myID": "ME"})
		case call == "GET /rest/config/devices":
			reply([]map[string]any{{"deviceID": "ME"}, {"deviceID": "OTHER"}})
		case call == "GET /rest/config/folders":
			reply(f.folders)
		case r.Method != http.MethodGet:
			f.changes = append(f.changes, call)
		default:
			reply(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	c, err := syncthing.NewAt(strings.TrimPrefix(srv.URL, "http://"), "key")
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func TestModSupportOffLeavesModFoldersAloneInReconcile(t *testing.T) {
	defer paths.SetRootForTest(paths.Roaming, t.TempDir())()
	defer paths.SetRootForTest(paths.Local, t.TempDir())()
	MarkSyncerPC("OTHER")
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.Mods["sky-mods"] = store.ModFolder{Kind: mods.KindStaging, Game: "skyrimse"}
	}); err != nil {
		t.Fatal(err)
	}
	me := []map[string]any{{"deviceID": "ME"}}
	f, c := newPubFakeST(t, []map[string]any{
		{"id": FolderID, "label": "Syncer", "path": Dir(), "type": "sendreceive", "devices": append(me, map[string]any{"deviceID": "OTHER"})},
		{"id": "sky-mods", "label": "Skyrim (Vortex mods)", "path": filepath.Join(t.TempDir(), "mods"), "type": "sendreceive", "devices": me},
	})
	if _, err := Reconcile(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	for _, ch := range f.changes {
		if strings.Contains(ch, "sky-mods") {
			t.Errorf("a mod folder was changed: %s", ch)
		}
	}
	b, err := os.ReadFile(filepath.Join(Dir(), "ME.json"))
	if err != nil {
		t.Fatal(err)
	}
	var df DeviceFile
	if err := json.Unmarshal(b, &df); err != nil || df.Device != "ME" || df.Mods == nil || df.Mods.FindMods {
		t.Errorf("own file = %s (%v): the mod options (mod support off) must be published", b, err)
	}
}
