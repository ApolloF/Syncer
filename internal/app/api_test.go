package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/ApolloF/syncer/internal/conflict"
)

type fakeBackend struct {
	mu     sync.Mutex
	fs     []apiFolder
	synced []string
	opened int
	calls  []string // configuration methods called, with their arguments
}

func (f *fakeBackend) status(context.Context) apiStatus {
	return apiStatus{Syncthing: true, Games: len(f.fs)}
}
func (f *fakeBackend) folders(context.Context) ([]apiFolder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]apiFolder(nil), f.fs...), nil
}
func (f *fakeBackend) syncNow(_ context.Context, ids []string) []apiSyncResult {
	f.mu.Lock()
	f.synced = append(f.synced, ids...)
	f.mu.Unlock()
	var out []apiSyncResult
	for _, id := range ids {
		out = append(out, apiSyncResult{ID: id, Done: true, State: "idle"})
	}
	return out
}
func (f *fakeBackend) backupNow(_ context.Context, ids []string, wait bool) (apiBackupResult, error) {
	f.record("backupNow", ids, wait)
	for _, id := range ids {
		if err := known(id); err != nil {
			return apiBackupResult{}, err
		}
	}
	return apiBackupResult{Started: true, Finished: true, OK: true}, nil
}
func (f *fakeBackend) snapshot(_ context.Context, id string) (apiSnapshot, error) {
	f.record("snapshot", id)
	return apiSnapshot{ID: id, Files: 3, At: 1700000000}, known(id)
}
func (f *fakeBackend) conflicts(id string) ([]conflict.Conflict, error) {
	if id != "a" {
		return nil, fmt.Errorf("unknown folder")
	}
	return []conflict.Conflict{{Rel: "save.dat", Copy: "save.sync-conflict-1.dat"}}, nil
}
func (f *fakeBackend) resolveConflict(string, string, bool) error    { return nil }
func (f *fakeBackend) getNewer(context.Context, string) (int, error) { return 2, nil }
func (f *fakeBackend) open() error                                   { f.opened++; return nil }
func (f *fakeBackend) accounts() apiAccounts {
	return apiAccounts{Enabled: true, Active: "aaaaaa", Accounts: []apiAccount{
		{ID: "aaaaaa", Name: "Flo", Active: true}, {ID: "bbbbbb", Name: "Sara"}, {ID: "cccccc", Name: "Kid"}, {ID: "dddddd", Name: "kid"}}}
}
func (f *fakeBackend) switchAccount(_ context.Context, id string) error {
	f.record("switchAccount", id)
	if id != "aaaaaa" && id != "bbbbbb" {
		return fmt.Errorf("unknown account")
	}
	return nil
}
func (f *fakeBackend) splitGame(_ context.Context, id, owner string, emptyOthers bool) error {
	f.record("splitGame", id, owner, emptyOthers)
	return known(id)
}
func (f *fakeBackend) mergeGame(_ context.Context, game, keep string) error {
	f.record("mergeGame", game, keep)
	return known(game)
}
func (f *fakeBackend) waiting(context.Context) ([]apiWaiting, error) {
	return []apiWaiting{{ID: "bg3", Label: "Baldur's Gate 3", From: "Desktop", Path: `C:\Users\x\AppData\Local\Larian Studios`, Reason: "ask", NeedsOK: true}}, nil
}
func (f *fakeBackend) acceptWaiting(_ context.Context, id, path, mode string) (apiAccepted, error) {
	f.record("acceptWaiting", id, "|", path, "|", mode)
	return apiAccepted{Folder: apiFolder{ID: id, Path: path, Sync: true}}, known(id)
}

func (f *fakeBackend) launcherData(_ context.Context, launcher, path string) (apiLauncherData, error) {
	if path != `C:\Users\x\AppData\Roaming\Seaglass\Profile` {
		return apiLauncherData{}, fmt.Errorf("the folder must be in AppData")
	}
	return apiLauncherData{ID: "seaglass", Label: launcher, Sync: true, Backup: true, Added: true}, nil
}

func (f *fakeBackend) record(call string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.TrimSpace(fmt.Sprintln(append([]any{call}, args...)...)))
}

func (f *fakeBackend) lastCall() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return ""
	}
	return f.calls[len(f.calls)-1]
}

var errUnknownFolder = fmt.Errorf("unknown folder")

