package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ApolloF/syncer/internal/features"
	"github.com/ApolloF/syncer/internal/mods"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/syncthing"
)

// Mod support is a setting ("Find installed mods", off by default). While it
// is off, Syncer treats mod folders as a build without mods did: paused and
// left as they are. Turning it on resumes them.

func TestModMethodsRefuseWhileModSupportIsOff(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	if store.LoadSettings().FindMods {
		t.Fatal("mod support is on by default")
	}
	a := &App{}
	for name, err := range map[string]error{
		"AddModFolder":   a.AddModFolder("k"),
		"MakeModSource":  a.MakeModSource("id"),
		"HandOverMods":   a.HandOverMods("id"),
		"ApplyModUpdate": a.ApplyModUpdate("id", ApplyConfirm{}),
		"RollbackMods":   a.RollbackMods("id", "s"),
		"ReleaseModHold": a.ReleaseModHold("id"),
		"PushVortexList": a.PushVortexList("g"),
	} {
		if !errors.Is(err, errModsOff) {
			t.Errorf("%s: err = %v, want errModsOff", name, err)
		}
	}
	if _, err := a.ModUpdatePreview("id"); !errors.Is(err, errModsOff) {
		t.Errorf("ModUpdatePreview: %v", err)
	}
	if _, err := a.RunModAudit("id"); !errors.Is(err, errModsOff) {
		t.Errorf("RunModAudit: %v", err)
	}
	if a.ScanMods(false) != nil || a.VortexShares() != nil || a.ModSnapshots("id") != nil || a.ModAudit("id") != nil {
		t.Error("a view of mods wasn't empty")
	}
}

func TestModSupportOffDoesNotRunMods(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	s := store.Settings{AutoAddMods: true, Mods: map[string]store.ModFolder{"sky-mods": {Kind: "mods"}}}
	// A nil client would panic if either went on to talk to Syncthing.
	if modsTick(context.Background(), nil) {
		t.Error("modsTick did something")
	}
	if got := autoAddMods(context.Background(), nil, s); got != nil {
		t.Errorf("autoAddMods added %v", got)
	}
	if got := modFounds(s); got != nil {
		t.Errorf("modFounds listed %v", got)
	}
}

func TestModSupportHidesModFoldersOnlyWhileOff(t *testing.T) {
	s := store.Settings{Mods: map[string]store.ModFolder{"sky-mods": {}}, Launchers: map[string]string{"sea": "Seaglass"}}
	for id, want := range map[string]bool{"sky-mods": true, "sea": false, "skyrim": false} {
		if got := hiddenFolder(s, id); got != want {
			t.Errorf("off: hiddenFolder(%q) = %v, want %v", id, got, want)
		}
	}
	s.FindMods = true
	if hiddenFolder(s, "sky-mods") {
		t.Error("on: the mod folder is hidden")
	}
}

func TestSavingSettingsTurnsModSupportAndTheLauncherAPIOnAndOff(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	stored := store.Settings{ModsMaxGB: 20}
	s := stored
	applySettingsInput(&s, store.Settings{FindMods: true, ShareVortexMods: true, NoLauncherAPI: true, ModsMaxGB: 50}, stored)
	if !s.FindMods || !s.ShareVortexMods || s.ModsMaxGB != 50 || !s.NoLauncherAPI || s.ModsChanged.IsZero() {
		t.Errorf("on: %+v", s)
	}
	on := s
	applySettingsInput(&s, store.Settings{FindMods: false, ShareVortexMods: true}, on)
	if s.FindMods || s.ShareVortexMods || s.NoLauncherAPI || s.ModsChanged.Before(on.ModsChanged) {
		t.Errorf("off: %+v (the mod options build on mod support; the change is shared)", s)
	}
}

func TestLauncherAPIStaysClosedWhileTurnedOff(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	if !launcherAPIOn(store.LoadSettings()) {
		t.Fatal("the launcher API is off by default")
	}
	if _, err := store.UpdateSettings(func(s *store.Settings) { s.NoLauncherAPI = true }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runAPI() // would serve for a minute
		serveAPI(ctx, &App{})
		close(done)
	}()
	kickAPI() // a change of the setting is looked at again: still off
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the launcher API ran although it is turned off")
	}
}

