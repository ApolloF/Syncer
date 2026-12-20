# Syncer launcher API

> Part of every build again from v1.1.0 (v1.0.x left it out). It is on by default; with *Settings → Launchers → Let Seaglass and scripts use Syncer* off, the named pipe isn't opened and `--api` exits at once, so a launcher sees the same as with no Syncer running. Mod folders (`kind` below) only show up while *Settings → Mods → Mod support* is on.

A local API for game launchers (such as [Seaglass](https://github.com/ApolloF/Seaglass)), scripts and tools: show a game's save status, sync saves before a game starts, back them up after it exits, deal with conflicts, and set up save folders without the window ([Configuration](#configuration)). `syncer-cli.exe` ([cli.md](cli.md)) uses it from a terminal.

## Connecting

- **Transport:** the named pipe `\\.\pipe\syncer`. Only the current Windows user can connect (the pipe's DACL grants access to that user alone), and remote clients are refused.
- **Who serves it:** the Syncer window, while it runs (including in the tray). Otherwise start `Syncer.exe --api`: it serves the same pipe without a window and exits after a minute without connections (after any backup it started has finished). When the pipe is already served, `--api` exits right away.
- **Finding Syncer.exe:** the `DisplayIcon` value of `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\ApolloFSyncer`, or `%LOCALAPPDATA%\Programs\Syncer\Syncer.exe`.
- **Clients should check the server:** `GetNamedPipeServerProcessId`, then compare the owner of that process with the current user, so another account can't pose as Syncer.
- **Who can use it:** any program running as the current Windows user, without asking: Syncer shows no confirmation for calls through the pipe. Each configuration change is written to Syncer's activity log (*Settings → Activity log*) as `api: <method> <folder id or path> …`. To keep every program out, turn the switch above off.

## Messages

[JSON-RPC 2.0](https://www.jsonrpc.org/specification), one JSON object per line (UTF-8, `\n`-terminated, at most 1 MB). Requests on one connection may overlap; answers carry the request's `id`. A request without `id` is a notification and gets no answer.

```json
{"jsonrpc":"2.0","id":1,"method":"gameStatus","params":{"title":"Elden Ring"}}
{"jsonrpc":"2.0","id":1,"result":{"known":true,"folders":[{"id":"elden-ring","label":"Elden Ring","state":"idle", …}]}}
```

Errors use the standard codes (`-32700` parse error, `-32600` invalid request, `-32601` unknown method, `-32602` bad params) and `-32000` for a valid call that didn't work, with the reason in `message`.

## Versioning

`status` returns `protocol` (now **1**). New methods and fields can be added within a version; clients ignore fields they don't know. A change that breaks clients raises the version. Clients should check it and treat an unknown or missing Syncer as "not available".

## Methods

| Method | Params | Result |
|---|---|---|
| `status` | – | `{protocol, version, window, syncthing, paused, pausedUntil?, backingUp, lastBackup?, games, conflicts, currentOp, busyReason, activeAccount, activeName?, waitingCount}` |
| `games` | – | every save folder, as *Folder* objects |
| `gameStatus` | `{title?, dir?, steamAppId?, gogId?}` (at least one of the first three) | `{known, folders: [Folder]}` |
| `syncNow` | `{ids: [folder id], timeoutMs?}` (default 30 s, at most 2 min) | `[{id, done, state, needBytes}]` |
| `backupNow` | `{ids?, wait?, timeoutMs?}` (default 2 min, at most 30 min) | `{started, finished, ok, at?, copied, errors?}` |
| `snapshot` | `{id}` | `{id, files, at?}` |
| `conflicts` | `{id}` | `[{rel, copy, device, deviceName, size, modified, missing, copySize, copyModified}]` |
| `allConflicts` | – | `[{id, label, conflicts: [Conflict]}]` (folders with none left out) |
| `resolveConflict` | `{id, copy, useCopy}` | `true` |
| `getNewer` | `{id}` | `{files}` |
| `open` | – | `true` (shows the Syncer window, starting it if needed) |
| `registerGames` | `{games: [{title, dir?, steamAppId?, gogId?}]}` (at most 20,000) | `{games: n}` |
| `subscribe` | – | `true`, then `changed` notifications on this connection |
| `accounts` | – | `{enabled, active?, accounts: [{id, name, color?, active}], split: [{game, label, accounts}]}` |
| `switchAccount` | `{id}` (an account's id or name) | `true` once that account's saves are in place on this PC |
| `splitGame` | `{id, owner, others?}` (`others`: `copy`, the default, or `empty`) | `true` once every account has its own saves |
| `mergeGame` | `{game, keep}` | `true` once the game is shared again |
| `waiting` | – | `[{id, label, from, path, custom, reason, needsOK, kind?, sizeGB?}]` |
| `acceptWaiting` | `{id, path?, mode?}` (`mode`: `replace` or `merge`) | `{folder: Folder, setAside?, restorePoint?}` |
| `launcherData` | `{launcher, path}` | `{id?, label?, sync, backup, added, dismissed, error?, repaired?}` |
| `cli` | `{args: [string], cwd?}` | `{protocol, output}` (see [Configuration](#configuration)) |

**Folder:** `{id, label, path, sync, backup, state, needBytes, errors, problem?, conflicts, exists, modified?, backedUp?, newerOn?, newerAt?, newerCanGet?, kind?, account?, skipped, runtimeData}`.

- `skipped`: file patterns this PC neither syncs nor backs up in the folder (`setSkipped`).
- `runtimeData`: the folder is a console runtime's data folder (`<folder>\<8-digit title ID>\saves`).

- `problem`: what keeps Syncthing from syncing the folder, in plain words (it stopped the folder, or some files can't be synced). Set exactly when Syncer counts the folder as having an issue.

- `sync`: synced with other PCs; `false` means only backed up.
- `state`: Syncthing's state (`idle`, `scanning`, `syncing`, …), or `backup-only`, `off`, `paused`.
- `newerOn`: another PC backed up a newer save that hasn't arrived here yet. Syncer takes it from that PC's backup by itself when it safely can (the saves here are exactly what this PC last backed up, no game runs, and that PC's whole backup has arrived through Google Drive). `newerCanGet`: it wasn't, but `getNewer` can take it now.
- `kind`: set for mod folders: `mods` (Vortex's installed mods), `mods-profiles` (its load orders), `mods-deployed` (mods deployed into the game's folder). `gameStatus` never returns deployed-mods folders, and `syncNow` doesn't apply their updates: that only happens from Syncer's window.
- `account`: the game has separate saves per account and this folder holds this account's (the one playing on this PC). Its `id` is `<game>.u-<account>`; the other accounts' saves aren't listed.

## Configuration

What the Games page and a folder's settings do, for scripts and tools. These calls don't ask for confirmation (see *Who can use it* above). None of them deletes saves or backups, or touches linked PCs or the Google sign-in: deleting stays in Syncer's window. Paths must be full paths (`-32602` otherwise). An older Syncer answers `-32601` (unknown method).

| Method | Params | Result |
|---|---|---|
| `suggestions` | `{refresh?}` | `[{label, path, runtimeData, kind?}]` |
| `addFolder` | `{label?, path, sync?}` (`sync` defaults to `true`) | the new *Folder* |
| `removeFolder` | `{id}` | `true` |
| `setSkipped` | `{id, patterns: [string]}` | `true` |
| `setFolderSync` | `{id, on}` | `true` |
| `setFolderBackup` | `{id, on}` | `true` |
| `pause` | `{until}` (unix seconds) | `true` |
| `resume` | – | `true` |
| `restorePoints` | `{id}` | `{latest: {by?, from?}, points: [{at, by?, from?}]}` |
| `restore` | `{id, point?}` | `{files}` |

- **suggestions** lists what the Games page offers to add: save folders found on this PC that aren't synced or backed up yet, without the ones the user removed or stopped syncing. Mod folders (`kind`) are among them only while mod support is on. `refresh` updates the game database first.
- **addFolder** adds a folder as the Games page does, with the same checks (it must exist, not be a drive, a Windows or program folder, and not overlap a folder already added). `sync: false` backs it up without syncing. A folder that is backed up only gets its sync turned on. Without `label` it is named after the game found there, else after the folder. A mod folder from `suggestions` is added as the Mods page does (only with sync on). Adding can take a while: a big folder joining one shared with other PCs is snapshotted first (up to 35 minutes).
- **removeFolder** stops syncing and backing up the folder on this PC. Its saves and its backup stay, and Syncer doesn't add it again by itself.
- **setSkipped** replaces the folder's skipped patterns (`*.log`, `Screenshots`); an empty list skips nothing. The rules are those of the folder's settings in the window (at most 200 characters, no `#`, `!`, `//` or `(?d)` at the start, nothing that skips every file).
- **setFolderSync** `on: false` keeps the folder as backed up only and never touches its files; `on: true` syncs it again. **setFolderBackup** turns its backup on or off.
- **pause** pauses syncing and automatic backups until `until`, which must be in the future and at most 7 days ahead. A scheduled task ends it on time. **resume** ends it now.
- **restorePoints** lists the folder's restore points, newest first; `at` is the point's time in unix seconds, `by` the PC that made it.
- **restore** puts the backup back into the folder: the restore point at `point` (an `at` from `restorePoints`), or the latest backup without it. Every file it replaces is kept first as a new restore point. `files` is how many files it wrote.
- **cli** is what `syncer-cli.exe` sends: the command line as typed (`args`) and the folder it was typed in (`cwd`, a full path, for relative paths). Syncer turns it into one of the methods above and returns that method's result as `output`, or for `help` the list of commands as text. A command it doesn't know, or wrong arguments, give `-32602`.

### Notes

- **gameStatus** matches folders by the game's title, the names the game database (Ludusavi manifest) has for its Steam app or install folder, and the title a launcher registered for that install folder, plus a runtime's data folder (`<folder>\<8-digit title ID>\saves`) that lies inside a folder the launcher registered for the game. Emulator save folders (`Game (RUNE saves)`) count as their game. `known: false` means Syncer has no saves for it.
- **syncNow** asks Syncthing to rescan each synced folder and waits until the folder is idle with nothing left to fetch. `done: false` after the timeout means it's still catching up (for example, the other PC is offline). Backup-only folders report `done: true, state: "not-synced"`; paused folders report `state: "paused"`.
- **status:** `currentOp` is what Syncer is busy with right now (`""` when nothing): `switching`, `splitting` or `merging` (an account change), `snapshot`, `accepting` (`acceptWaiting`), or `backingUp`. `busyReason` says what it is at, in plain words (`Waiting for Syncthing on Baldur's Gate 3…`, `Moving GTA VI…`). The Syncer window shows the same. `activeAccount` is the id of the account playing on this PC (`""` with accounts off), `activeName` its name. `waitingCount` counts the folders other PCs share that wait for the user's OK here (`waiting` lists them).
- **backupNow** runs the same incremental backup as *Back up now*, of every folder or only of the folders in `ids` (a backup of some folders doesn't count as the last backup in `status`). With `wait`, it returns once the backup has finished or the timeout has passed (`finished: false`).
- **Backups step aside:** a backup, its upload to Google Drive and the copying of a split game's restore points can take many minutes, all under one lock. While an account change, `snapshot` or `acceptWaiting` runs, they stop at the next file, wait, and carry on where they stopped once it's done (also when they run in Syncer's scheduled task). A call no longer waits for a whole backup to finish.
- **snapshot** saves every file of the folder as a pinned restore point of its own, also files the backup already holds, to go back to exactly these saves later with `restore` and `point: at`. `files: 0` (and no `at`) when the folder has none.
- **allConflicts** is `conflicts` for every folder that has any.
- **resolveConflict** keeps one version: with `useCopy` the conflict copy replaces the file, otherwise the current file stays. The other version goes to backup history, never deleted.
- **getNewer** takes a game's newer save from the other PC's backup (see `newerCanGet`), after keeping the saves here as a restore point. `files` is how many files changed. A launcher can call it before starting the game.
- **registerGames** replaces the previous list. Syncer keeps it in `%APPDATA%\Syncer\launcher-games.json`.
- **subscribe:** Syncer checks folder states every 3 seconds while someone is subscribed and sends `{"jsonrpc":"2.0","method":"changed","params":{}}` when something changed. Call `games` or `gameStatus` again for the details.
- **launcherData** has Syncer sync and back up a launcher's own data folder (Seaglass: playtime, achievements and settings) like a game's saves, shared with every paired PC at the same place under AppData. `path` must be an existing subfolder of the launcher's own folder in `%APPDATA%` or `%LOCALAPPDATA%` (`%APPDATA%\Seaglass\Profile` for `Seaglass`), and a real folder (no link or junction on the way). Only launchers Syncer knows can ask (for now `Seaglass`): any program running as the user can reach the API, and a made-up name must not get another program's data synced. Other PCs learn from Syncer's shared list that the folder is a launcher's data, so none of them splits it per account or removes it as an uninstalled game. Asking again is harmless: it reports how the folder is doing (`added: false`). Once the user stops syncing it (removes it, or keeps it backed up only), it stays that way (`dismissed: true`) until they add it again in Syncer. Such a folder can't be split per account: the launcher keeps each account's data apart itself (one file per PC and account, so PCs never write the same file). The launcher must add up every file in the folder (playtime summed, achievements joined, the newest settings win) and skip Syncthing's conflict copies (`.sync-conflict-`). `sync: false` with `error` means Syncthing can't sync the folder right now; `error` says why, in plain words. When the folder was emptied or replaced outside Syncer (Syncthing stops such a folder, so the other PCs keep their copies), the call repairs it (`repaired: true`): files the backup has that are missing come back as they were; for a file the launcher already started again, the backup's copy is put next to it as `<name>.restored-<YYYYMMDD-HHMMSS><ext>` (the time is the copy's), never over it; then the folder joins again like a new PC, takes what the other PCs have and deletes nothing on them. The background task does the same. An older Syncer answers `-32601` (unknown method).
- **accounts / switchAccount:** with *Accounts* on in Syncer, several people can keep their own saves of the same game. A launcher can ask who's playing before it starts a game and call `switchAccount` to put that person's saves in place; `id` is the account's id or its name (case doesn't matter; two accounts with the same name need the id). Switching fails (nothing changed) while a game is running or when that account's saves haven't reached this PC yet; saves Syncthing is still bringing in are waited for up to 90 seconds first. A split game's folder `id` changes with the account (`<game>.u-<account>`), so call `games` or `gameStatus` again after switching, before `syncNow`. `enabled: false` means accounts are off; then every game has one set of saves.
- **splitGame** gives every account its own saves of the folder `id`, as *Separate saves* on the Accounts page does (accounts on, at least two accounts, Syncer up to date on every linked PC). `owner` (id or name) is whose saves the folder holds now. With `others: "copy"` every other account starts with a copy of them; with `others: "empty"` they start with none and only `owner` keeps them (if someone else plays on this PC, their empty folder is put in place). A restore point of the saves is taken first. Every PC carries the decision out.
- **mergeGame** shares a split game again with `keep`'s saves (id or name). `game` is the game's id (`split[].game` from `accounts`, or an account's folder id `<game>.u-<account>`). Everyone's saves are kept as restore points first.
- **waiting** lists the folders your other PCs share that this PC doesn't sync, as the Games page offers them: `from` is the PC, `path` where the saves go here (`""` with `custom: true`: that PC keeps them outside the usual save folders, give `path` when accepting), `reason` why it isn't synced yet (`ask`: waits for your OK, `choose`: pick where, `pending`: Syncer adds it by itself shortly, or the reason Syncer leaves it alone, such as `not-installed`). `needsOK` marks the ones `status.waitingCount` counts.
- **acceptWaiting** starts syncing a waiting folder at `path`, or where Syncer would put it. For a game whose save folder Syncer knows on this PC, `path` must be that folder. When the folder already has files, `mode` says what happens to them: `replace` saves them as a pinned restore point (`restorePoint`), moves them aside (`setAside`: into `%APPDATA%\Syncer\set-aside\`, or next to the folder on another drive; nothing is deleted) and lets the other PC's saves come in as they are, with no conflicts and nothing of this PC's sent to the other PC; `merge` syncs both, as the Games page does (a file both PCs changed becomes a conflict). Without `mode`, a folder with files is refused. Mod folders and a launcher's data are added in Syncer's window.
