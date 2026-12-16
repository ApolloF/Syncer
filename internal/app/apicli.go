package app

// The "cli" method: syncer-cli sends its command line as it was typed, and
// Syncer turns it into one of the API's methods here. The CLI only connects
// and prints, so it rarely needs a new version. docs/cli.md lists the
// commands.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ApolloF/syncer/internal/mods"
)

const cliMaxArgs = 200

// cliInput is a parsed command line: the words after the command, its
// flags (a flag without a value holds "") and the folder it was typed in.
type cliInput struct {
	args  []string
	flags map[string]string
	cwd   string
}

func (in cliInput) has(flag string) bool {
	_, ok := in.flags[flag]
	return ok
}

// path is argument i as a full path, relative ones taken from where the
// command was typed.
func (in cliInput) path(i int) (string, error) {
	p := in.args[i]
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	if filepath.VolumeName(p) != "" || in.cwd == "" {
		return "", fmt.Errorf("give the full path of %q", p)
	}
	return filepath.Join(in.cwd, p), nil
}

// cliCommand is one command: the words that pick it, what may follow them
// (min to max arguments, max < 0 for any number, and flags: true when the
// flag takes a value) and how that becomes the params of method.
type cliCommand struct {
	name     string
	usage    string
	about    string
	method   string
	min, max int
	flags    map[string]bool
	params   func(in cliInput) (any, error)
}

func idParams(in cliInput) (any, error) { return map[string]any{"id": in.args[0]}, nil }

func onOffParams(in cliInput) (any, error) {
	switch strings.ToLower(in.args[1]) {
	case "on":
		return map[string]any{"id": in.args[0], "on": true}, nil
	case "off":
		return map[string]any{"id": in.args[0], "on": false}, nil
	}
	return nil, fmt.Errorf("say on or off, not %q", in.args[1])
}

var cliCommands = []cliCommand{
	{name: "status", method: "status",
		about: "Syncer's state: Syncthing, the pause, the last backup"},
	{name: "folders", method: "games",
		about: "every save folder Syncer looks after, with its id"},
	{name: "suggestions", usage: "[--refresh]", method: "suggestions", flags: map[string]bool{"refresh": false},
		about:  "save folders found on this PC that aren't added yet (--refresh: update the game database first)",
		params: func(in cliInput) (any, error) { return map[string]any{"refresh": in.has("refresh")}, nil }},
	{name: "folder add", usage: "<path> [--label L] [--backup-only]", method: "addFolder", min: 1, max: 1,
		flags: map[string]bool{"label": true, "backup-only": false},
		about: "sync and back up a folder (--backup-only: back it up without syncing)",
		params: func(in cliInput) (any, error) {
			p, err := in.path(0)
			if err != nil {
				return nil, err
			}
			return map[string]any{"label": in.flags["label"], "path": p, "sync": !in.has("backup-only")}, nil
		}},
	{name: "folder remove", usage: "<id>", method: "removeFolder", min: 1, max: 1, params: idParams,
		about: "stop syncing and backing up a folder on this PC; its saves and its backup stay"},
	{name: "folder skip", usage: "<id> [pattern...]", method: "setSkipped", min: 1, max: -1,
		about: "set the file patterns this PC skips in a folder, replacing the old ones (none: skip nothing)",
		params: func(in cliInput) (any, error) {
			return map[string]any{"id": in.args[0], "patterns": append([]string{}, in.args[1:]...)}, nil
		}},
	{name: "folder sync", usage: "<id> on|off", method: "setFolderSync", min: 2, max: 2, params: onOffParams,
		about: "sync a folder with your other PCs, or only back it up"},
	{name: "folder backup", usage: "<id> on|off", method: "setFolderBackup", min: 2, max: 2, params: onOffParams,
		about: "back a folder up, or not"},
	{name: "pause", usage: "<duration>", method: "pause", min: 1, max: 1,
		about: "pause syncing and automatic backups for 1m to 7d",
		params: func(in cliInput) (any, error) {
			d, err := parseCLIDuration(in.args[0])
			if err != nil {
				return nil, err
			}
			if d < time.Minute || d > maxPause {
				return nil, errors.New("a pause lasts from 1 minute to 7 days")
			}
			return map[string]any{"until": time.Now().Add(d).Unix()}, nil
		}},
	{name: "resume", method: "resume",
		about: "end a pause now"},
	{name: "sync", usage: "[<id>...]", method: "syncNow", max: -1,
		about: "sync folders now and wait until they're up to date (no ids: every synced folder)",
		params: func(in cliInput) (any, error) {
			return map[string]any{"ids": in.args, "timeoutMs": (2 * time.Minute).Milliseconds()}, nil
		}},
	{name: "backup", usage: "[--wait]", method: "backupNow", flags: map[string]bool{"wait": false},
		about: "back up now (--wait: until the backup has finished)",
		params: func(in cliInput) (any, error) {
			return map[string]any{"wait": in.has("wait"), "timeoutMs": (30 * time.Minute).Milliseconds()}, nil
		}},
	{name: "restore-points", usage: "<id>", method: "restorePoints", min: 1, max: 1, params: idParams,
		about: "a folder's restore points, newest first"},
	{name: "restore", usage: "<id> [--point <unix>]", method: "restore", min: 1, max: 1, flags: map[string]bool{"point": true},
		about: "put a folder's backup back in place (--point: a restore point's \"at\"; default the latest)",
		params: func(in cliInput) (any, error) {
			p := map[string]any{"id": in.args[0]}
			if in.has("point") {
				n, err := strconv.ParseInt(in.flags["point"], 10, 64)
				if err != nil || n <= 0 {
					return nil, errors.New("--point is a restore point's \"at\" from restore-points")
				}
				p["point"] = n
			}
			return p, nil
		}},
	{name: "help", about: "this list"},
}