// known fails like Syncer does for a folder id it doesn't have ("zzz").
func known(id string) error {
	if id == "zzz" {
		return errUnknownFolder
	}
	return nil
}

func (f *fakeBackend) suggestions(refresh bool) ([]apiSuggestion, error) {
	f.record("suggestions", refresh)
	return []apiSuggestion{{Label: "Hades", Path: `C:\Users\x\Saved Games\Hades`}}, nil
}
func (f *fakeBackend) addFolder(label, path string, sync bool) (apiFolder, error) {
	f.record("addFolder", label, "|", path, "|", sync)
	return apiFolder{ID: "hades", Label: label, Path: path, Sync: sync, Backup: true}, nil
}
func (f *fakeBackend) removeFolder(id string) error { f.record("removeFolder", id); return known(id) }
func (f *fakeBackend) setSkipped(id string, patterns []string) error {
	f.record("setSkipped", id, patterns)
	return known(id)
}
func (f *fakeBackend) setFolderSync(id string, on bool) error {
	f.record("setFolderSync", id, on)
	return known(id)
}
func (f *fakeBackend) setFolderBackup(id string, on bool) error {
	f.record("setFolderBackup", id, on)
	return known(id)
}
func (f *fakeBackend) pause(until int64) error {
	f.record("pause", until)
	if until > time.Now().Add(maxPause+time.Minute).Unix() {
		return fmt.Errorf("a pause can last a week at most")
	}
	return nil
}
func (f *fakeBackend) resume() error { f.record("resume"); return nil }
func (f *fakeBackend) restorePoints(id string) (RestorePointsView, error) {
	f.record("restorePoints", id)
	return RestorePointsView{Points: []RestorePoint{{At: 1700000000}}}, known(id)
}
func (f *fakeBackend) restore(id string, point int64) (int, error) {
	f.record("restore", id, point)
	return 3, known(id)
}

type client struct {
	t  *testing.T
	c  net.Conn
	sc *bufio.Scanner
	id int
}

