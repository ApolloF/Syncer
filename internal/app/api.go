package app

// The launcher API: a local JSON-RPC 2.0 service on the named pipe
// \\.\pipe\syncer, for game launchers such as Seaglass. Only the
// current Windows user can connect, and never over the network. The
// protocol is in docs/api.md.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ApolloF/syncer/internal/accounts"
	"github.com/ApolloF/syncer/internal/backup"
	"github.com/ApolloF/syncer/internal/conflict"
	"github.com/ApolloF/syncer/internal/discover"
	"github.com/ApolloF/syncer/internal/features"
	"github.com/ApolloF/syncer/internal/logx"
	"github.com/ApolloF/syncer/internal/mods"
	"github.com/ApolloF/syncer/internal/paths"
	"github.com/ApolloF/syncer/internal/store"
)

const (
	apiPipe     = `\\.\pipe\syncer`
	apiProtocol = 1
	apiMaxLine  = 1 << 20 // bytes per request
	apiMaxGames = 20000
)

// JSON-RPC error codes.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcFailed         = -32000 // the call was valid but didn't work (message says why)
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// ---- what the API reports ----

type apiStatus struct {
	Protocol   int       `json:"protocol"`
	Version    string    `json:"version"`
	Window     bool      `json:"window"`    // served by the Syncer window (false: the --api helper)
	Syncthing  bool      `json:"syncthing"` // Syncthing runs and answers
	Paused     bool      `json:"paused"`    // syncing and automatic backups are paused
	PausedTill time.Time `json:"pausedUntil,omitzero"`
	BackingUp  bool      `json:"backingUp"`
	LastBackup time.Time `json:"lastBackup,omitzero"` // last backup without errors
	Games      int       `json:"games"`
	Conflicts  int       `json:"conflicts"`
	// CurrentOp is what Syncer is busy with ("" when nothing): switching,
	// splitting, merging, snapshot, accepting, backingUp. BusyReason says
	// what it is at, in plain words.
	CurrentOp  string `json:"currentOp"`
	BusyReason string `json:"busyReason"`
	// ActiveAccount is the id of the account playing on this PC ("" with
	// accounts off), ActiveName its name.
	ActiveAccount string `json:"activeAccount"`
	ActiveName    string `json:"activeName,omitempty"`
	// WaitingCount: folders your other PCs share that wait for your OK
	// here (waiting lists them, with the rest they offer).
	WaitingCount int `json:"waitingCount"`
}

// apiFolder is one save folder Syncer looks after.
type apiFolder struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Path      string    `json:"path"`
	Sync      bool      `json:"sync"`   // synced with other PCs (false: only backed up)
	Backup    bool      `json:"backup"` // backed up
	State     string    `json:"state"`  // Syncthing's state: idle, scanning, syncing, …; backup-only, off, paused
	NeedBytes int64     `json:"needBytes"`
	Errors    int       `json:"errors"`
	Problem   string    `json:"problem,omitempty"` // what's wrong, in plain words
	Conflicts int       `json:"conflicts"`
	Exists    bool      `json:"exists"`
	Modified  time.Time `json:"modified,omitzero"`
	BackedUp  time.Time `json:"backedUp,omitzero"`
	NewerOn   string    `json:"newerOn,omitempty"` // another PC backed up a newer save that isn't here yet
	NewerAt   time.Time `json:"newerAt,omitzero"`
	// NewerCanGet: getNewer can take it from that PC's backup now.
	NewerCanGet bool `json:"newerCanGet,omitempty"`
	// Kind is set for mod folders ("mods", "mods-profiles", "mods-deployed").
	Kind string `json:"kind,omitempty"`
	// Account: the game has separate saves per account, and these are this
	// account's (the one playing on this PC).
	Account string `json:"account,omitempty"`
	// Skipped: file patterns this PC neither syncs nor backs up (setSkipped).
	Skipped []string `json:"skipped"`
	// RuntimeData: a console runtime's data folder (<title id>\saves inside).
	RuntimeData bool `json:"runtimeData"`
}

// apiSuggestion is a save folder found on this PC that isn't added yet.
type apiSuggestion struct {
	Label       string `json:"label"`
	Path        string `json:"path"`
	RuntimeData bool   `json:"runtimeData"`
	Kind        string `json:"kind,omitempty"` // mod folders, as in apiFolder
}

// apiAccounts describes the accounts (separate saves per person).
type apiAccounts struct {
	Enabled  bool         `json:"enabled"`
	Active   string       `json:"active,omitempty"` // account id playing on this PC
	Accounts []apiAccount `json:"accounts"`
	Split    []apiSplit   `json:"split"` // games with separate saves per account
}

type apiAccount struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Color  string `json:"color,omitempty"`
	Active bool   `json:"active"`
}

type apiSplit struct {
	Game     string   `json:"game"` // the id shown by games is game.u-<account>
	Label    string   `json:"label"`
	Accounts []string `json:"accounts"`
}

func folderFromView(v FolderView) apiFolder {
	return apiFolder{ID: v.ID, Label: v.Label, Path: v.Path, Sync: v.Sync, Backup: v.Backup, State: v.State,
		NeedBytes: v.NeedBytes, Errors: v.Errors, Problem: v.Problem, Conflicts: v.Conflicts, Exists: v.Exists, Modified: v.Modified,
		BackedUp: v.BackedUp, NewerOn: v.NewerOn, NewerAt: v.NewerAt, NewerCanGet: v.NewerCanGet,
		Kind: v.Kind, Account: v.Account, Skipped: append([]string{}, v.Exclude...),
		RuntimeData: v.Kind == "" && discover.IsRuntimeData(v.Path)}
}

