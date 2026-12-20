package accounts

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A split that leaves the other accounts empty gives the saves to the
// account named as their owner, even when someone else plays on this PC;
// that one's own (empty) folder is put in place afterwards.
func TestSplitOwnerWithEmptyOthers(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.setup() // alice plays here
	ctx := context.Background()
	r := w.splitRecord(alice, bob)
	r.Assign = nil
	r.Owner, r.Fresh = bob, []string{alice}
	if err := Start(ctx, w.env, r); err != nil {
		t.Fatal(err)
	}
	if f := w.st.folders[FolderID(game, bob)]; !samePath(f.Path, w.live) {
		t.Fatalf("bob's folder at %q, want the save folder", f.Path)
	}
	if exists(filepath.Join(VaultDir(w.live, alice, game), "slot1.sav")) {
		t.Error("alice got a copy of bob's saves")
	}
	// Alice plays here: her (empty) folder is put in place.
	if _, err := Apply(ctx, w.env); err != nil {
		t.Fatal(err)
	}
	if f := w.st.folders[FolderID(game, alice)]; !samePath(f.Path, w.live) {
		t.Errorf("alice's folder at %q, want the save folder", f.Path)
	}
	if exists(filepath.Join(w.live, "slot1.sav")) {
		t.Error("bob's saves are still in the save folder")
	}
	if got := readAt(t, filepath.Join(VaultDir(w.live, bob, game), "slot1.sav")); got != "alice slot 1" {
		t.Errorf("bob's slot1 = %q", got)
	}
}

func TestValidRecordOwner(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.setup()
	r := w.splitRecord(alice, bob)
	r.Owner = "cccccc"
	if ValidRecord(r) {
		t.Error("an owner who isn't one of the accounts is valid")
	}
	r.Owner = bob
	if !ValidRecord(r) {
		t.Error("a valid owner is refused")
	}
}

// A switch says what it does, and waits a little for saves Syncthing is
// still bringing in instead of giving up on them right away.
func TestSwitchWaitsForArrivingSaves(t *testing.T) {
	w := newWorld(t)
	alice, bob := w.setup()
	ctx := context.Background()
	if err := Start(ctx, w.env, w.splitRecord(alice, bob)); err != nil {
		t.Fatal(err)
	}
	var said []string
	w.st.need = 3
	w.env.Progress = func(msg string) {
		said = append(said, msg)
		if strings.HasPrefix(msg, "Waiting for Syncthing") {
			w.st.need = 0 // they arrive
		}
	}
	if err := Switch(ctx, w.env, bob); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(said, "Waiting for Syncthing on Stardew Valley…") || !slices.Contains(said, "Moving Stardew Valley…") {
		t.Errorf("progress = %q", said)
	}
	if Load().ActiveID() != bob {
		t.Error("not switched")
	}
}

func TestSwitchGivesUpOnSavesThatDontArrive(t *testing.T) {
	defer func(d time.Duration) { switchWait = d }(switchWait)
	switchWait = 1500 * time.Millisecond
	w := newWorld(t)
	alice, bob := w.setup()
	ctx := context.Background()
	if err := Start(ctx, w.env, w.splitRecord(alice, bob)); err != nil {
		t.Fatal(err)
	}
	w.st.need = 3
	start := time.Now()
	err := Switch(ctx, w.env, bob)
	if err == nil || !strings.Contains(err.Error(), "haven't reached this PC yet") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) < switchWait {
		t.Errorf("gave up after %v", time.Since(start))
	}
	if Load().ActiveID() != alice {
		t.Error("switched without the saves")
	}
}

func TestBusyState(t *testing.T) {
	for state, want := range map[string]bool{"idle": false, "syncing": true, "scanning": true, "sync-preparing": true, "error": false, "": false} {
		if busyState(state) != want {
			t.Errorf("busyState(%q) = %v", state, !want)
		}
	}
}