func TestTurningModSupportOnResumesFrozenModFolders(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.Mods["sky-mods"] = store.ModFolder{Kind: mods.KindStaging}
	}); err != nil {
		t.Fatal(err)
	}
	st, c := newPausingST(t, []string{"sky-mods", "skyrim"}, nil)
	ctx := context.Background()
	if !modsPass(ctx, c) || !slices.Equal(st.changes, []string{"pause sky-mods"}) {
		t.Fatalf("off: changes = %v", st.changes)
	}
	if _, err := store.UpdateSettings(func(s *store.Settings) { s.FindMods = true }); err != nil {
		t.Fatal(err)
	}
	if mods.ManagerRunning(processPaths()) {
		t.Skip("a mod manager runs on this PC: mod folders rightly stay paused")
	}
	st.changes = nil
	if !modsPass(ctx, c) || !slices.Equal(st.changes, []string{"resume sky-mods"}) {
		t.Errorf("on: changes = %v, want the frozen mod folder resumed", st.changes)
	}
	if held := store.LoadState().ModHeld; len(held) != 0 {
		t.Errorf("ModHeld = %v", held)
	}
	st.changes = nil
	if modsPass(ctx, c) || len(st.changes) != 0 {
		t.Errorf("froze again with mod support on: %v", st.changes)
	}
}

// pausingST is a Syncthing with folders that can be paused; it remembers
// every change of "paused" asked for.
type pausingST struct {
	mu      sync.Mutex
	paused  map[string]bool
	refuse  map[string]bool // folders whose change is refused
	lost    map[string]bool // refused folders that were paused all the same
	changes []string        // "pause id" / "resume id"
}

