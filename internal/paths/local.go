package paths

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Custom is the root id published for a save folder outside every known
// root (a game that keeps its saves next to its install, D:\Games\X\saves).
// It never resolves: each PC chooses where that folder is on it, so a peer
// can never name a path here. Stored in shared metadata, so never rename it.
const Custom = "custom"

// CheckLocal rejects a folder the user chose on this PC that must never be
// synced or backed up. Inside the known roots it is CheckSyncable. Outside
// them, which is where some games keep their saves (next to the game, on
// another drive), the folder must still be a single game's folder: not a
// drive, a system folder, a store's game library, another user's profile, a
// folder holding a known root, or anything sensitive, and reached where it
// really is (no junction, symbolic link or short name on the way).
//
// Only for paths decided on this PC: a path from a peer is always checked
// with CheckSyncable, which never accepts a folder outside the roots.
func CheckLocal(abs string) error {
	if !filepath.IsAbs(abs) {
		return errors.New("not a full path")
	}
	abs = filepath.Clean(abs)
	if _, _, ok := Portable(abs); ok {
		return CheckSyncable(abs)
	}
	return checkOutside(abs)
}

var (
	errDrive    = errors.New("a whole drive can't be synced; choose the game's own save folder")
	errSystem   = errors.New("a Windows or program folder can't be synced; choose the game's own save folder")
	errLibrary  = errors.New("a folder holding a store's games can't be synced; choose the game's own save folder")
	errProfile  = errors.New("folders in other users' profiles can't be synced")
	errNetwork  = errors.New("folders on a network share can't be synced")
	errNotThere = errors.New("this folder can't be synced: it isn't reachable where its path says")
)

// checkOutside is CheckLocal for a folder outside every known root.
func checkOutside(abs string) error {
	vol := filepath.VolumeName(abs)
	if vol == "" || strings.HasPrefix(vol, `\\`) {
		return errNetwork
	}
	if trailingDotOrSpace(abs) || hasStream(abs) {
		return errNotSyncable
	}
	base := vol + `\`
	if strings.EqualFold(abs, base) || strings.EqualFold(abs, vol) {
		return errDrive
	}
	// Exactly where it says on disk: no link, short name or other spelling
	// from the drive down.
	rel, _ := within(base, abs)
	if err := checkReal(base, filepath.ToSlash(rel), abs); err != nil {
		if errors.Is(err, ErrLink) {
			return ErrLink
		}
		return errNotThere
	}
	// Other users' profiles (C:\Users\someone) and anything holding a root.
	if h := roots[Home]; h != "" && Within(filepath.Dir(h), abs) {
		return errProfile
	}
	if CheckContainer(abs) != nil || CheckSensitive(abs) != nil {
		return errNotSyncable
	}
	if InSystemDir(abs) {
		return errSystem
	}
	for _, name := range []string{"$Recycle.Bin", "System Volume Information", "Recovery", "Config.Msi"} {
		if Within(filepath.Join(base, name), abs) {
			return errSystem
		}
	}
	if IsLibraryDir(abs) {
		return errLibrary
	}
	return nil
}

type sysDir struct {
	dir    string
	inside bool // also block everything inside it
}

// systemDirs are folders that must never be synced; with inside, neither
// may anything in them. Games do install into Program Files, so only the
// folder itself (and what holds it) is blocked there.
func systemDirs() []sysDir {
	var out []sysDir
	if d, err := windows.GetWindowsDirectory(); err == nil && d != "" {
		out = append(out, sysDir{filepath.Clean(d), true})
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "CommonProgramFiles", "CommonProgramFiles(x86)", "ProgramData"} {
		if d := os.Getenv(env); filepath.IsAbs(d) {
			out = append(out, sysDir{filepath.Clean(d), false})
		}
	}
	return out
}

// InSystemDir reports whether abs is the Windows folder or lies in it, or is
// (or holds) Program Files, Common Files or ProgramData.
func InSystemDir(abs string) bool {
	for _, sys := range systemDirs() {
		if Within(abs, sys.dir) || sys.inside && Within(sys.dir, abs) {
			return true
		}
	}
	return false
}

// IsLibraryDir reports whether abs is (or holds) a store's library folder:
// steamapps, steamapps\common, XboxGames, or a folder with steamapps in it.
func IsLibraryDir(abs string) bool {
	base := strings.ToLower(filepath.Base(abs))
	parent := strings.ToLower(filepath.Base(filepath.Dir(abs)))
	switch {
	case base == "steamapps", base == "common" && parent == "steamapps", base == "xboxgames":
		return true
	}
	for _, sub := range []string{"steamapps", `steamapps\common`} {
		if fi, err := os.Stat(filepath.Join(abs, sub)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}