func dial(t *testing.T, name string) *client {
	t.Helper()
	d := 2 * time.Second
	c, err := winio.DialPipe(name, &d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	return &client{t: t, c: c, sc: sc}
}

func (c *client) raw(line string) map[string]any {
	c.t.Helper()
	_ = c.c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.c.Write([]byte(line + "\n")); err != nil {
		c.t.Fatal(err)
	}
	return c.read()
}

func (c *client) read() map[string]any {
	c.t.Helper()
	if !c.sc.Scan() {
		c.t.Fatalf("no answer: %v", c.sc.Err())
	}
	var m map[string]any
	if err := json.Unmarshal(c.sc.Bytes(), &m); err != nil {
		c.t.Fatal(err)
	}
	return m
}

func (c *client) call(method string, params any) map[string]any {
	c.t.Helper()
	c.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	return c.raw(string(b))
}

func startTest(t *testing.T, b apiBackend) (string, *apiServer) {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\syncer-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ln, err := listenAPI(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := newAPIServer(b, ln, "")
	go s.serve()
	return name, s
}

func TestAPIBasics(t *testing.T) {
	name, _ := startTest(t, &fakeBackend{})
	if _, err := listenAPI(name); err == nil {
		t.Fatal("a second server on the same pipe must fail")
	}
	c := dial(t, name)
	st := c.call("status", nil)["result"].(map[string]any)
	if st["protocol"].(float64) != apiProtocol || st["syncthing"] != true {
		t.Errorf("status = %v", st)
	}
	if e := c.call("nope", nil)["error"].(map[string]any); e["code"].(float64) != rpcMethodNotFound {
		t.Errorf("unknown method = %v", e)
	}
	if e := c.raw("{not json")["error"].(map[string]any); e["code"].(float64) != rpcParseError {
		t.Errorf("bad json = %v", e)
	}
	if e := c.raw(`{"jsonrpc":"1.0","id":1,"method":"status"}`)["error"].(map[string]any); e["code"].(float64) != rpcInvalidRequest {
		t.Errorf("wrong version = %v", e)
	}
	if e := c.call("syncNow", map[string]any{"ids": []string{}})["error"].(map[string]any); e["code"].(float64) != rpcInvalidParams {
		t.Errorf("syncNow without ids = %v", e)
	}
	if e := c.call("conflicts", map[string]any{"id": "zzz"})["error"].(map[string]any); !strings.Contains(e["message"].(string), "unknown") {
		t.Errorf("conflicts error = %v", e)
	}
	// A notification (no id) gets no answer; the next call's answer comes next.
	_, _ = c.c.Write([]byte(`{"jsonrpc":"2.0","method":"open"}` + "\n"))
	if r := c.call("conflicts", map[string]any{"id": "a"}); r["result"] == nil {
		t.Errorf("conflicts = %v", r)
	}
}

func TestAPIGameStatus(t *testing.T) {
	b := &fakeBackend{fs: []apiFolder{
		{ID: "a", Label: "Elden Ring", State: "idle"},
		{ID: "b", Label: "Hollow Knight (RUNE saves)", State: "backup-only"},
		{ID: "c", Label: "Some Other Game"},
	}}
	name, _ := startTest(t, b)
	c := dial(t, name)
	ids := func(r map[string]any) []string {
		res := r["result"].(map[string]any)
		var out []string
		for _, f := range res["folders"].([]any) {
			out = append(out, f.(map[string]any)["id"].(string))
		}
		return out
	}
	if got := ids(c.call("gameStatus", map[string]any{"title": "ELDEN RING"})); len(got) != 1 || got[0] != "a" {
		t.Errorf("by title = %v", got)
	}
	if got := ids(c.call("gameStatus", map[string]any{"title": "Hollow Knight"})); len(got) != 1 || got[0] != "b" {
		t.Errorf("emulator saves = %v", got)
	}
	if got := ids(c.call("gameStatus", map[string]any{"title": "Unknown"})); len(got) != 0 {
		t.Errorf("unknown = %v", got)
	}
	// A launcher registers its folder names; the folder then finds the game.
	c.call("registerGames", map[string]any{"games": []map[string]any{
		{"title": "Some Other Game", "dir": `D:\Games\SOG-Repack`},
		{"title": "", "dir": `D:\x`},
		{"title": "Relative", "dir": `games\x`},
	}})
	if got := ids(c.call("gameStatus", map[string]any{"dir": `d:\games\sog-repack\`})); len(got) != 1 || got[0] != "c" {
		t.Errorf("by registered dir = %v", got)
	}
	if e := c.call("gameStatus", map[string]any{})["error"]; e == nil {
		t.Error("gameStatus without anything must fail")
	}
}

// A launcher's game gets the status of its runtime's data folder, which
// lies in the folder it registered, whatever the folder is called.
func TestAPIGameStatusRuntimeData(t *testing.T) {
	game := t.TempDir()
	data := filepath.Join(game, `CNF\data`)
	other := filepath.Join(t.TempDir(), "data")
	for _, d := range []string{data, other} {
		if err := os.MkdirAll(filepath.Join(d, `7952987A\saves`), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plain := filepath.Join(game, "saves")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	name, _ := startTest(t, &fakeBackend{fs: []apiFolder{
		{ID: "rt", Label: "data", Path: data},
		{ID: "elsewhere", Label: "data", Path: other},
		{ID: "plain", Label: "saves", Path: plain},
	}})
	c := dial(t, name)
	c.call("registerGames", map[string]any{"games": []map[string]any{{"title": "GTA 6", "dir": game}}})
	for _, params := range []map[string]any{{"dir": game}, {"title": "GTA 6"}} {
		res := c.call("gameStatus", params)["result"].(map[string]any)
		fs := res["folders"].([]any)
		if len(fs) != 1 || fs[0].(map[string]any)["id"] != "rt" {
			t.Errorf("gameStatus %v = %v, want only the runtime data folder", params, fs)
		}
	}
}

func TestAPISubscribe(t *testing.T) {
	b := &fakeBackend{fs: []apiFolder{{ID: "a", Label: "Game", State: "idle"}}}
	name, _ := startTest(t, b)
	c := dial(t, name)
	if r := c.call("subscribe", nil); r["result"] != true {
		t.Fatalf("subscribe = %v", r)
	}
	time.Sleep(3500 * time.Millisecond) // first poll records the state
	b.mu.Lock()
	b.fs[0].State = "syncing"
	b.mu.Unlock()
	_ = c.c.SetDeadline(time.Now().Add(8 * time.Second))
	if m := c.read(); m["method"] != "changed" {
		t.Errorf("notification = %v", m)
	}
}

func TestTimeoutOf(t *testing.T) {
	if timeoutOf(0, time.Second, time.Minute) != time.Second || timeoutOf(999999999, time.Second, time.Minute) != time.Minute {
		t.Error("timeoutOf limits")
	}
}

func TestAPIAccounts(t *testing.T) {
	name, _ := startTest(t, &fakeBackend{})
	c := dial(t, name)
	r := c.call("accounts", nil)["result"].(map[string]any)
	if r["active"] != "aaaaaa" || len(r["accounts"].([]any)) != 4 {
		t.Errorf("accounts = %v", r)
	}
	if e := c.call("switchAccount", map[string]any{})["error"].(map[string]any); e["code"].(float64) != rpcInvalidParams {
		t.Errorf("switchAccount without id = %v", e)
	}
	if e := c.call("switchAccount", map[string]any{"id": "zzzzzz"})["error"].(map[string]any); e["code"].(float64) != rpcFailed {
		t.Errorf("unknown account = %v", e)
	}
	if r := c.call("switchAccount", map[string]any{"id": "aaaaaa"}); r["result"] != true {
		t.Errorf("switchAccount = %v", r)
	}
}

func TestAPILauncherData(t *testing.T) {
	name, _ := startTest(t, &fakeBackend{})
	c := dial(t, name)
	if e := c.call("launcherData", map[string]any{"launcher": "Seaglass"})["error"].(map[string]any); e["code"].(float64) != rpcInvalidParams {
		t.Errorf("launcherData without path = %v", e)
	}
	if e := c.call("launcherData", map[string]any{"launcher": "Seaglass", "path": `C:\Windows`})["error"].(map[string]any); e["code"].(float64) != rpcFailed {
		t.Errorf("launcherData outside AppData = %v", e)
	}
	r := c.call("launcherData", map[string]any{"launcher": "Seaglass", "path": `C:\Users\x\AppData\Roaming\Seaglass\Profile`})["result"].(map[string]any)
	if r["id"] != "seaglass" || r["sync"] != true || r["added"] != true {
		t.Errorf("launcherData = %v", r)
	}
}

func TestAPIConfiguration(t *testing.T) {
	b := &fakeBackend{}
	name, _ := startTest(t, b)
	c := dial(t, name)
	until := time.Now().Add(time.Hour).Unix()
	for _, tc := range []struct {
		method string
		params any
		call   string // what the backend was asked
	}{
		{"suggestions", map[string]any{"refresh": true}, "suggestions true"},
		{"addFolder", map[string]any{"label": " Hades ", "path": `C:\Saves\Hades\`}, `addFolder Hades | C:\Saves\Hades | true`},
		{"addFolder", map[string]any{"path": `C:\Saves\Hades`, "sync": false}, `addFolder  | C:\Saves\Hades | false`},
		{"removeFolder", map[string]any{"id": "hades"}, "removeFolder hades"},
		{"setSkipped", map[string]any{"id": "hades", "patterns": []string{"*.log"}}, "setSkipped hades [*.log]"},
		{"setSkipped", map[string]any{"id": "hades"}, "setSkipped hades []"},
		{"setFolderSync", map[string]any{"id": "hades", "on": false}, "setFolderSync hades false"},
		{"setFolderBackup", map[string]any{"id": "hades", "on": true}, "setFolderBackup hades true"},
		{"pause", map[string]any{"until": until}, fmt.Sprint("pause ", until)},
		{"resume", nil, "resume"},
		{"restorePoints", map[string]any{"id": "hades"}, "restorePoints hades"},
		{"restore", map[string]any{"id": "hades"}, "restore hades 0"},
		{"restore", map[string]any{"id": "hades", "point": 1700000000}, "restore hades 1700000000"},
	} {
		r := c.call(tc.method, tc.params)
		if r["error"] != nil || r["result"] == nil {
			t.Errorf("%s %v = %v", tc.method, tc.params, r)
		}
		if got := b.lastCall(); got != tc.call {
			t.Errorf("%s %v asked the backend %q, want %q", tc.method, tc.params, got, tc.call)
		}
	}
	if r := c.call("restore", map[string]any{"id": "hades"})["result"].(map[string]any); r["files"].(float64) != 3 {
		t.Errorf("restore = %v", r)
	}
	if r := c.call("suggestions", nil)["result"].([]any); len(r) != 1 {
		t.Errorf("suggestions = %v", r)
	}

	for _, tc := range []struct {
		method string
		params any
	}{
		{"suggestions", map[string]any{"refresh": "yes"}},
		{"addFolder", map[string]any{"label": "Hades"}},
		{"addFolder", map[string]any{"path": `Saves\Hades`}},
		{"removeFolder", map[string]any{}},
		{"setSkipped", map[string]any{"patterns": []string{"*.log"}}},
		{"setSkipped", map[string]any{"id": "hades", "patterns": "*.log"}},
		{"setFolderSync", map[string]any{"id": "hades"}},
		{"setFolderBackup", map[string]any{"on": true}},
		{"pause", map[string]any{}},
		{"pause", map[string]any{"until": "tomorrow"}},
		{"restorePoints", nil},
		{"restore", map[string]any{"id": "hades", "point": -1}},
	} {
		e, _ := c.call(tc.method, tc.params)["error"].(map[string]any)
		if e == nil || e["code"].(float64) != rpcInvalidParams {
			t.Errorf("%s %v = %v, want bad params", tc.method, tc.params, e)
		}
	}
	// A valid call that doesn't work says why.
	for _, tc := range []struct {
		method string
		params any
	}{
		{"removeFolder", map[string]any{"id": "zzz"}},
		{"setFolderSync", map[string]any{"id": "zzz", "on": true}},
		{"pause", map[string]any{"until": time.Now().Add(30 * 24 * time.Hour).Unix()}},
		{"restore", map[string]any{"id": "zzz"}},
	} {
		e, _ := c.call(tc.method, tc.params)["error"].(map[string]any)
		if e == nil || e["code"].(float64) != rpcFailed || e["message"] == "" {
			t.Errorf("%s %v = %v, want a failure", tc.method, tc.params, e)
		}
	}
}

// Nothing in the API deletes saves or backups: removing a folder keeps its
// backup, and the UI's delete actions have no method.
func TestAPICantDelete(t *testing.T) {
	for _, file := range []string{"api.go", "apicli.go", "apiops.go"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, never := range []string{"DeleteSaves", "DeleteOtherBackup", "ForgetEverywhere", "backup.Forget(", "forgetBackup("} {
			if strings.Contains(src, never) {
				t.Errorf("%s uses %s", file, never)
			}
		}
		for _, call := range strings.Split(src, "RemoveFolder(")[1:] {
			if args, _, _ := strings.Cut(call, ")"); !strings.HasSuffix(args, ", false") {
				t.Errorf("%s calls RemoveFolder(%s)", file, args)
			}
		}
	}
}

func TestFolderFromView(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(data, `7952987A\saves`), 0o755); err != nil {
		t.Fatal(err)
	}
	f := folderFromView(FolderView{ID: "rt", Path: data, Exclude: []string{"*.log"}})
	if !f.RuntimeData || len(f.Skipped) != 1 || f.Skipped[0] != "*.log" {
		t.Errorf("runtime data folder = %+v", f)
	}
	b, _ := json.Marshal(folderFromView(FolderView{ID: "plain", Path: t.TempDir()}))
	if !strings.Contains(string(b), `"skipped":[]`) || !strings.Contains(string(b), `"runtimeData":false`) {
		t.Errorf("plain folder = %s", b)
	}
}

// Accounts are named by their id or, ignoring case, their name.
func TestResolveAccount(t *testing.T) {
	accs := (&fakeBackend{}).accounts()
	for key, want := range map[string]string{"aaaaaa": "aaaaaa", "sara": "bbbbbb", " SARA ": "bbbbbb", "Flo": "aaaaaa", "cccccc": "cccccc"} {
		if got, err := resolveAccount(accs, key); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", key, got, err, want)
		}
	}
	for key, msg := range map[string]string{"Bob": "no account is called", "kid": "more than one account"} {
		if _, err := resolveAccount(accs, key); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%q: %v", key, err)
		}
	}
	accs.Enabled = false
	if _, err := resolveAccount(accs, "Flo"); err == nil {
		t.Error("accounts off: no error")
	}
}

func TestAPIAccountOps(t *testing.T) {
	b := &fakeBackend{}
	name, _ := startTest(t, b)
	c := dial(t, name)
	for _, tc := range []struct {
		method string
		params any
		call   string
	}{
		{"switchAccount", map[string]any{"id": "Sara"}, "switchAccount bbbbbb"},
		{"switchAccount", map[string]any{"id": "bbbbbb"}, "switchAccount bbbbbb"},
		{"splitGame", map[string]any{"id": "bg3", "owner": "flo"}, "splitGame bg3 aaaaaa false"},
		{"splitGame", map[string]any{"id": "bg3", "owner": "Sara", "others": "empty"}, "splitGame bg3 bbbbbb true"},
		{"splitGame", map[string]any{"id": "bg3", "owner": "Sara", "others": "copy"}, "splitGame bg3 bbbbbb false"},
		{"mergeGame", map[string]any{"game": "bg3", "keep": "Sara"}, "mergeGame bg3 bbbbbb"},
		{"mergeGame", map[string]any{"game": "bg3.u-aaaaaa", "keep": "Flo"}, "mergeGame bg3 aaaaaa"},
		{"acceptWaiting", map[string]any{"id": "bg3", "path": `C:\Saves\BG3\`, "mode": "replace"}, `acceptWaiting bg3 | C:\Saves\BG3 | replace`},
		{"acceptWaiting", map[string]any{"id": "bg3"}, `acceptWaiting bg3 |  |`},
		{"backupNow", map[string]any{"ids": []string{"a", "b"}, "wait": true}, "backupNow [a b] true"},
		{"backupNow", nil, "backupNow [] false"},
		{"snapshot", map[string]any{"id": "hades"}, "snapshot hades"},
	} {
		r := c.call(tc.method, tc.params)
		if r["error"] != nil || r["result"] == nil {
			t.Errorf("%s %v = %v", tc.method, tc.params, r)
		}
		if got := b.lastCall(); got != tc.call {
			t.Errorf("%s %v asked the backend %q, want %q", tc.method, tc.params, got, tc.call)
		}
	}
	if r := c.call("waiting", nil)["result"].([]any); len(r) != 1 || r[0].(map[string]any)["needsOK"] != true {
		t.Errorf("waiting = %v", r)
	}
	for _, tc := range []struct {
		method string
		params any
	}{
		{"splitGame", map[string]any{"id": "bg3"}},
		{"splitGame", map[string]any{"owner": "Flo"}},
		{"splitGame", map[string]any{"id": "bg3", "owner": "Flo", "others": "none"}},
		{"mergeGame", map[string]any{"game": "bg3"}},
		{"acceptWaiting", map[string]any{"path": `C:\x`}},
		{"acceptWaiting", map[string]any{"id": "bg3", "path": `relative`}},
		{"acceptWaiting", map[string]any{"id": "bg3", "mode": "overwrite"}},
		{"backupNow", map[string]any{"ids": []string{""}}},
		{"snapshot", map[string]any{}},
	} {
		e, _ := c.call(tc.method, tc.params)["error"].(map[string]any)
		if e == nil || e["code"].(float64) != rpcInvalidParams {
			t.Errorf("%s %v = %v, want bad params", tc.method, tc.params, e)
		}
	}
	for _, tc := range []struct {
		method string
		params any
	}{
		{"switchAccount", map[string]any{"id": "Bob"}},
		{"switchAccount", map[string]any{"id": "kid"}},
		{"splitGame", map[string]any{"id": "zzz", "owner": "Flo"}},
		{"backupNow", map[string]any{"ids": []string{"zzz"}}},
		{"snapshot", map[string]any{"id": "zzz"}},
	} {
		e, _ := c.call(tc.method, tc.params)["error"].(map[string]any)
		if e == nil || e["code"].(float64) != rpcFailed || e["message"] == "" {
			t.Errorf("%s %v = %v, want a failure", tc.method, tc.params, e)
		}
	}
}

func TestAPIAllConflicts(t *testing.T) {
	b := &fakeBackend{fs: []apiFolder{{ID: "a", Label: "A", Conflicts: 1}, {ID: "b", Label: "B"}}}
	name, _ := startTest(t, b)
	c := dial(t, name)
	r := c.call("allConflicts", nil)["result"].([]any)
	if len(r) != 1 || r[0].(map[string]any)["id"] != "a" || len(r[0].(map[string]any)["conflicts"].([]any)) != 1 {
		t.Errorf("allConflicts = %v", r)
	}
	// syncer-cli conflicts without an id lists every folder's.
	out := c.call("cli", map[string]any{"args": []string{"conflicts"}})["result"].(map[string]any)["output"].([]any)
	if len(out) != 1 {
		t.Errorf("conflicts = %v", out)
	}
}