type apiSyncResult struct {
	ID        string `json:"id"`
	Done      bool   `json:"done"` // up to date with the other PCs (or nothing to sync)
	State     string `json:"state"`
	NeedBytes int64  `json:"needBytes"`
}

// apiWaiting is a folder another PC shares that this PC doesn't sync yet.
type apiWaiting struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	From  string `json:"from"` // the PC that shares it
	// Path is where its saves go on this PC ("" when Syncer can't tell:
	// Custom, give the path when accepting).
	Path   string `json:"path"`
	Custom bool   `json:"custom"`
	// Reason is why it isn't synced yet: "ask" (waits for your OK), "choose"
	// (pick where), "pending" (it is added on its own shortly), or why
	// Syncer leaves it alone (e.g. "notInstalled").
	Reason string `json:"reason"`
	// NeedsOK: it waits for you (counted in status.waitingCount).
	NeedsOK bool   `json:"needsOK"`
	Kind    string `json:"kind,omitempty"` // mod folders and launcher data ("launcher")
	SizeGB  int    `json:"sizeGB,omitempty"`
}

// apiAccepted is what acceptWaiting did.
type apiAccepted struct {
	Folder apiFolder `json:"folder"`
	// SetAside is where the files that were in the folder went (replace),
	// RestorePoint the restore point they were saved as (unix seconds).
	SetAside     string `json:"setAside,omitempty"`
	RestorePoint int64  `json:"restorePoint,omitempty"`
}

// apiSnapshot is a restore point taken on request.
type apiSnapshot struct {
	ID    string `json:"id"`
	Files int    `json:"files"`
	At    int64  `json:"at,omitempty"` // the point's "at" for restore (0: nothing to save)
}

// apiFolderConflicts is one folder's unresolved conflicts.
type apiFolderConflicts struct {
	ID        string              `json:"id"`
	Label     string              `json:"label"`
	Conflicts []conflict.Conflict `json:"conflicts"`
}

type apiBackupResult struct {
	Started  bool      `json:"started"`
	Finished bool      `json:"finished"`
	OK       bool      `json:"ok"`
	At       time.Time `json:"at,omitzero"`
	Copied   int       `json:"copied"`
	Errors   []string  `json:"errors,omitempty"`
}

// apiGame is a game a launcher knows about, sent with registerGames.
type apiGame struct {
	Title      string `json:"title"`
	Dir        string `json:"dir,omitempty"`
	SteamAppID int    `json:"steamAppId,omitempty"`
	GogID      string `json:"gogId,omitempty"`
}

// apiBackend is what the API asks of Syncer (a fake one in tests).
type apiBackend interface {
	status(ctx context.Context) apiStatus
	folders(ctx context.Context) ([]apiFolder, error)
	syncNow(ctx context.Context, ids []string) []apiSyncResult
	backupNow(ctx context.Context, ids []string, wait bool) (apiBackupResult, error)
	snapshot(ctx context.Context, id string) (apiSnapshot, error)
	conflicts(id string) ([]conflict.Conflict, error)
	resolveConflict(id, copyRel string, useCopy bool) error
	getNewer(ctx context.Context, id string) (int, error)
	open() error
	accounts() apiAccounts
	switchAccount(ctx context.Context, id string) error
	// splitGame gives every account its own saves of folder id, whose saves
	// are owner's; emptyOthers leaves the other accounts without saves
	// instead of giving them a copy.
	splitGame(ctx context.Context, id, owner string, emptyOthers bool) error
	mergeGame(ctx context.Context, game, keep string) error
	// waiting lists the folders other PCs share that this one doesn't sync.
	waiting(ctx context.Context) ([]apiWaiting, error)
	// acceptWaiting syncs a waiting folder at path ("" for where Syncer
	// would put it); mode says what happens to files already there:
	// "replace", "merge" or "" (refused when there are any).
	acceptWaiting(ctx context.Context, id, path, mode string) (apiAccepted, error)
	launcherData(ctx context.Context, launcher, path string) (apiLauncherData, error)

	// Configuration (docs/api.md): what the Games page and a folder's
	// settings do. Nothing here deletes saves or backups.
	suggestions(refresh bool) ([]apiSuggestion, error)
	addFolder(label, path string, sync bool) (apiFolder, error)
	removeFolder(id string) error
	setSkipped(id string, patterns []string) error
	setFolderSync(id string, on bool) error
	setFolderBackup(id string, on bool) error
	pause(until int64) error
	resume() error
	restorePoints(id string) (RestorePointsView, error)
	restore(id string, point int64) (int, error)
}

// ---- the server ----

type apiServer struct {
	b  apiBackend
	ln net.Listener

	mu       sync.Mutex
	conns    int
	lastUsed time.Time
	subs     map[*apiConn]bool
	games    []apiGame
	gamesAt  string // file registered games are kept in ("" in tests)
	lastSig  string
	stopPoll context.CancelFunc
}

// listenAPI opens the pipe. It fails when another Syncer already serves it.
func listenAPI(name string) (net.Listener, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	// Protected DACL: full access for this user only (not even administrators).
	return winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    64 << 10,
		OutputBufferSize:   64 << 10,
	})
}

func currentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

func newAPIServer(b apiBackend, ln net.Listener, gamesFile string) *apiServer {
	s := &apiServer{b: b, ln: ln, subs: map[*apiConn]bool{}, lastUsed: time.Now(), gamesAt: gamesFile}
	if gamesFile != "" {
		if data, err := os.ReadFile(gamesFile); err == nil {
			_ = json.Unmarshal(data, &s.games)
		}
	}
	return s
}

