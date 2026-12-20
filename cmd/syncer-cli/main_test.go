package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// fakeSyncer serves a pipe like Syncer's and answers each request with
// answer(method, params): a result, or an error (code, message).
type fakeSyncer struct {
	mu   sync.Mutex
	got  []string // "method params"
	pipe string
}

type answer struct {
	result any
	code   int
	msg    string
	never  bool // don't answer at all
}

var pipes atomic.Int64

func testPipe() string {
	return fmt.Sprintf(`\\.\pipe\syncer-cli-test-%d-%d`, os.Getpid(), pipes.Add(1))
}

func serve(t *testing.T, pipe string, answer func(method string, params json.RawMessage) answer) *fakeSyncer {
	t.Helper()
	tok, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := winio.ListenPipe(pipe, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + tok.User.Sid.String() + ")"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSyncer{pipe: pipe}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(c, answer)
		}
	}()
	return f
}

func (f *fakeSyncer) handle(c net.Conn, answer func(string, json.RawMessage) answer) {
	defer c.Close()
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, strings.TrimSpace(req.Method+" "+string(req.Params)))
		f.mu.Unlock()
		a := answer(req.Method, req.Params)
		if a.never {
			time.Sleep(5 * time.Second)
			return
		}
		// A notification first: the CLI must skip it.
		_, _ = c.Write([]byte(`{"jsonrpc":"2.0","method":"changed","params":{}}` + "\n"))
		m := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if a.code != 0 {
			m["error"] = map[string]any{"code": a.code, "message": a.msg}
		} else {
			m["result"] = a.result
		}
		b, _ := json.Marshal(m)
		_, _ = c.Write(append(b, '\n'))
	}
}

func (f *fakeSyncer) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.got...)
}

// testEnv runs the CLI against pipe, as the current user, with Syncer's
// switch on and nothing to start.
func testEnv(t *testing.T, pipe string) (env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	tok, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	return env{pipe: pipe, off: func() bool { return false }, start: func() error { return errors.New("not installed") },
		me: tok.User.Sid, cwd: `C:\Games`, startFor: time.Second, stdout: &out, stderr: &errOut}, &out, &errOut
}

func cliAnswer(output any) answer {
	return answer{result: map[string]any{"protocol": protocol, "output": output}}
}

func TestExitCodes(t *testing.T) {
	pipe := testPipe()
	f := serve(t, pipe, func(method string, params json.RawMessage) answer {
		var p struct{ Args []string }
		_ = json.Unmarshal(params, &p)
		switch {
		case method == "status":
			return answer{result: map[string]any{"protocol": 1, "games": 2}}
		case method != "cli":
			return answer{code: rpcMethodNotFound, msg: "unknown method " + method}
		case len(p.Args) == 0 || p.Args[0] == "help":
			return cliAnswer("Usage: syncer-cli <command>\n")
		case p.Args[0] == "folders":
			return cliAnswer([]map[string]any{{"id": "hades"}})
		case p.Args[0] == "nope":
			return answer{code: rpcInvalidParams, msg: `unknown command "nope"`}
		}
		return answer{code: -32000, msg: "unknown folder"}
	})
	for _, tc := range []struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{[]string{"folders"}, exitOK, "[\n  {\n    \"id\": \"hades\"\n  }\n]\n", ""},
		{nil, exitOK, "Usage: syncer-cli <command>\n", ""},
		{[]string{"help"}, exitOK, "Usage: syncer-cli <command>\n", ""},
		{[]string{"folder", "remove", "zzz"}, exitFailed, "", "unknown folder\n"},
		{[]string{"nope"}, exitUsage, "", "unknown command \"nope\"\n"},
		{[]string{"call", "status"}, exitOK, "{\n  \"games\": 2,\n  \"protocol\": 1\n}\n", ""},
		{[]string{"call", "nope", `{"a":1}`}, exitFailed, "", "unknown method nope\n"},
		{[]string{"call"}, exitUsage, "", "usage: syncer-cli call <method> [json params | --stdin]\n"},
		{[]string{"call", "--stdin"}, exitUsage, "", "usage: syncer-cli call <method> [json params | --stdin]\n"},
		{[]string{"call", "status", "{bad"}, exitUsage, "",
			"the params aren't valid JSON (in PowerShell, pipe them in: '{\"id\":\"x\"}' | syncer-cli call <method> --stdin)\n"},
		{[]string{"--timeout", "soon", "status"}, exitUsage, "", "--timeout \"soon\" isn't a duration like 30s or 10m\n"},
	} {
		e, out, errOut := testEnv(t, pipe)
		if code := run(tc.args, e); code != tc.code || out.String() != tc.stdout || errOut.String() != tc.stderr {
			t.Errorf("%v = %d, %q, %q; want %d, %q, %q", tc.args, code, out, errOut, tc.code, tc.stdout, tc.stderr)
		}
	}
	got := f.requests()
	if want := `cli {"args":["folders"],"cwd":"C:\\Games"}`; got[0] != want {
		t.Errorf("sent %s, want %s", got[0], want)
	}
	if want := `cli {"args":[],"cwd":"C:\\Games"}`; got[1] != want {
		t.Errorf("no command sent %s, want %s", got[1], want)
	}
	if want := `nope {"a":1}`; got[6] != want {
		t.Errorf("call sent %s, want %s", got[6], want)
	}
}

