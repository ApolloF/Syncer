// Command syncer-cli controls Syncer from a terminal. It sends the command
// line to Syncer over the local API (docs/api.md), which runs it, and prints
// the answer as JSON. The commands are Syncer's own: "syncer-cli help" lists
// them, docs/cli.md explains them.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/ApolloF/syncer/internal/store"
)

// pipeName is Syncer's API; tests build the CLI with -X main.pipeName=….
var pipeName = `\\.\pipe\syncer`

const (
	protocol       = 1        // the API version this CLI speaks (status.protocol)
	maxLine        = 16 << 20 // bytes in one answer
	defaultTimeout = 2 * time.Minute
	longTimeout    = 35 * time.Minute // adding a folder, syncing, backing up, restoring, switching account
	startTimeout   = 30 * time.Second
	maxStdin       = 1 << 20 // bytes of JSON params read by call --stdin
)

// Exit codes (docs/cli.md).
const (
	exitOK          = 0
	exitFailed      = 1
	exitUsage       = 2
	exitUnavailable = 3
)

// JSON-RPC error codes Syncer answers with.
const (
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
)

const offMessage = "control by scripts is off in Syncer settings (Settings → Launchers → Let Seaglass and scripts use Syncer)"

// env is what run depends on, so tests can replace it.
type env struct {
	pipe     string
	off      func() bool  // the switch in Syncer's settings is off
	start    func() error // starts "Syncer.exe --api"
	me       *windows.SID // the current user
	cwd      string
	startFor time.Duration // how long to wait for a started Syncer
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
}

func main() {
	cwd, _ := os.Getwd()
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		fmt.Fprintln(os.Stderr, "can't tell who you are:", err)
		os.Exit(exitFailed)
	}
	os.Exit(run(os.Args[1:], env{pipe: pipeName, off: store.LauncherAPIOff, start: startSyncer, me: me.User.Sid,
		cwd: cwd, startFor: startTimeout, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}))
}

// run does one command and returns the exit code.
func run(args []string, e env) int {
	if e.off() {
		fmt.Fprintln(e.stderr, offMessage)
		return exitUnavailable
	}
	timeout, args, err := splitTimeout(args)
	if err != nil {
		fmt.Fprintln(e.stderr, err)
		return exitUsage
	}
	method, params, err := request(args, e.cwd, e.stdin)
	if err != nil {
		fmt.Fprintln(e.stderr, err)
		return exitUsage
	}
	if timeout == 0 {
		timeout = timeoutFor(args)
	}
	conn, err := connect(e)
	if err != nil {
		fmt.Fprintln(e.stderr, err)
		return exitUnavailable
	}
	defer conn.Close()
	result, rerr, err := call(conn, method, params, timeout)
	switch {
	case isTimeout(err):
		fmt.Fprintf(e.stderr, "Syncer didn't answer within %v (--timeout waits longer)\n", timeout)
		return exitFailed
	case err != nil:
		fmt.Fprintln(e.stderr, "lost the connection to Syncer:", err)
		return exitUnavailable
	case rerr != nil && rerr.Code == rpcMethodNotFound && method == "cli":
		fmt.Fprintln(e.stderr, "this Syncer is too old for syncer-cli: update Syncer")
		return exitUnavailable
	case rerr != nil:
		fmt.Fprintln(e.stderr, rerr.Message)
		if rerr.Code == rpcInvalidParams {
			return exitUsage
		}
		return exitFailed
	}
	if method == "cli" {
		var r struct {
			Protocol int             `json:"protocol"`
			Output   json.RawMessage `json:"output"`
		}
		if json.Unmarshal(result, &r) != nil || r.Protocol != protocol {
			fmt.Fprintln(e.stderr, "this syncer-cli doesn't match your Syncer: reinstall Syncer to update the CLI")
			return exitUnavailable
		}
		result = r.Output
	}
	printResult(e.stdout, result)
	return exitOK
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// printResult writes JSON indented, and a text answer (help) as it is.
func printResult(w io.Writer, result json.RawMessage) {
	var text string
	if json.Unmarshal(result, &text) == nil {
		fmt.Fprint(w, text)
		if !strings.HasSuffix(text, "\n") {
			fmt.Fprintln(w)
		}
		return
	}
	var out bytes.Buffer
	if json.Indent(&out, result, "", "  ") != nil {
		out.Reset()
		out.Write(result)
	}
	fmt.Fprintln(w, out.String())
}

// splitTimeout takes --timeout <duration> out of args (before a "--").
func splitTimeout(args []string) (time.Duration, []string, error) {
	var d time.Duration
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		value, ok := strings.CutPrefix(a, "--timeout=")
		if !ok && a != "--timeout" {
			rest = append(rest, a)
			continue
		}
		if !ok {
			if i+1 >= len(args) {
				return 0, nil, errors.New("--timeout needs a duration, like 10m")
			}
			i++
			value = args[i]
		}
		var err error
		if d, err = parseDuration(value); err != nil || d <= 0 {
			return 0, nil, fmt.Errorf("--timeout %q isn't a duration like 30s or 10m", value)
		}
	}
	return d, rest, nil
}

// parseDuration reads 90s, 10m, 1h or plain seconds.
func parseDuration(s string) (time.Duration, error) {
	if n, err := strconv.ParseInt(s, 10, 32); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return time.ParseDuration(s)
}

