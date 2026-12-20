package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ApolloF/syncer/internal/logx"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/winx"
)

// Stepping aside. A backup, a Google Drive sync or a copy of restore points
// can take many minutes, all of it under the backup lock. Something the user
// waits for (switching account, a restore point taken by hand) asks them to
// step aside with RequestYield: they stop at the next file, let go of the
// lock, wait until every request has ended and then carry on where they
// stopped. Requests are files, so a backup in another Syncer process (the
// scheduled task, the --api helper) sees them too.

// ErrYielded is the cause of a context that was cancelled because something
// asked backups to step aside (see Yieldable).
var ErrYielded = errors.New("paused for a change you are waiting for")

// maxYield is how old a request may be before it no longer counts: an
// operation that asks backups to wait never takes longer (see joinCtx), and a
// request left behind by a crash mustn't hold backups back for good.
const maxYield = 45 * time.Minute

// yieldPoll is how often a running backup looks for requests (a var for tests).
var yieldPoll = 250 * time.Millisecond

var yieldSeq atomic.Int64

func yieldDir() string { return filepath.Join(paths.AppDir(), "backup-yield") }

// RequestYield asks running backups to step aside, and new ones to wait,
// until release is called. Release is safe to call more than once.
func RequestYield() (release func()) {
	dir := yieldDir()
	name := filepath.Join(dir, fmt.Sprintf("%d-%d", os.Getpid(), yieldSeq.Add(1)))
	if err := os.MkdirAll(dir, 0o755); err == nil {
		err = os.WriteFile(name, []byte(time.Now().Format(time.RFC3339)), 0o644)
		if err != nil {
			logx.Printf("backup: ask backups to step aside: %v", err)
		}
	}
	var once sync.Once
	return func() { once.Do(func() { _ = os.Remove(name) }) }
}

// YieldRequested reports whether something waits for backups to step aside.
// Requests of processes that have ended, or older than maxYield, are removed.
func YieldRequested() bool {
	dir := yieldDir()
	es, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	found := false
	for _, e := range es {
		p := filepath.Join(dir, e.Name())
		pidText, _, _ := strings.Cut(e.Name(), "-")
		pid, perr := strconv.Atoi(pidText)
		info, ierr := e.Info()
		if perr != nil || ierr != nil || time.Since(info.ModTime()) > maxYield || (pid != os.Getpid() && !winx.ProcessAlive(pid)) {
			_ = os.Remove(p)
			continue
		}
		found = true
	}
	return found
}

// Yieldable returns a context that is cancelled, with ErrYielded as its
// cause, as soon as something asks backups to step aside (right away when
// something already does). stop ends the
// watch; call it when the work is done.
func Yieldable(ctx context.Context) (yctx context.Context, stop func()) {
	yctx, cancel := context.WithCancelCause(ctx)
	if YieldRequested() {
		cancel(ErrYielded)
		return yctx, func() {}
	}
	poll := yieldPoll // read here: the goroutine may start after a test restores it
	go func() {
		t := time.NewTicker(poll)
		defer t.Stop()
		for {
			select {
			case <-yctx.Done():
				return
			case <-t.C:
				if YieldRequested() {
					cancel(ErrYielded)
					return
				}
			}
		}
	}()
	return yctx, func() { cancel(context.Canceled) }
}

// Yielded reports whether ctx (from Yieldable) stopped to step aside, rather
// than for its parent's sake.
func Yielded(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrYielded)
}

// WaitYield waits until nothing asks backups to step aside any more, or ctx
// ends. It reports whether it had to wait.
func WaitYield(ctx context.Context) bool {
	waited := false
	for YieldRequested() {
		waited = true
		select {
		case <-ctx.Done():
			return waited
		case <-time.After(2 * yieldPoll):
		}
	}
	return waited
}

// Relock takes the backup lock again after stepping aside: once the request
// has ended, whatever made it may still finish with the lock for a moment.
func Relock(ctx context.Context) (func(), error) {
	for {
		WaitYield(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if u, err := lock(); err == nil {
			if !YieldRequested() {
				return u, nil
			}
			u() // asked again meanwhile
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