func TestOldOrMismatchedSyncer(t *testing.T) {
	old := testPipe()
	serve(t, old, func(string, json.RawMessage) answer {
		return answer{code: rpcMethodNotFound, msg: "unknown method cli"}
	})
	e, _, errOut := testEnv(t, old)
	if code := run([]string{"status"}, e); code != exitUnavailable || !strings.Contains(errOut.String(), "too old") {
		t.Errorf("old Syncer = %d, %q", code, errOut)
	}
	newer := testPipe()
	serve(t, newer, func(string, json.RawMessage) answer {
		return answer{result: map[string]any{"protocol": 2, "output": true}}
	})
	e, _, errOut = testEnv(t, newer)
	if code := run([]string{"status"}, e); code != exitUnavailable || !strings.Contains(errOut.String(), "reinstall Syncer") {
		t.Errorf("newer protocol = %d, %q", code, errOut)
	}
}

func TestSwitchedOff(t *testing.T) {
	pipe := testPipe()
	f := serve(t, pipe, func(string, json.RawMessage) answer { return cliAnswer(true) })
	for _, args := range [][]string{{"status"}, {"help"}, nil, {"call", "status"}} {
		e, out, errOut := testEnv(t, pipe)
		started := false
		e.off = func() bool { return true }
		e.start = func() error { started = true; return nil }
		if code := run(args, e); code != exitUnavailable || started || out.Len() > 0 || errOut.String() != offMessage+"\n" {
			t.Errorf("%v while off = %d, started %v, %q, %q", args, code, started, out, errOut)
		}
	}
	if got := f.requests(); len(got) > 0 {
		t.Errorf("asked Syncer while off: %v", got)
	}
}

func TestRefusesAnotherUsersPipe(t *testing.T) {
	pipe := testPipe()
	f := serve(t, pipe, func(string, json.RawMessage) answer { return cliAnswer(true) })
	e, _, errOut := testEnv(t, pipe)
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	e.me = system // the pipe's server (this test) is now "another user"
	if code := run([]string{"status"}, e); code != exitUnavailable || !strings.Contains(errOut.String(), "another user") {
		t.Errorf("another user's pipe = %d, %q", code, errOut)
	}
	if got := f.requests(); len(got) > 0 {
		t.Errorf("sent to another user's pipe: %v", got)
	}
}

func TestTimeout(t *testing.T) {
	pipe := testPipe()
	serve(t, pipe, func(string, json.RawMessage) answer { return answer{never: true} })
	e, _, errOut := testEnv(t, pipe)
	start := time.Now()
	if code := run([]string{"--timeout", "300ms", "status"}, e); code != exitFailed || !strings.Contains(errOut.String(), "didn't answer within 300ms") {
		t.Errorf("timeout = %d, %q", code, errOut)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("waited %v", d)
	}
}