// parseCLIDuration reads 90m, 2h30m, 7d or plain seconds.
func parseCLIDuration(s string) (time.Duration, error) {
	if n, err := strconv.ParseInt(s, 10, 32); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q isn't a duration like 90m, 2h or 7d", s)
	}
	return d, nil
}

// parseCLI finds the command argv asks for and reads its arguments and flags.
func parseCLI(argv []string, cwd string) (*cliCommand, cliInput, error) {
	in := cliInput{flags: map[string]string{}, cwd: cwd}
	var cmd *cliCommand
	for i := range cliCommands {
		words := strings.Fields(cliCommands[i].name)
		if len(argv) >= len(words) && strings.EqualFold(strings.Join(argv[:len(words)], " "), cliCommands[i].name) {
			cmd = &cliCommands[i]
			argv = argv[len(words):]
			break
		}
	}
	if cmd == nil {
		if len(argv) > 0 && strings.EqualFold(argv[0], "folder") {
			return nil, in, errors.New("folder needs one of: add, remove, skip, sync, backup")
		}
		return nil, in, fmt.Errorf("unknown command %q", strings.Join(argv, " "))
	}
	flagsDone := false
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if flagsDone || !strings.HasPrefix(a, "--") {
			in.args = append(in.args, a)
			continue
		}
		if a == "--" {
			flagsDone = true
			continue
		}
		name, value, hasValue := strings.Cut(a[2:], "=")
		takes, ok := cmd.flags[name]
		switch {
		case !ok:
			return nil, in, fmt.Errorf("%s has no --%s", cmd.name, name)
		case takes && !hasValue:
			if i+1 >= len(argv) {
				return nil, in, fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = argv[i]
		case !takes && hasValue:
			return nil, in, fmt.Errorf("--%s takes no value", name)
		}
		in.flags[name] = value
	}
	if len(in.args) < cmd.min || cmd.max >= 0 && len(in.args) > cmd.max {
		return nil, in, fmt.Errorf("usage: %s", strings.TrimSpace(cmd.name+" "+cmd.usage))
	}
	return cmd, in, nil
}

// cliHelp lists the commands.
func cliHelp() string {
	lines := [][2]string{}
	for _, c := range cliCommands {
		lines = append(lines, [2]string{strings.TrimSpace(c.name + " " + c.usage), c.about})
	}
	lines = append(lines, [2]string{"call <method> [json]", "send one API method as it is (docs/api.md)"})
	width := 0
	for _, l := range lines {
		width = max(width, len(l[0]))
	}
	var sb strings.Builder
	sb.WriteString("Usage: syncer-cli [--timeout <duration>] <command>\n\nCommands:\n")
	for _, l := range lines {
		fmt.Fprintf(&sb, "  %-*s  %s\n", width, l[0], l[1])
	}
	sb.WriteString("\n<id> is a folder's id from \"folders\". Durations: 90m, 2h30m, 7d or seconds.\n")
	sb.WriteString("--timeout: how long to wait for Syncer (default 2m; 35m for folder add, sync, backup and restore).\n")
	sb.WriteString("Output is JSON. Exit codes: 0 done, 1 failed, 2 wrong command, 3 Syncer unavailable or switched off.\n")
	return sb.String()
}

// cli runs a command line from syncer-cli: params {args, cwd}, result
// {protocol, output} where output is what the method returned.
func (s *apiServer) cli(ctx context.Context, ac *apiConn, raw json.RawMessage) (any, *rpcError) {
	p, perr := rpcParams[struct {
		Args []string `json:"args"`
		Cwd  string   `json:"cwd"`
	}](raw)
	if perr != nil {
		return nil, perr
	}
	if len(p.Args) > cliMaxArgs {
		return nil, &rpcError{rpcInvalidParams, "too many arguments"}
	}
	if p.Cwd != "" && !filepath.IsAbs(p.Cwd) {
		return nil, &rpcError{rpcInvalidParams, "cwd must be a full path"}
	}
	if len(p.Args) == 0 {
		p.Args = []string{"help"}
	}
	cmd, in, err := parseCLI(p.Args, p.Cwd)
	if err != nil {
		return nil, &rpcError{rpcInvalidParams, err.Error() + " (syncer-cli help lists the commands)"}
	}
	var res any
	var rerr *rpcError
	switch {
	case cmd.name == "help":
		res = cliHelp()
	case cmd.method == "syncNow" && len(in.args) == 0:
		res, rerr = s.syncAll(ctx)
	default:
		var params any
		if cmd.params != nil {
			if params, err = cmd.params(in); err != nil {
				return nil, &rpcError{rpcInvalidParams, err.Error()}
			}
		}
		b, err := json.Marshal(params)
		if err != nil {
			return nil, failed(err)
		}
		res, rerr = s.call(ctx, ac, cmd.method, b)
	}
	if rerr != nil {
		return nil, rerr
	}
	return map[string]any{"protocol": apiProtocol, "output": res}, nil
}

// syncAll syncs every synced folder (deployed mods only change from
// Syncer's window, see syncNow).
func (s *apiServer) syncAll(ctx context.Context) (any, *rpcError) {
	fs, err := s.b.folders(ctx)
	if err != nil {
		return nil, failed(err)
	}
	var ids []string
	for _, f := range fs {
		if f.Sync && f.Kind != mods.KindDeployed {
			ids = append(ids, f.ID)
		}
	}
	if len(ids) == 0 {
		return []apiSyncResult{}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.b.syncNow(cctx, ids), nil
}