func newPausingST(t *testing.T, running, paused []string) (*pausingST, *syncthing.Client) {
	t.Helper()
	st := &pausingST{paused: map[string]bool{}, refuse: map[string]bool{}, lost: map[string]bool{}}
	for _, id := range running {
		st.paused[id] = false
	}
	for _, id := range paused {
		st.paused[id] = true
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		defer st.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/config/folders":
			var out []map[string]any
			for id, p := range st.paused {
				out = append(out, map[string]any{"id": id, "label": id, "path": `D:\` + id, "paused": p})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/rest/config/folders/"):
			id := strings.TrimPrefix(r.URL.Path, "/rest/config/folders/")
			var body struct{ Paused bool }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if st.refuse[id] {
				if st.lost[id] {
					st.paused[id] = body.Paused
				}
				http.Error(w, "no", http.StatusInternalServerError)
				return
			}
			st.paused[id] = body.Paused
			st.changes = append(st.changes, map[bool]string{true: "pause ", false: "resume "}[body.Paused]+id)
		default:
			_, _ = w.Write([]byte("{}"))
		}
	}))
	t.Cleanup(srv.Close)
	c, err := syncthing.NewAt(strings.TrimPrefix(srv.URL, "http://"), "key")
	if err != nil {
		t.Fatal(err)
	}
	return st, c
}

func freezeSetup(t *testing.T) {
	t.Helper()
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.Mods["sky-mods"] = store.ModFolder{Kind: mods.KindStaging}
		s.Mods["sky-load"] = store.ModFolder{Kind: mods.KindProfiles}
		s.Mods["sky-deployed"] = store.ModFolder{Kind: mods.KindDeployed} // a receiver
	}); err != nil {
		t.Fatal(err)
	}
}

func TestModSupportOffFreezesModFolders(t *testing.T) {
	freezeSetup(t)
	st, c := newPausingST(t, []string{"sky-mods", "sky-load", "sky-lost", "sky-deployed", "skyrim"}, nil)
	st.refuse["sky-load"] = true
	st.refuse["sky-lost"], st.lost["sky-lost"] = true, true
	store.UpdateSettings(func(s *store.Settings) { s.Mods["sky-lost"] = store.ModFolder{Kind: mods.KindStaging} })
	if !freezeMods(context.Background(), c) {
		t.Fatal("nothing frozen")
	}
	slices.Sort(st.changes)
	if got := st.changes; !slices.Equal(got, []string{"pause sky-deployed", "pause sky-mods"}) {
		t.Errorf("changes = %v, want the mod folders paused, receiver included (not the game; sky-load was refused)", got)
	}
	held := store.LoadState().ModHeld
	slices.Sort(held)
	if !slices.Equal(held, []string{"sky-lost", "sky-mods"}) {
		t.Errorf("ModHeld = %v: a frozen folder is recorded (also when the answer was lost), a refused one and a receiver are not", held)
	}
	st.changes = nil
	if freezeMods(context.Background(), c) || len(st.changes) != 0 {
		t.Errorf("froze again: %v", st.changes)
	}
}

func TestModSupportOffNeverResumesFrozenModFolders(t *testing.T) {
	freezeSetup(t)
	st, c := newPausingST(t, nil, []string{"sky-mods", "skyrim"})
	store.UpdateState(func(s *store.State) {
		s.ModHeld = []string{"sky-mods"}
		s.GamePaused = []string{"sky-mods", "skyrim"}
		s.GameHeld = time.Now()
	})
	ctx := context.Background()
	if modsTick(ctx, c) {
		t.Error("modsTick changed something")
	}
	if err := holdSyncWith(ctx, c, false); err != nil { // the game exited
		t.Fatal(err)
	}
	if got := st.changes; !slices.Equal(got, []string{"resume skyrim"}) {
		t.Errorf("after the game exited: %v, want only the game's folder resumed", got)
	}
	// A pause that ends hands it to ModHeld too.
	st.changes = nil
	store.UpdateState(func(s *store.State) { s.PausedFolders = []string{"sky-mods"} })
	if err := syncPause(ctx, c); err != nil {
		t.Fatal(err)
	}
	if len(st.changes) != 0 {
		t.Errorf("after the pause: %v", st.changes)
	}
	if held := store.LoadState().ModHeld; !slices.Equal(held, []string{"sky-mods"}) {
		t.Errorf("ModHeld = %v", held)
	}
}

func TestModSupportOffShowsTheFrozenModsNoticeOnce(t *testing.T) {
	freezeSetup(t)
	a := &App{}
	s, st := store.LoadSettings(), store.LoadState()
	if got := activeNotices(s, st); !slices.Equal(got, []string{noticeModsFrozen}) {
		t.Fatalf("notices = %v", got)
	}
	if err := a.DismissNotice(noticeModsFrozen); err != nil {
		t.Fatal(err)
	}
	if got := activeNotices(s, store.LoadState()); len(got) != 0 {
		t.Errorf("shown again: %v", got)
	}
	if err := a.DismissNotice("whatever"); err == nil {
		t.Error("an unknown notice was accepted")
	}
	// Without mod folders there is nothing to tell.
	if got := activeNotices(store.Settings{}, store.State{}); len(got) != 0 {
		t.Errorf("notices without mod folders: %v", got)
	}
}

func TestModSupportOffFoldersLeavesOutModFolders(t *testing.T) {
	freezeSetup(t)
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.Launchers["sea"] = "Seaglass"
		for _, id := range []string{"sky-mods", "sea", "skyrim"} {
			s.BackupOnly[id] = store.LocalFolder{ID: id, Label: id, Path: `D:\` + id}
		}
	}); err != nil {
		t.Fatal(err)
	}
	got, err := (&App{}).Folders()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"sea", "skyrim"}) {
		t.Errorf("Folders = %v, want the game and the launcher's data, not the mod folder", ids)
	}
}

func TestModSupportOffFreezesNothingItCantRemember(t *testing.T) {
	freezeSetup(t)
	unreadableState(t)
	st, c := newPausingST(t, []string{"sky-mods"}, nil)
	if freezeMods(context.Background(), c) || len(st.changes) != 0 {
		t.Errorf("paused without a record: %v", st.changes)
	}
}

func TestModSupportOffModsLoopFreezes(t *testing.T) {
	freezeSetup(t)
	st, c := newPausingST(t, []string{"sky-mods"}, nil)
	if !modsPass(context.Background(), c) || !slices.Equal(st.changes, []string{"pause sky-mods"}) {
		t.Errorf("changes = %v", st.changes)
	}
}

func TestModSupportOnLeavesFreezingAlone(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.FindMods = true
		s.Mods["sky-mods"] = store.ModFolder{Kind: mods.KindStaging}
	}); err != nil {
		t.Fatal(err)
	}
	c, patched, mu := pauseServer(t, "sky-mods")
	if freezeMods(context.Background(), c) {
		t.Error("freezeMods paused something")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(patched) != 0 {
		t.Errorf("froze with mod support on: %v", patched)
	}
}

func TestModSupportStartsOffAfterUpdating(t *testing.T) {
	t.Cleanup(paths.SetRootForTest(paths.Roaming, t.TempDir()))
	t.Cleanup(paths.SetRootForTest(paths.Local, t.TempDir()))
	stamp := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	// Left over from 0.x: mod support was on.
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		s.FindMods, s.AutoAddMods, s.ShareVortexMods, s.ModsChanged = true, true, true, stamp
	}); err != nil {
		t.Fatal(err)
	}
	resetModSupportOnce()
	s := store.LoadSettings()
	if !s.ModSupportSetting || !s.ModsChanged.Equal(stamp) {
		t.Errorf("not marked, or the reset was stamped (and so shared): %+v", s)
	}
	if want := features.Personal; s.FindMods != want || s.AutoAddMods != want || s.ShareVortexMods != want {
		t.Errorf("after updating: findMods %v autoAdd %v share %v, want all %v", s.FindMods, s.AutoAddMods, s.ShareVortexMods, want)
	}
	// Once only: turning it on again stays on.
	if _, err := store.UpdateSettings(func(s *store.Settings) { s.FindMods = true }); err != nil {
		t.Fatal(err)
	}
	resetModSupportOnce()
	if !store.LoadSettings().FindMods {
		t.Error("mod support was turned off again")
	}
}
