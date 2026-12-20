package app

// The API's account, waiting-folder and restore-point methods, served by
// Syncer itself (see appBackend in api.go).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ApolloF/syncer/internal/backup"
	"github.com/ApolloF/syncer/internal/logx"
	"github.com/ApolloF/syncer/internal/meta"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/syncthing"
)

func (b appBackend) splitGame(_ context.Context, id, owner string, emptyOthers bool) error {
	return b.a.splitGame(id, nil, owner, emptyOthers)
}

func (b appBackend) mergeGame(_ context.Context, game, keep string) error {
	return b.a.MergeGame(game, keep)
}

// snapshot saves every file of a folder as a restore point of its own.
func (b appBackend) snapshot(ctx context.Context, id string) (apiSnapshot, error) {
	return b.a.snapshotFolder(ctx, id)
}

// snapshotFolder saves every file of folder id as a pinned restore point,
// to go back to exactly these saves with restore --point. Running backups
// step aside meanwhile.
func (a *App) snapshotFolder(ctx context.Context, id string) (apiSnapshot, error) {
	fs, listErr := backupFolders()
	var f backup.Folder
	found := false
	for _, x := range fs {
		if x.ID == id {
			f, found = x, true
			break
		}
	}
	if !found {
		if listErr != nil {
			return apiSnapshot{}, listErr
		}
		return apiSnapshot{}, errors.New("unknown folder")
	}
	out := apiSnapshot{ID: id}
	err := a.withBusy(busySnapshot, "Saving a restore point of "+cmpOr(f.Label, id)+"…", func(func(string)) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Minute)
		defer cancel()
		n, at, err := backup.SnapshotAll(ctx, historyTarget(), f)
		if err != nil {
			return err
		}
		out.Files = n
		if n > 0 {
			out.At = at.Unix()
			logx.Printf("saved %d file(s) of %s as a restore point (asked for)", n, f.Label)
		}
		return nil
	})
	a.forgetDetails()
	return out, err
}

// waiting lists what the other PCs share that this one doesn't sync.
func (b appBackend) waiting(context.Context) ([]apiWaiting, error) {
	av, err := b.a.Available()
	if err != nil {
		return nil, err
	}
	out := make([]apiWaiting, 0, len(av))
	for _, v := range av {
		out = append(out, apiWaiting{ID: v.ID, Label: v.Label, From: v.From, Path: v.Path, Custom: v.Custom,
			Reason: v.Reason, NeedsOK: (v.Reason == meta.SkipAsk || v.Reason == meta.SkipChoose) && v.Kind != "launcher",
			Kind: v.Kind, SizeGB: v.SizeGB})
	}
	return out, nil
}

func (b appBackend) acceptWaiting(ctx context.Context, id, path, mode string) (apiAccepted, error) {
	r, err := b.a.acceptWaiting(id, path, mode)
	if err != nil {
		return r, err
	}
	fs, _ := b.folders(ctx)
	for _, f := range fs {
		if f.ID == id || samePath(f.Path, r.Folder.Path) {
			r.Folder = f
			break
		}
	}
	return r, nil
}