// serve accepts connections until the listener is closed.
func (s *apiServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

// idleFor reports how long nobody has been connected.
func (s *apiServer) idleFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns > 0 {
		return 0
	}
	return time.Since(s.lastUsed)
}

type apiConn struct {
	c  net.Conn
	mu sync.Mutex
}

func (ac *apiConn) send(m rpcMessage) {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	ac.mu.Lock()
	defer ac.mu.Unlock()
	_ = ac.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, _ = ac.c.Write(append(b, '\n'))
}

func (s *apiServer) handle(c net.Conn) {
	ac := &apiConn{c: c}
	s.mu.Lock()
	s.conns++
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
		s.mu.Lock()
		s.conns--
		s.lastUsed = time.Now()
		delete(s.subs, ac)
		s.mu.Unlock()
		c.Close()
	}()
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64<<10), apiMaxLine)
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			ac.send(rpcMessage{ID: json.RawMessage("null"), Error: &rpcError{rpcParseError, "not valid JSON"}})
			continue
		}
		if req.JSONRPC != "2.0" || req.Method == "" {
			ac.send(rpcMessage{ID: idOrNull(req.ID), Error: &rpcError{rpcInvalidRequest, "not a JSON-RPC 2.0 request"}})
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, rerr := s.call(ctx, ac, req.Method, req.Params)
			if len(req.ID) == 0 {
				return // a notification: no answer
			}
			if rerr != nil {
				ac.send(rpcMessage{ID: req.ID, Error: rerr})
			} else {
				ac.send(rpcMessage{ID: req.ID, Result: res})
			}
		}()
	}
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func rpcParams[T any](raw json.RawMessage) (T, *rpcError) {
	var v T
	if len(raw) == 0 || string(raw) == "null" {
		return v, nil
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, &rpcError{rpcInvalidParams, "bad params: " + err.Error()}
	}
	return v, nil
}

func failed(err error) *rpcError { return &rpcError{rpcFailed, err.Error()} }

// timeoutOf turns a timeoutMs parameter into a duration within limits.
func timeoutOf(ms int, def, most time.Duration) time.Duration {
	d := time.Duration(ms) * time.Millisecond
	if ms <= 0 {
		return def
	}
	return min(d, most)
}

