package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ApolloF/syncer/internal/store"
)

// syncer-cli, built, against Syncer's API server (with a fake Syncer behind
// it): what a script sees.
func TestCLIEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds syncer-cli")
	}
	if store.LauncherAPIOff() {
		t.Skip("the API is switched off in this user's Syncer settings, so the CLI refuses")
	}
	b := &fakeBackend{fs: []apiFolder{{ID: "hades", Label: "Hades", Sync: true}}}
	name, _ := startTest(t, b)
	dir := t.TempDir()
	exe := filepath.Join(dir, "syncer-cli.exe")
	build := exec.Command("go", "build", "-o", exe, "-ldflags", "-X main.pipeName="+name, "github.com/ApolloF/syncer/cmd/syncer-cli")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	cli := func(args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(exe, args...)
		cmd.Dir = dir
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), out.String(), errOut.String()
	}

	code, out, errOut := cli("folder", "add", "Saves", "--label", "Hades")
	var f apiFolder
	if code != 0 || json.Unmarshal([]byte(out), &f) != nil || f.ID != "hades" || !strings.Contains(out, "\n  \"id\": \"hades\"") {
		t.Errorf("folder add = %d, %q, %q", code, out, errOut)
	}
	if want := "addFolder Hades | " + filepath.Join(dir, "Saves") + " | true"; b.lastCall() != want {
		t.Errorf("backend got %q, want %q", b.lastCall(), want)
	}
	if code, out, _ := cli("help"); code != 0 || !strings.HasPrefix(out, "Usage: syncer-cli") {
		t.Errorf("help = %d, %q", code, out)
	}
	if code, _, errOut := cli("folder", "sync", "zzz", "on"); code != 1 || !strings.Contains(errOut, "unknown folder") {
		t.Errorf("unknown folder = %d, %q", code, errOut)
	}
	if code, _, errOut := cli("pause", "soon"); code != 2 || !strings.Contains(errOut, "isn't a duration") {
		t.Errorf("bad duration = %d, %q", code, errOut)
	}
	if code, out, _ := cli("call", "games"); code != 0 || !strings.Contains(out, `"id": "hades"`) {
		t.Errorf("call games = %d, %q", code, out)
	}
}
