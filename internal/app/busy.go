package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ApolloF/syncer/internal/backup"
	"github.com/ApolloF/syncer/internal/logx"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
	"github.com/ApolloF/syncer/internal/winx"
)

// Busy is something Syncer is doing that the user waits for (an account
// switch, say), and what it is at right now. It is kept in a file too, so
// the window shows what the --api helper does and the API reports what the
// window does.
type Busy struct {
	Op     string    `json:"op"`     // one of the busy* ops below
	Detail string    `json:"detail"` // what it is doing right now, in plain words
	Since  time.Time `json:"since"`
	PID    int       `json:"pid"`
}

// The operations Busy.Op names (and the API's status.currentOp).
const (
	busySwitching = "switching"
	busySplitting = "splitting"
	busyMerging   = "merging"
	busySnapshot  = "snapshot"
	busyAccepting = "accepting"
	busyBackingUp = "backingUp" // only in status: a backup isn't a Busy
)

var (
	busyMu  sync.Mutex
	busyNow *Busy // this process's
)

func busyFile() string { return filepath.Join(paths.AppDir(), "busy.json") }

// beginBusy marks Syncer busy with op until end is called; say updates
// what it is doing. Running backups step aside meanwhile (see
// backup.RequestYield): the user is waiting.
func (a *App) beginBusy(op, detail string) (say func(string), end func()) {
	release := backup.RequestYield()
	since := time.Now()
	// Under busyMu throughout, file included: a late say must never write
	// the file again after end removed it.
	ended := false // under busyMu
	publish := func(msg string) (Busy, bool) {
		busyMu.Lock()
		defer busyMu.Unlock()
		if ended {
			return Busy{}, false
		}
		b := Busy{Op: op, Detail: msg, Since: since, PID: os.Getpid()}
		busyNow = &b
		if err := store.WriteJSON(busyFile(), b); err != nil {
			logx.Printf("busy: %v", err)
		}
		return b, true
	}
	if b, ok := publish(detail); ok {
		a.emit("busy", b)
	}
	var once sync.Once
	say = func(msg string) {
		if msg == "" {
			return
		}
		if b, ok := publish(msg); ok {
			a.emit("busy", b)
		}
	}
	end = func() {
		once.Do(func() {
			busyMu.Lock()
			ended = true
			if busyNow != nil && busyNow.Since.Equal(since) {
				busyNow = nil
				if cur, ok := readBusyFile(); ok && cur.PID == os.Getpid() && cur.Since.Equal(since) {
					_ = os.Remove(busyFile())
				}
			}
			busyMu.Unlock()
			release()
			a.emit("busy", nil)
		})
	}
	return say, end
}

func readBusyFile() (Busy, bool) {
	data, err := os.ReadFile(busyFile())
	if err != nil {
		return Busy{}, false
	}
	var b Busy
	if json.Unmarshal(data, &b) != nil || b.Op == "" {
		return Busy{}, false
	}
	return b, true
}

// currentBusy is what Syncer is busy with, in this process or another one.
func currentBusy() (Busy, bool) {
	busyMu.Lock()
	if busyNow != nil {
		b := *busyNow
		busyMu.Unlock()
		return b, true
	}
	busyMu.Unlock()
	b, ok := readBusyFile()
	if !ok || b.PID == os.Getpid() || !winx.ProcessAlive(b.PID) || time.Since(b.Since) > 2*time.Hour {
		return Busy{}, false // left behind by a process that ended
	}
	return b, true
}

// busyView is what the window shows: an operation (or nil).
func busyView() *Busy {
	if b, ok := currentBusy(); ok {
		return &b
	}
	return nil
}

// busyOp names what Syncer is doing right now ("" when nothing) and why it
// may not take on something new right away.
func (a *App) busyOp() (op, reason string) {
	if b, ok := currentBusy(); ok {
		return b.Op, b.Detail
	}
	a.mu.Lock()
	running := a.backingUp
	a.mu.Unlock()
	if running || backup.Running() {
		return busyBackingUp, "A backup is running (it steps aside for account switches)"
	}
	return "", ""
}

// withBusy runs fn as op (see beginBusy), with say telling the window and the
// API what it is doing.
func (a *App) withBusy(op, detail string, fn func(say func(string)) error) error {
	say, end := a.beginBusy(op, detail)
	defer end()
	return fn(say)
}
