package discover

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ApolloF/syncer/internal/paths"
)

// Console runtimes and launchers keep a game's data in <X>\<title ID>\...,
// where the title ID is 8 hex digits and its saves are in a "saves" folder
// (CNF\data\7952987A\saves, %APPDATA%\app.skuza.vodka\data\7952987A\saves).
// The unit to sync is <X>, with the settings and storage next to the saves.

// Limits that keep looking for these folders cheap.
const (
	runtimeDepth       = 2   // levels below a launcher's registered folder
	runtimeMaxVisited  = 500 // folders read per registered folder
	runtimeMaxAppDirs  = 2000
	runtimeDataSubName = "data"
)

// RegisteredDir is a game folder a launcher told Syncer about.
type RegisteredDir struct {
	Title string
	Dir   string
}

// IsTitleID reports whether name is exactly 8 hex digits.
func IsTitleID(name string) bool {
	if len(name) != 8 {
		return false
	}
	for _, r := range name {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// holdsRuntimeData reports whether entries (the children of a folder, found
// at dir) include a title ID folder that has a saves folder.
func holdsRuntimeData(dir string, entries []os.DirEntry) bool {
	for _, e := range entries {
		if !e.IsDir() || !IsTitleID(e.Name()) {
			continue
		}
		sub, err := os.ReadDir(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, s := range sub {
			if s.IsDir() && strings.EqualFold(s.Name(), "saves") {
				return true
			}
		}
	}
	return false
}

// IsRuntimeData reports whether dir is the data folder of a console runtime
// or launcher: it has at least one child named as 8 hex digits that holds a
// "saves" folder (in any case).
func IsRuntimeData(dir string) bool {
	es, err := os.ReadDir(dir)
	return err == nil && holdsRuntimeData(dir, es)
}

// runtimeDataIn lists the runtime data folders at dir: dir itself, or its
// "data" subfolder. es are dir's entries.
func runtimeDataIn(dir string, es []os.DirEntry) []string {
	if holdsRuntimeData(dir, es) {
		return []string{dir}
	}
	for _, e := range es {
		if e.IsDir() && strings.EqualFold(e.Name(), runtimeDataSubName) {
			d := filepath.Join(dir, e.Name())
			if IsRuntimeData(d) {
				return []string{d}
			}
		}
	}
	return nil
}

// findRuntimeData looks for runtime data folders in dir and, down to depth
// levels below it, in its subfolders, reading at most budget folders.
func findRuntimeData(dir string, depth int, budget *int) []string {
	if *budget <= 0 {
		return nil
	}
	*budget--
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	if found := runtimeDataIn(dir, es); len(found) > 0 {
		return found
	}
	if depth == 0 {
		return nil
	}
	var out []string
	for _, e := range es {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, findRuntimeData(filepath.Join(dir, e.Name()), depth-1, budget)...)
		}
	}
	return out
}

// runtimeFound is a runtime data folder worth suggesting, with its title.
type runtimeFound struct{ name, path string }

// runtimeDataFolders finds the runtime data folders to suggest: app folders
// in %APPDATA% and %LOCALAPPDATA% (<app>\data and <app>) and the folders
// launchers registered, with their subfolders to depth 2. Folders paths
// refuses (CheckLocal, as for a folder the user adds by hand) and the ones
// in skip are left out.
func runtimeDataFolders(registered []RegisteredDir, skip map[string]bool) []runtimeFound {
	var out []runtimeFound
	seen := map[string]bool{}
	add := func(name, p string) {
		key := strings.ToLower(filepath.Clean(p))
		if seen[key] || skip[key] || paths.CheckLocal(p) != nil {
			return
		}
		seen[key] = true
		out = append(out, runtimeFound{name, p})
	}
	// Registered folders first: their title is the better name.
	for _, r := range registered {
		if r.Dir == "" || !filepath.IsAbs(r.Dir) {
			continue
		}
		budget := runtimeMaxVisited
		for _, p := range findRuntimeData(filepath.Clean(r.Dir), runtimeDepth, &budget) {
			add(r.Title, p)
		}
	}
	for _, root := range []string{paths.Roaming, paths.Local} {
		base := paths.Root(root)
		if base == "" {
			continue
		}
		es, _ := os.ReadDir(base)
		for i, e := range es {
			if i >= runtimeMaxAppDirs {
				break
			}
			if !e.IsDir() {
				continue
			}
			app := filepath.Join(base, e.Name())
			sub, err := os.ReadDir(app)
			if err != nil {
				continue
			}
			for _, p := range runtimeDataIn(app, sub) {
				add(e.Name(), p)
			}
		}
	}
	return out
}