func TestStartsSyncer(t *testing.T) {
	pipe := testPipe()
	e, out, _ := testEnv(t, pipe)
	e.startFor = 5 * time.Second
	e.start = func() error {
		serve(t, pipe, func(string, json.RawMessage) answer { return cliAnswer("started") })
		return nil
	}
	if code := run([]string{"status"}, e); code != exitOK || out.String() != "started\n" {
		t.Errorf("after starting Syncer = %d, %q", code, out)
	}

	// Syncer that doesn't come up, or isn't installed.
	e, _, errOut := testEnv(t, testPipe())
	e.startFor = 500 * time.Millisecond
	e.start = func() error { return nil }
	if code := run([]string{"status"}, e); code != exitUnavailable || errOut.String() != "Syncer didn't start\n" {
		t.Errorf("Syncer not starting = %d, %q", code, errOut)
	}
	e, _, errOut = testEnv(t, testPipe())
	if code := run([]string{"status"}, e); code != exitUnavailable || !strings.Contains(errOut.String(), "couldn't start Syncer: not installed") {
		t.Errorf("no Syncer = %d, %q", code, errOut)
	}
}

func TestTimeouts(t *testing.T) {
	for args, want := range map[string]time.Duration{
		"status": defaultTimeout, "folders": defaultTimeout, "folder skip a": defaultTimeout, "": defaultTimeout,
		"folder add x": longTimeout, "FOLDER ADD x": longTimeout, "sync": longTimeout, "backup --wait": longTimeout,
		"restore a": longTimeout, "call restore": longTimeout, "call status": defaultTimeout,
		"account switch Sara": longTimeout, "account split a --owner Flo": longTimeout, "accounts": defaultTimeout,
		"folder accept x": longTimeout, "snapshot a": longTimeout, "get-newer a": longTimeout, "waiting": defaultTimeout,
		"call switchAccount": longTimeout, "call acceptWaiting": longTimeout, "conflicts": defaultTimeout,
	} {
		if got := timeoutFor(strings.Fields(args)); got != want {
			t.Errorf("%q waits %v, want %v", args, got, want)
		}
	}
	d, rest, err := splitTimeout([]string{"folder", "--timeout=90s", "skip", "a", "--", "--timeout"})
	if err != nil || d != 90*time.Second || strings.Join(rest, " ") != "folder skip a -- --timeout" {
		t.Errorf("splitTimeout = %v, %v, %v", d, rest, err)
	}
	if d, _, err := splitTimeout([]string{"--timeout", "120", "sync"}); err != nil || d != 2*time.Minute {
		t.Errorf("plain seconds = %v, %v", d, err)
	}
	for _, bad := range [][]string{{"--timeout"}, {"--timeout", "0"}, {"--timeout=-1m"}} {
		if _, _, err := splitTimeout(bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}

// call <method> --stdin reads the params from standard input, so PowerShell
// can't strip the quotes out of them.
func TestCallStdin(t *testing.T) {
	pipe := testPipe()
	f := serve(t, pipe, func(method string, params json.RawMessage) answer {
		return answer{result: true}
	})
	for _, tc := range []struct {
		stdin string
		code  int
		sent  string
	}{
		{`{"id":"Sara"}`, exitOK, `switchAccount {"id":"Sara"}`},
		{"\xef\xbb\xbf{\"id\":\"Flo\"}\r\n", exitOK, `switchAccount {"id":"Flo"}`}, // a BOM and a line end, as PowerShell pipes it
		{"", exitOK, "switchAccount"},
		{"{id:Sara}", exitUsage, ""},
	} {
		e, _, errOut := testEnv(t, pipe)
		e.stdin = strings.NewReader(tc.stdin)
		n := len(f.requests())
		if code := run([]string{"call", "switchAccount", "--stdin"}, e); code != tc.code {
			t.Errorf("%q = %d (%s), want %d", tc.stdin, code, errOut, tc.code)
			continue
		}
		got := f.requests()
		switch {
		case tc.sent == "" && len(got) != n:
			t.Errorf("%q sent %v", tc.stdin, got[n:])
		case tc.sent != "" && (len(got) != n+1 || got[n] != tc.sent):
			t.Errorf("%q sent %v, want %s", tc.stdin, got[n:], tc.sent)
		}
	}
}