func (s *apiServer) call(ctx context.Context, ac *apiConn, method string, raw json.RawMessage) (any, *rpcError) {
	switch method {
	case "status":
		st := s.b.status(ctx)
		st.Protocol, st.Version = apiProtocol, version
		return st, nil

	case "games":
		fs, err := s.b.folders(ctx)
		if err != nil {
			return nil, failed(err)
		}
		if fs == nil {
			fs = []apiFolder{}
		}
		return fs, nil

	case "gameStatus":
		p, perr := rpcParams[apiGame](raw)
		if perr != nil {
			return nil, perr
		}
		if p.Title == "" && p.Dir == "" && p.SteamAppID <= 0 {
			return nil, &rpcError{rpcInvalidParams, "give a title, dir or steamAppId"}
		}
		fs, err := s.b.folders(ctx)
		if err != nil {
			return nil, failed(err)
		}
		mine := s.match(p, fs)
		return map[string]any{"known": len(mine) > 0, "folders": mine}, nil

	case "syncNow":
		p, perr := rpcParams[struct {
			IDs       []string `json:"ids"`
			TimeoutMs int      `json:"timeoutMs"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if len(p.IDs) == 0 || len(p.IDs) > 100 {
			return nil, &rpcError{rpcInvalidParams, "give 1 to 100 folder ids"}
		}
		cctx, cancel := context.WithTimeout(ctx, timeoutOf(p.TimeoutMs, 30*time.Second, 2*time.Minute))
		defer cancel()
		return s.b.syncNow(cctx, p.IDs), nil

	case "backupNow":
		p, perr := rpcParams[struct {
			IDs       []string `json:"ids"`
			Wait      bool     `json:"wait"`
			TimeoutMs int      `json:"timeoutMs"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if len(p.IDs) > 100 || slices.Contains(p.IDs, "") {
			return nil, &rpcError{rpcInvalidParams, "give up to 100 folder ids"}
		}
		cctx, cancel := context.WithTimeout(ctx, timeoutOf(p.TimeoutMs, 2*time.Minute, 30*time.Minute))
		defer cancel()
		r, err := s.b.backupNow(cctx, p.IDs, p.Wait)
		if err != nil {
			return nil, failed(err)
		}
		return r, nil

	case "snapshot":
		p, perr := rpcParams[apiID](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr != nil {
			return nil, perr
		}
		logx.Printf("api: snapshot %s", p.ID)
		r, err := s.b.snapshot(ctx, p.ID)
		if err != nil {
			return nil, failed(err)
		}
		return r, nil

	case "allConflicts":
		fs, err := s.b.folders(ctx)
		if err != nil {
			return nil, failed(err)
		}
		out := []apiFolderConflicts{}
		for _, f := range fs {
			if f.Conflicts == 0 {
				continue
			}
			cs, err := s.b.conflicts(f.ID)
			if err != nil || len(cs) == 0 {
				continue
			}
			out = append(out, apiFolderConflicts{ID: f.ID, Label: f.Label, Conflicts: cs})
		}
		return out, nil

	case "conflicts":
		p, perr := rpcParams[struct {
			ID string `json:"id"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		cs, err := s.b.conflicts(p.ID)
		if err != nil {
			return nil, failed(err)
		}
		if cs == nil {
			cs = []conflict.Conflict{}
		}
		return cs, nil

	case "resolveConflict":
		p, perr := rpcParams[struct {
			ID      string `json:"id"`
			Copy    string `json:"copy"`
			UseCopy bool   `json:"useCopy"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.ID == "" || p.Copy == "" {
			return nil, &rpcError{rpcInvalidParams, "give the folder id and the conflict copy"}
		}
		if err := s.b.resolveConflict(p.ID, p.Copy, p.UseCopy); err != nil {
			return nil, failed(err)
		}
		return true, nil

	case "getNewer":
		p, perr := rpcParams[struct {
			ID string `json:"id"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.ID == "" {
			return nil, &rpcError{rpcInvalidParams, "give the folder id"}
		}
		n, err := s.b.getNewer(ctx, p.ID)
		if err != nil {
			return nil, failed(err)
		}
		return map[string]int{"files": n}, nil

	case "open":
		if err := s.b.open(); err != nil {
			return nil, failed(err)
		}
		return true, nil

	case "registerGames":
		p, perr := rpcParams[struct {
			Games []apiGame `json:"games"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if len(p.Games) > apiMaxGames {
			return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("at most %d games", apiMaxGames)}
		}
		var keep []apiGame
		for _, g := range p.Games {
			g.Title = strings.TrimSpace(g.Title)
			if g.Title == "" || len(g.Title) > 200 || len(g.Dir) > 1024 || len(g.GogID) > 32 {
				continue
			}
			if g.Dir != "" && !filepath.IsAbs(g.Dir) {
				g.Dir = ""
			}
			keep = append(keep, g)
		}
		s.mu.Lock()
		s.games = keep
		file := s.gamesAt
		s.mu.Unlock()
		if file != "" {
			if err := store.WriteJSON(file, keep); err != nil {
				logx.Printf("api: saving launcher games: %v", err)
			}
		}
		return map[string]int{"games": len(keep)}, nil

	case "accounts":
		return s.b.accounts(), nil

	case "switchAccount":
		p, perr := rpcParams[struct {
			ID string `json:"id"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.ID == "" {
			return nil, &rpcError{rpcInvalidParams, "give the account id"}
		}
		id, err := resolveAccount(s.b.accounts(), p.ID)
		if err != nil {
			return nil, failed(err)
		}
		if err := s.b.switchAccount(ctx, id); err != nil {
			return nil, failed(err)
		}
		return true, nil

	case "splitGame":
		p, perr := rpcParams[struct {
			ID     string `json:"id"`
			Owner  string `json:"owner"`
			Others string `json:"others"` // "copy" (default) or "empty"
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.ID == "" || p.Owner == "" {
			return nil, &rpcError{rpcInvalidParams, "give the folder id and whose saves it holds (owner)"}
		}
		if p.Others != "" && p.Others != "copy" && p.Others != "empty" {
			return nil, &rpcError{rpcInvalidParams, `others is "copy" or "empty"`}
		}
		owner, err := resolveAccount(s.b.accounts(), p.Owner)
		if err != nil {
			return nil, failed(err)
		}
		logx.Printf("api: splitGame %s (owner %s, others: %s)", p.ID, owner, cmpOr(p.Others, "copy"))
		if err := s.b.splitGame(ctx, p.ID, owner, p.Others == "empty"); err != nil {
			return nil, failed(err)
		}
		return true, nil

	case "mergeGame":
		p, perr := rpcParams[struct {
			Game string `json:"game"`
			Keep string `json:"keep"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.Game == "" || p.Keep == "" {
			return nil, &rpcError{rpcInvalidParams, "give the game and whose saves to keep (keep)"}
		}
		keep, err := resolveAccount(s.b.accounts(), p.Keep)
		if err != nil {
			return nil, failed(err)
		}
		game := p.Game
		if g, _, ok := accounts.ParseFolderID(game); ok {
			game = g // an account's folder id names its game too
		}
		logx.Printf("api: mergeGame %s (keep %s)", game, keep)
		if err := s.b.mergeGame(ctx, game, keep); err != nil {
			return nil, failed(err)
		}
		return true, nil

	case "waiting":
		ws, err := s.b.waiting(ctx)
		if err != nil {
			return nil, failed(err)
		}
		if ws == nil {
			ws = []apiWaiting{}
		}
		return ws, nil

	case "acceptWaiting":
		p, perr := rpcParams[struct {
			ID   string `json:"id"`
			Path string `json:"path"`
			Mode string `json:"mode"` // "replace", "merge" or ""
		}](raw)
		if perr != nil {
			return nil, perr
		}
		switch {
		case p.ID == "":
			perr = &rpcError{rpcInvalidParams, "give the waiting folder's id"}
		case p.Path != "" && !filepath.IsAbs(p.Path):
			perr = &rpcError{rpcInvalidParams, "give the folder's full path"}
		case p.Mode != "" && p.Mode != "replace" && p.Mode != "merge":
			perr = &rpcError{rpcInvalidParams, `mode is "replace" or "merge"`}
		}
		if perr != nil {
			return nil, perr
		}
		if p.Path != "" {
			p.Path = filepath.Clean(p.Path)
		}
		logx.Printf("api: acceptWaiting %s at %q (mode %q)", p.ID, p.Path, p.Mode)
		r, err := s.b.acceptWaiting(ctx, p.ID, p.Path, p.Mode)
		if err != nil {
			return nil, failed(err)
		}
		return r, nil

	case "launcherData":
		p, perr := rpcParams[struct {
			Launcher string `json:"launcher"`
			Path     string `json:"path"`
		}](raw)
		if perr != nil {
			return nil, perr
		}
		if p.Launcher == "" || p.Path == "" {
			return nil, &rpcError{rpcInvalidParams, "give the launcher and its folder"}
		}
		d, err := s.b.launcherData(ctx, p.Launcher, p.Path)
		if err != nil {
			return nil, failed(err)
		}
		return d, nil

	case "subscribe":
		s.subscribe(ac)
		return true, nil

	case "cli":
		return s.cli(ctx, ac, raw)
	}
	if res, rerr, ok := s.configure(method, raw); ok {
		return res, rerr
	}
	return nil, &rpcError{rpcMethodNotFound, "unknown method " + method}
}

// resolveAccount finds an account by its id or, ignoring case, its name.
func resolveAccount(accs apiAccounts, key string) (string, error) {
	if !accs.Enabled {
		return "", errors.New("accounts are off in Syncer's settings")
	}
	for _, a := range accs.Accounts {
		if a.ID == key {
			return a.ID, nil
		}
	}
	var found []string
	for _, a := range accs.Accounts {
		if strings.EqualFold(strings.TrimSpace(a.Name), strings.TrimSpace(key)) {
			found = append(found, a.ID)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", fmt.Errorf("no account is called %q (syncer-cli accounts lists them)", key)
	}
	return "", fmt.Errorf("more than one account is called %q; give its id", key)
}

// apiID is the params of the methods that take one folder id.
type apiID struct {
	ID string `json:"id"`
}

func (p apiID) check() *rpcError {
	if p.ID == "" {
		return &rpcError{rpcInvalidParams, "give the folder id"}
	}
	return nil
}

// configure runs the configuration methods (ok: method is one of them).
// Each change is logged, as it may come from any program the user runs.
func (s *apiServer) configure(method string, raw json.RawMessage) (res any, rerr *rpcError, ok bool) {
	done := func(err error) (any, *rpcError, bool) {
		if err != nil {
			return nil, failed(err), true
		}
		return true, nil, true
	}
	switch method {
	case "suggestions":
		p, perr := rpcParams[struct {
			Refresh bool `json:"refresh"`
		}](raw)
		if perr != nil {
			return nil, perr, true
		}
		out, err := s.b.suggestions(p.Refresh)
		if err != nil {
			return nil, failed(err), true
		}
		if out == nil {
			out = []apiSuggestion{}
		}
		return out, nil, true

	case "addFolder":
		p, perr := rpcParams[struct {
			Label string `json:"label"`
			Path  string `json:"path"`
			Sync  *bool  `json:"sync"`
		}](raw)
		if perr != nil {
			return nil, perr, true
		}
		if p.Path == "" || !filepath.IsAbs(p.Path) {
			return nil, &rpcError{rpcInvalidParams, "give the folder's full path"}, true
		}
		syncIt := p.Sync == nil || *p.Sync
		logx.Printf("api: addFolder %s (sync: %v)", p.Path, syncIt)
		f, err := s.b.addFolder(strings.TrimSpace(p.Label), filepath.Clean(p.Path), syncIt)
		if err != nil {
			return nil, failed(err), true
		}
		return f, nil, true

	case "removeFolder":
		p, perr := rpcParams[apiID](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr != nil {
			return nil, perr, true
		}
		logx.Printf("api: removeFolder %s (the backup stays)", p.ID)
		return done(s.b.removeFolder(p.ID))

	case "setSkipped":
		p, perr := rpcParams[struct {
			apiID
			Patterns []string `json:"patterns"`
		}](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr != nil {
			return nil, perr, true
		}
		logx.Printf("api: setSkipped %s %q", p.ID, p.Patterns)
		return done(s.b.setSkipped(p.ID, p.Patterns))

	case "setFolderSync", "setFolderBackup":
		p, perr := rpcParams[struct {
			apiID
			On *bool `json:"on"`
		}](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr == nil && p.On == nil {
			perr = &rpcError{rpcInvalidParams, "give on: true or false"}
		}
		if perr != nil {
			return nil, perr, true
		}
		logx.Printf("api: %s %s %v", method, p.ID, *p.On)
		if method == "setFolderSync" {
			return done(s.b.setFolderSync(p.ID, *p.On))
		}
		return done(s.b.setFolderBackup(p.ID, *p.On))

	case "pause":
		p, perr := rpcParams[struct {
			Until int64 `json:"until"`
		}](raw)
		if perr == nil && p.Until <= 0 {
			perr = &rpcError{rpcInvalidParams, "give until, in unix seconds"}
		}
		if perr != nil {
			return nil, perr, true
		}
		logx.Printf("api: pause until %s", time.Unix(p.Until, 0).Format(time.DateTime))
		return done(s.b.pause(p.Until))

	case "resume":
		logx.Printf("api: resume")
		return done(s.b.resume())

	case "restorePoints":
		p, perr := rpcParams[apiID](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr != nil {
			return nil, perr, true
		}
		v, err := s.b.restorePoints(p.ID)
		if err != nil {
			return nil, failed(err), true
		}
		return v, nil, true

	case "restore":
		p, perr := rpcParams[struct {
			apiID
			Point int64 `json:"point"`
		}](raw)
		if perr == nil {
			perr = p.check()
		}
		if perr == nil && p.Point < 0 {
			perr = &rpcError{rpcInvalidParams, "point is a restore point's time in unix seconds, or 0 for the latest"}
		}
		if perr != nil {
			return nil, perr, true
		}
		logx.Printf("api: restore %s (point %d)", p.ID, p.Point)
		n, err := s.b.restore(p.ID, p.Point)
		if err != nil {
			return nil, failed(err), true
		}
		return map[string]int{"files": n}, nil, true
	}
	return nil, nil, false
}

// match finds the save folders of a game: by its title, the names the game
// database has for its Steam app or install folder, and the title a
// launcher registered for that folder.
func (s *apiServer) match(g apiGame, fs []apiFolder) []apiFolder {
	names := []string{}
	if g.Title != "" {
		names = append(names, g.Title)
	}
	names = append(names, discover.ManifestNames(g.SteamAppID, g.Dir)...)
	dirs := []string{}
	if g.Dir != "" {
		dirs = append(dirs, g.Dir)
	}
	s.mu.Lock()
	for _, r := range s.games {
		sameDir := g.Dir != "" && r.Dir != "" && strings.EqualFold(filepath.Clean(r.Dir), filepath.Clean(g.Dir))
		if sameDir {
			names = append(names, r.Title)
		}
		if r.Dir != "" && (sameDir || g.Title != "" && discover.SameGame(r.Title, g.Title)) {
			dirs = append(dirs, r.Dir)
		}
	}
	s.mu.Unlock()
	out := []apiFolder{}
	for _, f := range fs {
		// Deployed mods only change through an audited update, never
		// because a launcher starts or stops a game.
		if f.Kind == mods.KindDeployed {
			continue
		}
		for _, n := range names {
			if discover.SameGame(f.Label, n) {
				out = append(out, f)
				break
			}
		}
	}
	// A runtime's data folder (CNF\data) belongs to the game whose registered
	// folder it lies in, whatever it is called.
	for _, f := range fs {
		if f.Kind != "" || slices.ContainsFunc(out, func(o apiFolder) bool { return o.ID == f.ID }) {
			continue
		}
		if slices.ContainsFunc(dirs, func(d string) bool { return paths.Within(d, f.Path) }) && discover.IsRuntimeData(f.Path) {
			out = append(out, f)
		}
	}
	return out
}

// subscribe sends the connection a "changed" notification whenever a save
// folder's state changes, until it disconnects. Folders are only checked
// while someone listens.
func (s *apiServer) subscribe(ac *apiConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[ac] = true
	if s.stopPoll != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stopPoll = cancel
	go s.poll(ctx)
}

func (s *apiServer) poll(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		if len(s.subs) == 0 {
			s.stopPoll()
			s.stopPoll = nil
			s.lastSig = ""
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		fctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		fs, err := s.b.folders(fctx)
		cancel()
		if err != nil {
			continue
		}
		sig := signature(fs)
		s.mu.Lock()
		changed := s.lastSig != "" && sig != s.lastSig
		s.lastSig = sig
		subs := make([]*apiConn, 0, len(s.subs))
		for c := range s.subs {
			subs = append(subs, c)
		}
		s.mu.Unlock()
		if changed {
			for _, c := range subs {
				c.send(rpcMessage{Method: "changed", Params: map[string]any{}})
			}
		}
	}
}

func signature(fs []apiFolder) string {
	var sb strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&sb, "%s|%s|%d|%d|%d|%d|%s|%s;", f.ID, f.State, f.NeedBytes, f.Conflicts, f.Errors, f.BackedUp.Unix(), f.NewerOn, f.Problem)
	}
	return sb.String()
}

// ---- Syncer as the backend ----

// appBackend serves the API from Syncer itself. window says whether the
// Syncer window runs in this process (then the interface hears about
// changes) or this is the headless --api helper.
type appBackend struct {
	a      *App
	window bool
}

func (b appBackend) status(ctx context.Context) apiStatus {
	s := store.LoadSettings()
	st := store.LoadState()
	out := apiStatus{Window: b.window, Paused: s.Paused(), LastBackup: st.LastSuccess}
	if out.Paused {
		out.PausedTill = s.PausedUntil
	}
	b.a.mu.Lock()
	out.BackingUp = b.a.backingUp
	b.a.mu.Unlock()
	if c, err := b.a.client(); err == nil {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err = c.Status(sctx)
		cancel()
		out.Syncthing = err == nil
	}
	if fs, err := b.folders(ctx); err == nil {
		out.Games = len(fs)
		for _, f := range fs {
			out.Conflicts += f.Conflicts
		}
	}
	out.CurrentOp, out.BusyReason = b.a.busyOp()
	out.BackingUp = out.BackingUp || out.CurrentOp == busyBackingUp
	if s.Accounts {
		as := accounts.Load()
		out.ActiveAccount = as.ActiveID()
		out.ActiveName = as.Name(out.ActiveAccount)
	}
	out.WaitingCount = len(st.Waiting)
	return out
}

func (b appBackend) folders(context.Context) ([]apiFolder, error) {
	vs, err := b.a.Folders()
	if err != nil {
		return nil, err
	}
	out := make([]apiFolder, 0, len(vs))
	for _, v := range vs {
		out = append(out, folderFromView(v))
	}
	return out, nil
}

// syncNow asks Syncthing to look at each synced folder right away, then
// waits until it has everything the other PCs have.
func (b appBackend) syncNow(ctx context.Context, ids []string) []apiSyncResult {
	out := make([]apiSyncResult, len(ids))
	c, err := b.a.client()
	for i, id := range ids {
		out[i] = apiSyncResult{ID: id, State: "unknown"}
	}
	if err != nil {
		return out
	}
	synced, _ := c.Folders(ctx)
	known := map[string]bool{}
	for _, f := range synced {
		known[f.ID] = !f.Paused
	}
	for i, id := range ids {
		on, ok := known[id]
		switch {
		case !ok:
			out[i].Done, out[i].State = true, "not-synced" // backup-only or unknown: nothing to sync
		case !on:
			out[i].State = "paused"
		default:
			if err := c.Rescan(ctx, id); err != nil {
				logx.Printf("api: rescan %s: %v", id, err)
			}
		}
	}
	// A rescan starts shortly after it's asked for; give it a moment.
	select {
	case <-ctx.Done():
		return out
	case <-time.After(700 * time.Millisecond):
	}
	for {
		pending := false
		for i := range out {
			if out[i].Done || out[i].State == "paused" || out[i].State == "not-synced" {
				continue
			}
			st, err := c.FolderStatus(ctx, out[i].ID)
			if err != nil {
				pending = true
				continue
			}
			out[i].State, out[i].NeedBytes = st.State, st.NeedBytes
			out[i].Done = st.State == "idle" && st.NeedBytes == 0
			pending = pending || !out[i].Done
		}
		if !pending {
			return out
		}
		select {
		case <-ctx.Done():
			return out
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// backupNow starts a backup, like "Back up now", of every folder or of the
// ones in ids. With wait it returns when the backup has finished (or the
// call's time is up).
func (b appBackend) backupNow(ctx context.Context, ids []string, wait bool) (apiBackupResult, error) {
	var only map[string]bool
	if len(ids) > 0 {
		fs, err := backupFolders()
		if err != nil && len(fs) == 0 {
			return apiBackupResult{}, err
		}
		s := store.LoadSettings()
		only = map[string]bool{}
		for _, id := range ids {
			i := slices.IndexFunc(fs, func(f backup.Folder) bool { return f.ID == id })
			switch {
			case i < 0:
				return apiBackupResult{}, fmt.Errorf("unknown folder %q", id)
			case s.NoBackup[id]:
				return apiBackupResult{}, fmt.Errorf("%s isn't backed up (folder backup %s on)", cmpOr(fs[i].Label, id), id)
			}
			only[id] = true
		}
	}
	done, err := b.a.startBackup(only) // the window, if open, shows its progress
	if err != nil {
		return apiBackupResult{}, err
	}
	r := apiBackupResult{Started: true}
	if !wait {
		return r, nil
	}
	select {
	case <-ctx.Done():
		return r, nil
	case o := <-done:
		if o.err != nil {
			return r, o.err
		}
		if last := o.res; last != nil {
			r.Finished, r.OK, r.At, r.Copied, r.Errors = true, last.OK, last.Finished, last.Copied, last.Errors
		}
		return r, nil
	}
}

func (b appBackend) conflicts(id string) ([]conflict.Conflict, error) { return b.a.Conflicts(id) }

func (b appBackend) resolveConflict(id, copyRel string, useCopy bool) error {
	if b.window {
		return b.a.ResolveConflict(id, copyRel, useCopy)
	}
	return b.a.resolveConflict(id, copyRel, useCopy)
}

func (b appBackend) getNewer(ctx context.Context, id string) (int, error) {
	if b.window {
		return b.a.GetNewer(id)
	}
	return b.a.getNewer(ctx, id)
}

func (b appBackend) accounts() apiAccounts {
	st := accounts.Load()
	st.Clean()
	out := apiAccounts{Enabled: store.LoadSettings().Accounts, Accounts: []apiAccount{}, Split: []apiSplit{}}
	if !out.Enabled {
		return out
	}
	out.Active = st.ActiveID()
	for _, a := range st.Live() {
		out.Accounts = append(out.Accounts, apiAccount{ID: a.ID, Name: a.Name, Color: a.Color, Active: a.ID == out.Active})
	}
	for _, r := range st.Splits() {
		out.Split = append(out.Split, apiSplit{Game: r.Game, Label: r.Label, Accounts: r.Accounts})
	}
	return out
}

func (b appBackend) switchAccount(_ context.Context, id string) error {
	if !store.LoadSettings().Accounts {
		return errors.New("accounts are off in Syncer's settings")
	}
	return b.a.SwitchAccount(id)
}

func (b appBackend) launcherData(ctx context.Context, launcher, path string) (apiLauncherData, error) {
	return b.a.launcherData(ctx, launcher, path)
}

// suggestions are what the Games page offers to add: found folders not yet
// synced or backed up, without the ones the user removed or stopped syncing.
// Mod folders are among them only while mod support is on.
func (b appBackend) suggestions(refresh bool) ([]apiSuggestion, error) {
	gs, err := b.a.ScanGames(refresh)
	if err != nil {
		return nil, err
	}
	out := []apiSuggestion{}
	for _, g := range gs {
		if g.SyncedBy != "" || g.Dismissed {
			continue
		}
		out = append(out, apiSuggestion{Label: g.Name, Path: g.Path, Kind: g.Kind,
			RuntimeData: g.Kind == "" && discover.IsRuntimeData(g.Path)})
	}
	return out, nil
}

// addFolder adds a folder as the Games page does: synced (or, without sync,
// backed up only), or a found mod folder as the Mods page does. Without a
// label it is named after the game the scan found there.
func (b appBackend) addFolder(label, path string, syncIt bool) (apiFolder, error) {
	var err error
	if m, ok := modAt(path); ok {
		if !syncIt {
			return apiFolder{}, errors.New("a mod folder can only be added with sync on")
		}
		err = b.a.AddModFolder(m.Key())
	} else {
		if label == "" {
			label = filepath.Base(path)
			b.a.mu.Lock()
			found := b.a.lastScan
			b.a.mu.Unlock()
			if found == nil {
				_, _ = b.a.ScanGames(false)
				b.a.mu.Lock()
				found = b.a.lastScan
				b.a.mu.Unlock()
			}
			for _, f := range found {
				if strings.EqualFold(filepath.Clean(f.Path), path) {
					label = f.Name
					break
				}
			}
		}
		if syncIt {
			err = b.a.AddFolder(label, path)
		} else {
			err = b.a.AddBackupOnly(label, path)
		}
	}
	if err != nil {
		return apiFolder{}, err
	}
	fs, _ := b.folders(context.Background())
	for _, f := range fs {
		if strings.EqualFold(filepath.Clean(f.Path), path) {
			return f, nil
		}
	}
	return apiFolder{Label: label, Path: path, Sync: syncIt, Backup: true, Skipped: []string{}}, nil
}

// modAt finds the mod folder at path, if the Mods page would offer it.
func modAt(path string) (mods.Found, bool) {
	s := store.LoadSettings()
	if !modsOn(s) {
		return mods.Found{}, false
	}
	for _, f := range mods.Detect() {
		if f.Kind == mods.KindDeployed && !s.SyncDeployedMods {
			continue
		}
		if strings.EqualFold(filepath.Clean(f.Path), path) {
			return f, true
		}
	}
	return mods.Found{}, false
}

// removeFolder takes a folder out of Syncer on this PC; its saves and its
// backup stay.
func (b appBackend) removeFolder(id string) error {
	_, err := b.a.RemoveFolder(id, false)
	return err
}

func (b appBackend) setSkipped(id string, patterns []string) error {
	return b.a.SetExclusions(id, patterns)
}

func (b appBackend) setFolderSync(id string, on bool) error { return b.a.SetFolderSync(id, on) }

func (b appBackend) setFolderBackup(id string, on bool) error {
	if _, err := folderByID(id); err != nil {
		return err
	}
	return b.a.SetFolderBackup(id, on)
}

func (b appBackend) pause(until int64) error { return b.a.Pause(until) }
func (b appBackend) resume() error           { return b.a.Resume() }

func (b appBackend) restorePoints(id string) (RestorePointsView, error) {
	if _, err := folderByID(id); err != nil {
		return RestorePointsView{}, err
	}
	return b.a.RestorePoints(id), nil
}

func (b appBackend) restore(id string, point int64) (int, error) { return b.a.Restore(id, point) }

func (b appBackend) open() error {
	if b.window {
		b.a.showWindow()
		return nil
	}
	// Start the window (or bring it forward when it's already open).
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return exec.Command(exe).Start()
}

// ---- running it ----

func launcherGamesFile() string { return filepath.Join(paths.AppDir(), "launcher-games.json") }

// registeredDirs are the game folders launchers registered (registerGames),
// read from the file the API keeps them in.
func registeredDirs() []discover.RegisteredDir {
	var games []apiGame
	if data, err := os.ReadFile(launcherGamesFile()); err == nil {
		_ = json.Unmarshal(data, &games)
	}
	var out []discover.RegisteredDir
	for _, g := range games {
		if g.Dir != "" {
			out = append(out, discover.RegisteredDir{Title: g.Title, Dir: g.Dir})
		}
	}
	return out
}

// apiToggled wakes serveAPI when the setting that allows the launcher API
// changes (see kickAPI).
var apiToggled = make(chan struct{}, 1)

// kickAPI tells serveAPI to look at the setting again now.
func kickAPI() {
	select {
	case apiToggled <- struct{}{}:
	default:
	}
}

// serveAPI serves the launcher API for the Syncer window until ctx ends.
// While the --api helper holds the pipe, it tries again every few seconds.
// While the user has turned the API off (Settings → Launchers) it doesn't
// serve, and it stops serving when they turn it off.
func serveAPI(ctx context.Context, a *App) {
	if !features.Launchers {
		return
	}
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-apiToggled:
		case <-time.After(d):
		}
		return true
	}
	for ctx.Err() == nil {
		if !launcherAPIOn(store.LoadSettings()) {
			if !wait(time.Minute) {
				return
			}
			continue
		}
		ln, err := listenAPI(apiPipe)
		if err != nil {
			if !wait(5 * time.Second) {
				return
			}
			continue
		}
		s := newAPIServer(appBackend{a: a, window: true}, ln, launcherGamesFile())
		stopped := make(chan struct{})
		go func() {
			defer ln.Close()
			for {
				select {
				case <-ctx.Done():
					return
				case <-stopped:
					return
				case <-apiToggled:
				case <-time.After(time.Minute):
				}
				if !launcherAPIOn(store.LoadSettings()) {
					logx.Printf("api: turned off")
					return
				}
			}
		}()
		logx.Printf("api: serving %s", apiPipe)
		s.serve() // until the listener closes
		close(stopped)
	}
}

// runAPI is "Syncer.exe --api": the launcher API without a window, for a
// launcher that needs Syncer while its window isn't open. It exits after a
// minute without connections, or right away when Syncer already serves it.
func runAPI() {
	if !launcherAPIOn(store.LoadSettings()) {
		return // exit 0 and no pipe: a launcher sees the same as with no Syncer running, and carries on
	}
	defer logx.RecoverExit("launcher API helper")
	resetModSupportOnce()
	ln, err := listenAPI(apiPipe)
	if err != nil {
		return // the window (or another helper) serves it
	}
	a := NewApp()
	a.ctx, a.headless = context.Background(), true
	s := newAPIServer(appBackend{a: a}, ln, launcherGamesFile())
	go s.serve()
	logx.Printf("api: helper serving %s", apiPipe)
	for s.idleFor() < time.Minute {
		time.Sleep(5 * time.Second)
	}
	for {
		a.mu.Lock()
		busy := a.backingUp
		a.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(time.Second)
	}
	ln.Close()
	logx.Printf("api: helper done")
}