// acceptWaiting starts syncing a folder another PC shares, at path (""
// for where Syncer would put it). Files already there are kept and synced
// along (mode "merge": a file both PCs changed becomes a conflict), or set
// aside after being saved as a restore point, so the other PC's saves
// arrive as they are (mode "replace"). Without a mode a folder with files
// in it is refused.
func (a *App) acceptWaiting(id, path, mode string) (apiAccepted, error) {
	var out apiAccepted
	c, err := a.client()
	if err != nil {
		return out, err
	}
	ctx, cancel := joinCtx(a.ctxOrBackground())
	defer cancel()
	av, err := meta.Available(ctx, c)
	if err != nil {
		return out, err
	}
	var v meta.Avail
	found := false
	for _, x := range av {
		if x.ID == id {
			v, found = x, true
			break
		}
	}
	switch {
	case !found:
		return out, errors.New("none of your other PCs offers a folder with that id (syncer-cli waiting lists them)")
	case v.Kind != "" || v.Launcher != "":
		return out, errors.New("mod folders and a launcher's own data are added in Syncer's window")
	}
	label := cmpOr(v.Label, v.ID)
	switch {
	case path == "" && v.Root == paths.Custom:
		return out, errChooseFolder
	case path == "":
		path = v.Path
	case v.Root != paths.Custom && v.Path != "" && !samePath(path, v.Path):
		return out, fmt.Errorf("%s's saves go in %s on this PC; give that path (or none)", label, v.Path)
	}
	if !filepath.IsAbs(path) {
		return out, errors.New("give the folder's full path")
	}
	path = filepath.Clean(path)
	if err := paths.CheckLocal(path); err != nil {
		return out, err
	}
	if err := paths.CheckSyncable(path); err != nil {
		return out, err
	}
	_, backupOnly, err := checkNewFolder(path, currentSynced())
	if err != nil {
		return out, err
	}
	files, _, _, _ := listSaves(path)
	if len(files) > 0 && mode == "" {
		return out, fmt.Errorf("%s already has files: replace them (they're kept as a restore point and the other PC's saves come in as they are) or merge them (both are synced; a file both PCs changed becomes a conflict)", path)
	}
	out.Folder = apiFolder{ID: v.ID, Label: label, Path: path, Sync: true, Backup: true, Skipped: []string{}}
	err = a.withBusy(busyAccepting, "Adding "+label+"…", func(say func(string)) error {
		if len(files) > 0 && mode == "replace" {
			say("Saving the files in " + path + " as a restore point…")
			n, at, err := backup.SnapshotAll(ctx, historyTarget(), backup.Folder{ID: v.ID, Label: label, Path: path})
			if err != nil {
				return fmt.Errorf("could not save a restore point first: %w", err)
			}
			if n > 0 {
				out.RestorePoint = at.Unix()
			}
			say("Setting the files in " + path + " aside…")
			aside, err := setAside(path)
			if err != nil {
				return err
			}
			out.SetAside = aside
			logx.Printf("accept %s: %d file(s) saved as a restore point and set aside in %s", label, n, aside)
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		}
		say("Starting to sync " + label + "…")
		if err := a.joinAt(ctx, c, v, label, path, backupOnly); err != nil {
			if out.SetAside != "" {
				return fmt.Errorf("%w (the files that were there are in %s)", err, out.SetAside)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	meta.DoneWaiting(v.ID)
	a.emit("changed")
	return out, nil
}

// joinAt syncs v at path: a folder backed up only here (backupOnly) joins
// the other PC's folder keeping its backup history, as SyncAvailableAt does.
func (a *App) joinAt(ctx context.Context, c *syncthing.Client, v meta.Avail, label, path, backupOnly string) error {
	if backupOnly == "" {
		return a.share(ctx, c, v.ID, label, path, false)
	}
	if _, err := store.UpdateSettings(func(s *store.Settings) {
		lf := s.BackupOnly[backupOnly]
		lf.SyncID = v.ID
		s.BackupOnly[backupOnly] = lf
		delete(s.Ignored, v.ID)
	}); err != nil {
		return err
	}
	return a.SetFolderSync(backupOnly, true)
}

// setAside moves a folder out of the way, into Syncer's own folder when
// it's on the same drive, else next to where it was. Nothing is deleted.
func setAside(p string) (string, error) {
	stamp := time.Now().Format("2006-01-02_150405")
	dir := filepath.Join(paths.AppDir(), "set-aside", stamp)
	if err := os.MkdirAll(dir, 0o755); err == nil {
		dst := filepath.Join(dir, filepath.Base(p))
		if err := os.Rename(p, dst); err == nil {
			return dst, nil
		}
		_ = os.Remove(dir)
	}
	dst := p + ".syncer-set-aside-" + stamp
	if err := os.Rename(p, dst); err != nil {
		return "", fmt.Errorf("could not move the files in %s out of the way (is the game running?): %w", p, err)
	}
	return dst, nil
}

// ctxOrBackground is the app's context, or a background one for code that
// runs before the window has one.
func (a *App) ctxOrBackground() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}
