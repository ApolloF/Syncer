package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseCLI(t *testing.T) {
	cwd := `C:\Users\x\Saved Games`
	for _, tc := range []struct {
		args   string
		method string
		params string // JSON
	}{
		{"status", "status", "null"},
		{"folders", "games", "null"},
		{"suggestions", "suggestions", `{"refresh":false}`},
		{"suggestions --refresh", "suggestions", `{"refresh":true}`},
		{`folder add C:\Games\Hades\Saves`, "addFolder", `{"label":"","path":"C:\\Games\\Hades\\Saves","sync":true}`},
		{`folder add Hades --label Hades --backup-only`, "addFolder", `{"label":"Hades","path":"C:\\Users\\x\\Saved Games\\Hades","sync":false}`},
		{`folder add ..\Hades --label=Hades`, "addFolder", `{"label":"Hades","path":"C:\\Users\\x\\Hades","sync":true}`},
		{"folder remove hades", "removeFolder", `{"id":"hades"}`},
		{"folder skip hades *.log Screenshots", "setSkipped", `{"id":"hades","patterns":["*.log","Screenshots"]}`},
		{"folder skip hades", "setSkipped", `{"id":"hades","patterns":[]}`},
		{"folder skip hades -- --odd", "setSkipped", `{"id":"hades","patterns":["--odd"]}`},
		{"folder sync hades off", "setFolderSync", `{"id":"hades","on":false}`},
		{"FOLDER BACKUP hades ON", "setFolderBackup", `{"id":"hades","on":true}`},
		{"resume", "resume", "null"},
		{"sync a b", "syncNow", `{"ids":["a","b"],"timeoutMs":120000}`},
		{"sync", "syncNow", `{"ids":null,"timeoutMs":120000}`},
		{"backup", "backupNow", `{"timeoutMs":1800000,"wait":false}`},
		{"backup --wait", "backupNow", `{"timeoutMs":1800000,"wait":true}`},
		{"backup bg3 hades --wait", "backupNow", `{"ids":["bg3","hades"],"timeoutMs":1800000,"wait":true}`},
		{"snapshot bg3", "snapshot", `{"id":"bg3"}`},
		{"get-newer bg3", "getNewer", `{"id":"bg3"}`},
		{"conflicts", "conflicts", "null"},
		{"conflicts bg3", "conflicts", `{"id":"bg3"}`},
		{"resolve bg3 a.sync-conflict-1.sav --keep-local", "resolveConflict", `{"copy":"a.sync-conflict-1.sav","id":"bg3","useCopy":false}`},
		{"resolve bg3 a.sync-conflict-1.sav --use-copy", "resolveConflict", `{"copy":"a.sync-conflict-1.sav","id":"bg3","useCopy":true}`},
		{"accounts", "accounts", "null"},
		{"account switch Sara", "switchAccount", `{"id":"Sara"}`},
		{"ACCOUNT SWITCH bbbbbb", "switchAccount", `{"id":"bbbbbb"}`},
		{"account split bg3 --owner Flo", "splitGame", `{"id":"bg3","others":"copy","owner":"Flo"}`},
		{"account split bg3 --owner=Flo --empty-others", "splitGame", `{"id":"bg3","others":"empty","owner":"Flo"}`},
		{"account split bg3 --copy-to-others --owner Sara", "splitGame", `{"id":"bg3","others":"copy","owner":"Sara"}`},
		{"account merge bg3 --keep Sara", "mergeGame", `{"game":"bg3","keep":"Sara"}`},
		{"waiting", "waiting", "null"},
		{"folder accept bg3", "acceptWaiting", `{"id":"bg3","mode":""}`},
		{`folder accept bg3 C:\Saves\BG3 --replace`, "acceptWaiting", `{"id":"bg3","mode":"replace","path":"C:\\Saves\\BG3"}`},
		{`folder accept bg3 BG3 --merge`, "acceptWaiting", `{"id":"bg3","mode":"merge","path":"C:\\Users\\x\\Saved Games\\BG3"}`},
		{"restore-points hades", "restorePoints", `{"id":"hades"}`},
		{"restore hades", "restore", `{"id":"hades"}`},
		{"restore hades --point 1700000000", "restore", `{"id":"hades","point":1700000000}`},
		{"help", "", "null"},
	} {
		cmd, in, err := parseCLI(strings.Fields(tc.args), cwd)
		if err != nil {
			t.Errorf("%s: %v", tc.args, err)
			continue
		}
		if cmd.method != tc.method {
			t.Errorf("%s: method %q, want %q", tc.args, cmd.method, tc.method)
		}
		var p any
		if cmd.params != nil {
			if p, err = cmd.params(in); err != nil {
				t.Errorf("%s: %v", tc.args, err)
				continue
			}
		}
		if b, _ := json.Marshal(p); string(b) != tc.params {
			t.Errorf("%s: params %s, want %s", tc.args, b, tc.params)
		}
	}
}

