package discover

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ApolloF/syncer/internal/paths"
)

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIsTitleID(t *testing.T) {
	for name, want := range map[string]bool{
		"7952987A": true, "7952987a": true, "00000000": true,
		"7952987": false, "7952987AB": false, "7952987G": false, "": false, "saves": false, "7952 87A": false,
	} {
		if got := IsTitleID(name); got != want {
			t.Errorf("IsTitleID(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestIsRuntimeData(t *testing.T) {
	d := t.TempDir()
	cnf := filepath.Join(d, `CNF\data`)
	mkdirs(t, filepath.Join(cnf, `7952987A\saves`), filepath.Join(cnf, `7952987A\storage`), filepath.Join(cnf, "achievements"))
	vodka := filepath.Join(d, `vodka\data`)
	mkdirs(t, filepath.Join(vodka, `7952987A\Saves`), filepath.Join(vodka, `7952987A\saves.bak-2026-12-13`))
	plain := filepath.Join(d, `Game\saves`)
	mkdirs(t, plain)
	words := filepath.Join(d, "Words")
	mkdirs(t, filepath.Join(words, `profile\saves`), filepath.Join(words, `1234567\saves`))
	noSaves := filepath.Join(d, "NoSaves")
	mkdirs(t, filepath.Join(noSaves, `7952987A\storage`))
	asFile := filepath.Join(d, "AsFile")
	writeStoreFile(t, filepath.Join(asFile, "7952987A", "x"), "")
	writeStoreFile(t, filepath.Join(asFile, "AABBCCDD"), "")
	writeStoreFile(t, filepath.Join(asFile, "1122AABB", "saves"), "a file, not a folder")

	for dir, want := range map[string]bool{
		cnf: true, vodka: true, plain: false, words: false, noSaves: false, asFile: false,
		filepath.Join(d, "missing"): false,
	} {
		if got := IsRuntimeData(dir); got != want {
			t.Errorf("IsRuntimeData(%s) = %v, want %v", dir, got, want)
		}
	}
}

// The folders the runtimes and launchers use are suggested, on their own
// (%APPDATA%\<app>\data) or by the game folder a launcher registered.
func TestRuntimeDataFolders(t *testing.T) {
	roaming, local := t.TempDir(), t.TempDir()
	defer paths.SetRootForTest(paths.Roaming, roaming)()
	defer paths.SetRootForTest(paths.Local, local)()
	vodka := filepath.Join(roaming, `app.skuza.vodka\data`)
	mkdirs(t, filepath.Join(vodka, `7952987A\saves`), filepath.Join(vodka, `7952987A\temp`))
	direct := filepath.Join(local, "SomeRuntime")
	mkdirs(t, filepath.Join(direct, `0A1B2C3D\saves`))
	mkdirs(t, filepath.Join(roaming, `Other\data\profile\saves`), filepath.Join(roaming, `Plain\saves`))

	// A launcher's game folder, outside every root.
	base := filepath.Join(filepath.VolumeName(paths.Root(paths.Home))+`\`, "SyncerRuntimeDataTest")
	cnf := filepath.Join(base, `GTA6\CNF\data`)
	if err := os.MkdirAll(filepath.Join(cnf, `7952987A\saves`), 0o755); err != nil {
		t.Skipf("can't create %s: %v", cnf, err)
	}
	defer os.RemoveAll(base)
	mkdirs(t, filepath.Join(base, `Other\bin`))

	got := runtimeDataFolders([]RegisteredDir{
		{"GTA 6", filepath.Join(base, "GTA6")},           // two levels above the data
		{"GTA 6 again", filepath.Join(base, `GTA6\CNF`)}, // already found
		{"Nothing", filepath.Join(base, "Other")},
		{"Relative", `GTA6`},
		{"Missing", filepath.Join(base, "Missing")},
	}, nil)
	want := []runtimeFound{
		{"GTA 6", cnf},
		{"app.skuza.vodka", vodka},
		{"SomeRuntime", direct},
	}
	// The app folders come in the order the disk lists them: compare as sets.
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("runtimeDataFolders = %v, want %v", got, want)
	}
	byPath := map[string]string{}
	for _, f := range got {
		byPath[strings.ToLower(f.path)] = f.name
	}
	for _, w := range want {
		if byPath[strings.ToLower(w.path)] != w.name {
			t.Errorf("%s: titled %q, want %q", w.path, byPath[strings.ToLower(w.path)], w.name)
		}
	}

	// A folder in skip doesn't come back.
	got = runtimeDataFolders([]RegisteredDir{{"GTA 6", filepath.Join(base, "GTA6")}}, map[string]bool{strings.ToLower(cnf): true})
	for _, f := range got {
		if f.path == cnf {
			t.Errorf("a skipped folder came back: %v", got)
		}
	}

	// Scan suggests them as folders to add: not known, so never added on their own.
	found := map[string]Found{}
	for _, f := range ScanWith(nil, []RegisteredDir{{"GTA 6", filepath.Join(base, "GTA6")}}) {
		found[strings.ToLower(f.Path)] = f
	}
	for _, w := range want {
		f, ok := found[strings.ToLower(w.path)]
		if !ok || f.Name != w.name || !f.RuntimeData || f.Known {
			t.Errorf("ScanWith found %+v for %s, want a suggestion titled %q", f, w.path, w.name)
		}
	}
}