// timeoutFor is how long to wait for a command by default: Syncer's own
// limits for the commands that can take long. Moving a big game's saves
// between accounts, or saving them as a restore point first, takes a while.
func timeoutFor(args []string) time.Duration {
	if len(args) == 0 {
		return defaultTimeout
	}
	switch strings.ToLower(args[0]) {
	case "sync", "backup", "restore", "snapshot", "get-newer", "account":
		return longTimeout
	case "folder":
		if len(args) > 1 && (strings.EqualFold(args[1], "add") || strings.EqualFold(args[1], "accept")) {
			return longTimeout
		}
	case "call":
		if len(args) > 1 {
			switch args[1] {
			case "addFolder", "acceptWaiting", "syncNow", "backupNow", "restore", "snapshot", "getNewer",
				"switchAccount", "splitGame", "mergeGame":
				return longTimeout
			}
		}
	}
	return defaultTimeout
}

// request is the API call for args: "call <method> [json | --stdin]" as it
// is (--stdin: the params come from stdin, which keeps PowerShell from
// stripping the quotes out of them), anything else as the cli method, which
// Syncer parses.
func request(args []string, cwd string, stdin io.Reader) (string, json.RawMessage, error) {
	if len(args) > 0 && args[0] == "call" {
		if len(args) < 2 || len(args) > 3 || args[1] == "" || strings.HasPrefix(args[1], "-") {
			return "", nil, errors.New("usage: syncer-cli call <method> [json params | --stdin]")
		}
		var params json.RawMessage
		if len(args) == 3 {
			raw := []byte(args[2])
			if args[2] == "--stdin" {
				if stdin == nil {
					return "", nil, errors.New("no standard input to read the params from")
				}
				b, err := io.ReadAll(io.LimitReader(stdin, maxStdin+1))
				if err != nil {
					return "", nil, fmt.Errorf("reading the params: %w", err)
				}
				if len(b) > maxStdin {
					return "", nil, errors.New("the params are too long")
				}
				raw = bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))) // PowerShell may send a BOM
				if len(raw) == 0 {
					return args[1], nil, nil
				}
			}
			if !json.Valid(raw) {
				if args[2] != "--stdin" {
					// Windows PowerShell drops the quotes inside an argument.
					return "", nil, errors.New("the params aren't valid JSON (in PowerShell, pipe them in: '{\"id\":\"x\"}' | syncer-cli call <method> --stdin)")
				}
				return "", nil, errors.New("the params aren't valid JSON")
			}
			params = json.RawMessage(raw)
		}
		return args[1], params, nil
	}
	if args == nil {
		args = []string{}
	}
	params, err := json.Marshal(map[string]any{"args": args, "cwd": cwd})
	return "cli", params, err
}

// connect dials Syncer, starting "Syncer.exe --api" when nothing serves the
// pipe yet, and makes sure the pipe is Syncer's (served as this user).
func connect(e env) (net.Conn, error) {
	conn, err := dial(e.pipe)
	if err != nil {
		if err := e.start(); err != nil {
			return nil, fmt.Errorf("couldn't start Syncer: %w", err)
		}
		deadline := time.Now().Add(e.startFor)
		for err != nil && time.Now().Before(deadline) {
			time.Sleep(200 * time.Millisecond)
			conn, err = dial(e.pipe)
		}
		if err != nil {
			return nil, errors.New("Syncer didn't start")
		}
	}
	if err := checkServer(conn, e.me); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func dial(pipe string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return winio.DialPipeContext(ctx, pipe)
}

// checkServer makes sure the pipe is served by a process of the user me, so
// another account can't pose as Syncer.
func checkServer(conn net.Conn, me *windows.SID) error {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("can't check who serves the Syncer pipe")
	}
	var pid uint32
	if r, _, err := procGetNamedPipeServerProcessID.Call(f.Fd(), uintptr(unsafe.Pointer(&pid))); r == 0 {
		return fmt.Errorf("can't check who serves the Syncer pipe: %w", err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("can't check who serves the Syncer pipe: %w", err)
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("can't check who serves the Syncer pipe: %w", err)
	}
	defer tok.Close()
	theirs, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("can't check who serves the Syncer pipe: %w", err)
	}
	if !windows.EqualSid(theirs.User.Sid, me) {
		return errors.New("the Syncer pipe belongs to another user: not using it")
	}
	return nil
}

var procGetNamedPipeServerProcessID = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeServerProcessId")

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// call sends one request and waits up to timeout for its answer.
func call(conn net.Conn, method string, params json.RawMessage, timeout time.Duration) (json.RawMessage, *rpcError, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, nil, err
	}
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, nil, err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, nil, err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), maxLine)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return nil, nil, fmt.Errorf("Syncer's answer isn't JSON: %w", err)
		}
		if string(m.ID) != "1" {
			continue // a notification
		}
		return m.Result, m.Error, nil
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	return nil, nil, io.ErrUnexpectedEOF
}

// startSyncer starts "Syncer.exe --api", which serves the API without a
// window until it's idle.
func startSyncer() error {
	exe, ok := findSyncer()
	if !ok {
		return errors.New("Syncer.exe not found; is Syncer installed?")
	}
	cmd := exec.Command(exe, "--api")
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// findSyncer finds Syncer.exe: next to this CLI, where the installer put
// it, or in the default install folder.
func findSyncer() (string, bool) {
	var candidates []string
	if self, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(self), "Syncer.exe"))
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\ApolloFSyncer`, registry.QUERY_VALUE); err == nil {
		if icon, _, err := k.GetStringValue("DisplayIcon"); err == nil {
			candidates = append(candidates, strings.Trim(strings.SplitN(icon, ",", 2)[0], `" `))
		}
		k.Close()
	}
	if local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil {
		candidates = append(candidates, filepath.Join(local, "Programs", "Syncer", "Syncer.exe"))
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() && filepath.IsAbs(c) && strings.EqualFold(filepath.Base(c), "Syncer.exe") {
			return c, true
		}
	}
	return "", false
}