func TestParseCLIPause(t *testing.T) {
	for in, want := range map[string]time.Duration{"90m": 90 * time.Minute, "1h30m": 90 * time.Minute, "7d": 7 * 24 * time.Hour, "60": time.Minute} {
		cmd, args, err := parseCLI([]string{"pause", in}, "")
		if err != nil {
			t.Fatal(err)
		}
		p, err := cmd.params(args)
		if err != nil {
			t.Errorf("pause %s: %v", in, err)
			continue
		}
		until := p.(map[string]any)["until"].(int64)
		if d := time.Until(time.Unix(until, 0)); d < want-2*time.Second || d > want+time.Second {
			t.Errorf("pause %s ends in %v, want %v", in, d, want)
		}
	}
}

func TestParseCLIUsageErrors(t *testing.T) {
	for _, args := range []string{
		"", "nope", "folder", "folder nope", "folders extra",
		"folder add", "folder add a b", "folder add --label", "folder add x --colour red", "folder add x --backup-only=yes",
		"folder remove", "folder sync hades", "folder sync hades maybe", "folder backup hades 1",
		"pause", "pause soon", "pause 30s", "pause 8d", "pause -5m",
		"restore", "restore hades --point", "restore hades --point yesterday", "restore-points",
		"suggestions --refresh=yes",
		"snapshot", "snapshot a b", "get-newer", "conflicts a b",
		"resolve a", "resolve a copy", "resolve a copy --keep-local --use-copy",
		"account", "account nope", "account switch", "account switch a b",
		"account split bg3", "account split bg3 --owner", "account split --owner Flo", "account split bg3 --owner Flo --empty-others --copy-to-others",
		"account merge bg3", "account merge bg3 --keep",
		"folder accept", "folder accept bg3 a b", "folder accept bg3 --replace --merge", "folder accept bg3 D:x",
	} {
		cmd, in, err := parseCLI(strings.Fields(args), `C:\x`)
		if err == nil && cmd.params != nil {
			_, err = cmd.params(in)
		}
		if err == nil {
			t.Errorf("%q: no error", args)
		}
	}
	// Relative paths need the folder they were typed in.
	cmd, in, err := parseCLI([]string{"folder", "add", "Saves"}, "")
	if err == nil {
		_, err = cmd.params(in)
	}
	if err == nil {
		t.Error("a relative path without cwd must fail")
	}
	cmd, in, _ = parseCLI([]string{"folder", "add", `D:Saves`}, `C:\x`)
	if _, err := cmd.params(in); err == nil {
		t.Error("a drive-relative path must fail")
	}
}

func TestAPICLI(t *testing.T) {
	b := &fakeBackend{fs: []apiFolder{
		{ID: "a", Sync: true}, {ID: "b"}, {ID: "c", Sync: true, Kind: "mods-deployed"}, {ID: "d", Sync: true},
	}}
	name, _ := startTest(t, b)
	c := dial(t, name)
	output := func(r map[string]any) any {
		t.Helper()
		res, ok := r["result"].(map[string]any)
		if !ok || res["protocol"].(float64) != apiProtocol {
			t.Fatalf("cli = %v", r)
		}
		return res["output"]
	}

	f := output(c.call("cli", map[string]any{"args": []string{"folder", "add", "Hades"}, "cwd": `C:\Saves`})).(map[string]any)
	if f["id"] != "hades" || b.lastCall() != `addFolder  | C:\Saves\Hades | true` {
		t.Errorf("folder add = %v, backend: %q", f, b.lastCall())
	}
	if help := output(c.call("cli", map[string]any{"args": []string{"help"}})).(string); !strings.Contains(help, "folder skip <id> [pattern...]") {
		t.Errorf("help = %q", help)
	}
	if help := output(c.call("cli", map[string]any{})).(string); !strings.HasPrefix(help, "Usage:") {
		t.Errorf("no command = %q", help)
	}
	// sync without ids: every synced folder but deployed mods.
	rs := output(c.call("cli", map[string]any{"args": []string{"sync"}})).([]any)
	b.mu.Lock()
	synced := strings.Join(b.synced, ",")
	b.mu.Unlock()
	if len(rs) != 2 || synced != "a,d" {
		t.Errorf("sync = %v, synced %v", rs, synced)
	}
	if fs := output(c.call("cli", map[string]any{"args": []string{"folders"}})).([]any); len(fs) != 4 {
		t.Errorf("folders = %v", fs)
	}

	for _, params := range []map[string]any{
		{"args": []string{"nope"}},
		{"args": []string{"folder", "add", "Hades"}},
		{"args": []string{"status"}, "cwd": `relative`},
		{"args": "status"},
	} {
		if e, _ := c.call("cli", params)["error"].(map[string]any); e == nil || e["code"].(float64) != rpcInvalidParams {
			t.Errorf("cli %v = %v, want bad params", params, e)
		}
	}
	// A failing method keeps its own error.
	if e, _ := c.call("cli", map[string]any{"args": []string{"folder", "remove", "zzz"}})["error"].(map[string]any); e == nil || e["code"].(float64) != rpcFailed {
		t.Errorf("folder remove zzz = %v", e)
	}
}
