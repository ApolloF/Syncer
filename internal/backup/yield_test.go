package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestYieldRequests(t *testing.T) {
	if YieldRequested() {
		t.Fatal("a request before any was made")
	}
	release := RequestYield()
	if !YieldRequested() {
		t.Fatal("request not seen")
	}
	release()
	release() // twice is fine
	if YieldRequested() {
		t.Fatal("request seen after release")
	}
	// A request of a process that is gone doesn't count, and is cleaned up.
	dead := filepath.Join(yieldDir(), fmt.Sprintf("%d-1", 0x7ffffff0))
	write(t, dead, "x")
	if YieldRequested() {
		t.Error("a dead process's request counts")
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Error("a dead process's request is left behind")
	}
	// So does one that is too old.
	old := filepath.Join(yieldDir(), fmt.Sprintf("%d-999", os.Getpid()))
	write(t, old, "x")
	past := time.Now().Add(-2 * maxYield)
	_ = os.Chtimes(old, past, past)
	if YieldRequested() {
		t.Error("an old request counts")
	}
}

func TestYieldable(t *testing.T) {
	defer func(d time.Duration) { yieldPoll = d }(yieldPoll)
	yieldPoll = 10 * time.Millisecond
	ctx, stop := Yieldable(context.Background())
	defer stop()
	release := RequestYield()
	defer release()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not cancelled by a request")
	}
	if !Yielded(ctx) {
		t.Errorf("cause = %v", context.Cause(ctx))
	}
	// Cancelled for another reason: not a yield.
	parent, cancel := context.WithCancel(context.Background())
	release()
	ctx2, stop2 := Yieldable(parent)
	defer stop2()
	cancel()
	<-ctx2.Done()
	if Yielded(ctx2) {
		t.Error("a cancelled parent counts as a yield")
	}
}

// A backup steps aside while something waits for it, and carries on with
// every folder afterwards.
func TestRunStepsAside(t *testing.T) {
	defer func(d time.Duration) { yieldPoll = d }(yieldPoll)
	yieldPoll = 5 * time.Millisecond
	defer func(d time.Duration) { pauseEvery = d }(pauseEvery)
	pauseEvery = 0
	target := t.TempDir()
	var folders []Folder
	for i := range 3 {
		src := t.TempDir()
		for j := range 20 {
			write(t, filepath.Join(src, fmt.Sprintf("f%02d.sav", j)), fmt.Sprintf("%d-%d", i, j))
		}
		id := fmt.Sprintf("yield-%d-%s", i, time.Now().Format("150405.000000"))
		defer os.Remove(indexPath(id))
		folders = append(folders, Folder{ID: id, Label: id, Path: src})
	}
	var release func()
	asked, waited := false, false
	held := make(chan struct{})
	pause := func(context.Context) {
		if !asked {
			asked = true
			release = RequestYield()
			go func() {
				// What asked takes the lock once the backup lets go of it.
				unlock, err := waitLock(context.Background())
				if err != nil {
					t.Error(err)
					close(held)
					return
				}
				waited = true
				unlock()
				release()
				close(held)
			}()
		}
	}
	listed := 0
	res, err := Run(context.Background(), folders, Options{Target: target, Pause: pause,
		List: func() []Folder { listed++; return folders }})
	if err != nil {
		t.Fatal(err)
	}
	<-held
	if !waited {
		t.Fatal("the backup never let go of the lock")
	}
	if listed < 2 {
		t.Errorf("folders listed %d times; want them listed again after stepping aside", listed)
	}
	if !res.OK || res.Folders != 3 || len(res.Backed) != 3 {
		t.Fatalf("res = %+v", res)
	}
	for _, f := range folders {
		for j := range 20 {
			if _, err := os.Stat(filepath.Join(target, f.ID, fmt.Sprintf("f%02d.sav", j))); err != nil {
				t.Errorf("%s/f%02d.sav not backed up", f.ID, j)
			}
		}
	}
}

func TestRunWaitsForRequestBeforeStarting(t *testing.T) {
	defer func(d time.Duration) { yieldPoll = d }(yieldPoll)
	yieldPoll = 5 * time.Millisecond
	release := RequestYield()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Run(ctx, nil, Options{Target: t.TempDir()})
	release()
	if time.Since(start) < 90*time.Millisecond {
		t.Errorf("didn't wait for the request (%v, %+v, %v)", time.Since(start), res, err)
	}
}

func TestCopyHistoryStepsAside(t *testing.T) {
	target := t.TempDir()
	for i := range 50 {
		write(t, filepath.Join(target, VersionsDir, "from", "2024-01-01_000000", fmt.Sprintf("%d.sav", i)), "x")
	}
	release := RequestYield()
	defer release()
	if err := CopyVersions(context.Background(), target, "from", "to"); !errors.Is(err, ErrYielded) {
		t.Fatalf("err = %v, want ErrYielded", err)
	}
	release()
	if err := CopyVersions(context.Background(), target, "from", "to"); err != nil {
		t.Fatal(err)
	}
}
