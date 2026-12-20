# syncer-cli

`syncer-cli.exe` controls Syncer from a terminal, for you, your scripts and other tools: list and add save folders, take the ones your other PCs share, set which files are skipped, turn sync and backup on or off per folder, pause and resume, sync and back up now, take restore points and restore, settle conflicts, and switch, separate and share again accounts' saves. It never deletes saves or backups, and doesn't touch linked PCs or the Google sign-in: those stay in Syncer's window.

## Where it is

- **Installed Syncer:** `%LOCALAPPDATA%\Programs\Syncer\syncer-cli.exe`, next to `Syncer.exe`. It isn't put on `PATH`; call it by its full path or add the folder yourself.
- **Portable Syncer:** download `syncer-cli.exe` from the [releases page](https://github.com/ApolloF/syncer/releases/latest) and put it next to `Syncer.exe`.
- **Updates:** Syncer's own updates replace only `Syncer.exe`. To get the CLI on a copy that updated itself, or a newer CLI, run the release's installer (or download `syncer-cli.exe` again). The CLI rarely needs updating: Syncer reads the commands itself, so `syncer-cli help` always lists what your Syncer can do. When the CLI says "reinstall Syncer to update the CLI", it does need it.

## How it works

- It needs *Settings → Launchers → Let Seaglass and scripts use Syncer* (on by default). With the switch off it stops with exit code 3 and starts nothing.
- It talks to Syncer over its local API ([api.md](api.md)). When Syncer isn't running, it starts `Syncer.exe --api`, which serves the API without a window and quits after a minute of nothing to do. If Syncer doesn't come up within 30 seconds, the CLI gives up (exit code 3).
- Results are JSON on standard output (indented by two spaces), except `help`, which is text. Errors go to standard error, in plain words.
- Relative paths (`folder add Saves`) are taken from the folder you run the command in.
- `<id>` is a folder's `id` from `syncer-cli folders`, `<waiting-id>` one from `syncer-cli waiting`.
- An account is its `id` or its name from `syncer-cli accounts` (case doesn't matter: `Flo`, `sara`).
- Durations: `90m`, `2h30m`, `7d` or plain seconds (`600`).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. |
| 1 | The command was right but didn't work (the message says why), or Syncer didn't answer in time. |
| 2 | Wrong command or arguments. |
| 3 | Syncer isn't available: the switch is off, it isn't installed or didn't start, it's too old for the CLI, or the pipe isn't Syncer's. |

### Waiting

The CLI waits 2 minutes for an answer. `folder add`, `folder accept`, `sync`, `backup`, `snapshot`, `restore`, `get-newer` and the `account` commands can take longer, so for those it waits up to 35 minutes; Syncer's own limits end them sooner (adding a big folder that joins one shared with other PCs takes a safety snapshot first, `sync` waits at most 2 minutes, `backup --wait` at most 30). `--timeout <duration>` sets another limit, anywhere on the command line: `syncer-cli --timeout 10m backup --wait`.

A running backup doesn't hold these up: a backup, its Google Drive upload and the copying of restore points step aside at the next file while an account change, `snapshot` or `folder accept` runs, and carry on afterwards. `status` shows what Syncer is busy with (`currentOp`, `busyReason`).

## Who can use it

Any program that runs as you can use the CLI, or the API behind it, without asking you: there is no confirmation. That's the point of it, and the reason for the switch. Every change is written to Syncer's activity log (*Settings → Activity log*) as one line, such as `api: setFolderSync hades false`, so you can see what changed it. Other Windows users on the PC can't: the API only lets your own account in, and the CLI refuses to talk to a pipe that another account serves. Nothing listens on the network.

## Commands

### status

Syncer's state: whether Syncthing runs, the pause, the last backup, who plays on this PC, and what Syncer is busy with.

```
> syncer-cli status
{
  "protocol": 1,
  "version": "v1.3.0",
  "window": false,
  "syncthing": true,
  "paused": false,
  "backingUp": false,
  "lastBackup": "2026-12-16T14:02:11+01:00",
  "games": 12,
  "conflicts": 0,
  "currentOp": "switching",
  "busyReason": "Moving Baldur's Gate 3…",
  "activeAccount": "k3v9qa",
  "activeName": "Sara",
  "waitingCount": 1
}
```

`window: false`: the windowless helper answered. `currentOp` is `""` when Syncer is idle; otherwise `switching`, `splitting`, `merging`, `snapshot`, `accepting` or `backingUp`, with `busyReason` saying what it is at. `activeAccount` is `""` with accounts off. `waitingCount`: folders your other PCs share that wait for your OK (see `waiting`).

### folders

Every save folder Syncer looks after, as *Folder* objects ([api.md](api.md#methods) explains each field).

```
> syncer-cli folders
[
  {
    "id": "hades",
    "label": "Hades",
    "path": "C:\\Users\\you\\Documents\\Saved Games\\Hades",
    "sync": true,
    "backup": true,
    "state": "idle",
    "needBytes": 0,
    "errors": 0,
    "conflicts": 0,
    "exists": true,
    "modified": "2026-12-15T22:41:07+01:00",
    "backedUp": "2026-12-16T14:02:11+01:00",
    "skipped": [],
    "runtimeData": false
  }
]
```

### suggestions [--refresh]

Save folders found on this PC that aren't added yet: what the Games page offers, without the folders you removed or stopped syncing. Mod folders (`kind`) only while mod support is on. `--refresh` updates the game database first.

```
> syncer-cli suggestions
[
  {
    "label": "Celeste",
    "path": "C:\\Program Files (x86)\\Steam\\steamapps\\common\\Celeste\\Saves",
    "runtimeData": false
  }
]
```

### folder add &lt;path&gt; [--label L] [--backup-only]

Syncs and backs up a folder, with the same checks as the Games page. `--backup-only` backs it up without syncing. Without `--label` it is named after the game found there, else after the folder. A folder that is backed up only gets its sync turned on. Prints the new folder.

```
> syncer-cli folder add "C:\Games\Celeste\Saves" --label Celeste
{
  "id": "celeste",
  "label": "Celeste",
  "path": "C:\\Games\\Celeste\\Saves",
  "sync": true,
  "backup": true,
  "state": "idle",
  ...
}
```

### waiting

Folders your other PCs share that this PC doesn't sync yet: what the Games page lists under *From your other PCs*. `path` is where the saves would go here (`""` with `custom: true`: give the path when accepting), `reason` why it isn't synced yet (`ask`: waits for your OK, `choose`: pick where, `pending`: Syncer adds it by itself shortly, or why Syncer leaves it alone, such as `not-installed`). `needsOK` marks the ones counted in `status`.

```
> syncer-cli waiting
[
  {
    "id": "baldurs-gate-3",
    "label": "Baldur's Gate 3",
    "from": "DESKTOP",
    "path": "C:\\Users\\you\\AppData\\Local\\Larian Studios\\Baldur's Gate 3\\PlayerProfiles",
    "custom": false,
    "reason": "ask",
    "needsOK": true
  }
]
```

### folder accept &lt;waiting-id&gt; [&lt;path&gt;] [--replace | --merge]

Starts syncing a folder another PC shares. Without a path it goes where `waiting` says; for a game whose save folder Syncer knows here, the path must be that folder. When the folder already has files:

- `--replace` saves them as a restore point, moves them aside (into `%APPDATA%\Syncer\set-aside\`, or next to the folder when it's on another drive; nothing is deleted) and lets the other PC's saves come in as they are: no conflicts, and nothing of this PC's goes to the other PC.
- `--merge` syncs both, as the Games page does: a file both PCs changed becomes a conflict.

Without either, a folder with files is refused. Prints the folder, and with `--replace` where the old files went and their restore point.

```
> syncer-cli folder accept baldurs-gate-3 --replace
{
  "folder": {
    "id": "baldurs-gate-3",
    "label": "Baldur's Gate 3",
    ...
  },
  "setAside": "C:\\Users\\you\\AppData\\Roaming\\Syncer\\set-aside\\2026-12-20_141502\\PlayerProfiles",
  "restorePoint": 1797771302
}
```

### folder remove &lt;id&gt;

Stops syncing and backing up a folder on this PC. Its saves and its backup stay, and Syncer doesn't add it again by itself.

```
> syncer-cli folder remove celeste
true
```

### folder skip &lt;id&gt; [pattern...]

Sets the files this PC neither syncs nor backs up in a folder, replacing the old list. No patterns: skip nothing. Quote patterns with `*` so your shell leaves them alone.

```
> syncer-cli folder skip hades "*.log" Screenshots
true
```

### folder sync &lt;id&gt; on|off

`off` keeps the folder backed up only (its files stay as they are); `on` syncs it with your other PCs again.

```
> syncer-cli folder sync hades off
true
```

### folder backup &lt;id&gt; on|off

Turns the folder's backup on or off.

```
> syncer-cli folder backup hades on
true
```

### pause &lt;duration&gt;

Pauses syncing and automatic backups, for 1 minute to 7 days. It ends by itself on time.

```
> syncer-cli pause 2h
true
```

### resume

Ends a pause now.

```
> syncer-cli resume
true
```

### sync [&lt;id&gt;...]

Has Syncthing look at the folders now and waits until they're up to date with your other PCs (at most 2 minutes). No ids: every synced folder. `done: false` means it's still catching up, for example because the other PC is off.

```
> syncer-cli sync hades
[
  {
    "id": "hades",
    "done": true,
    "state": "idle",
    "needBytes": 0
  }
]
```

### backup [&lt;id&gt;...] [--wait]

Backs up now, like *Back up now*: every folder, or only the ones given. `--wait` returns when the backup has finished (at most 30 minutes; `finished: false` after that). A backup of some folders doesn't count as the last backup in `status`.

```
> syncer-cli backup --wait
{
  "started": true,
  "finished": true,
  "ok": true,
  "at": "2026-12-16T15:10:42+01:00",
  "copied": 3
}
```

### snapshot &lt;id&gt;

Saves every file of a folder as a restore point of its own, now: before you change saves by hand, or before a script does. It is pinned (kept however short the history is), and holds every file, also those the backup already has. Prints how many files it saved and the point's `at`, for `restore --point`.

```
> syncer-cli snapshot hades
{
  "id": "hades",
  "files": 12,
  "at": 1797771302
}
```

### restore-points &lt;id&gt;

A folder's restore points, newest first. `at` is the point's time in unix seconds, `by` the PC that made it.

```
> syncer-cli restore-points hades
{
  "latest": {
    "by": ["GAMING-PC"]
  },
  "points": [
    {
      "at": 1765893731,
      "by": ["GAMING-PC"]
    },
    {
      "at": 1765807331,
      "by": ["LAPTOP"]
    }
  ]
}
```

### restore &lt;id&gt; [--point &lt;unix&gt;]

Puts a folder's backup back in place: the restore point whose `at` you give, or the latest backup. Every file it replaces is kept first as a new restore point, so a restore can be undone the same way. Prints how many files it wrote.

```
> syncer-cli restore hades --point 1765807331
{
  "files": 4
}
```

### get-newer &lt;id&gt;

Takes a newer save another PC backed up (`folders` shows `newerOn`, and `newerCanGet` when it can be taken now) into this PC's folder, after keeping the saves here as a restore point. Prints how many files changed.

```
> syncer-cli get-newer hades
{
  "files": 2
}
```

### conflicts [&lt;id&gt;]

Unresolved conflicts: two versions of a save, made on two PCs. With an id, that folder's; without, every folder that has any, by folder.

```
> syncer-cli conflicts
[
  {
    "id": "hades",
    "label": "Hades",
    "conflicts": [
      {
        "rel": "Profile1.sav",
        "copy": "Profile1.sync-conflict-20261215-224107-LAPTOP7.sav",
        "deviceName": "LAPTOP",
        ...
      }
    ]
  }
]
```

### resolve &lt;id&gt; &lt;copy&gt; --keep-local | --use-copy

Settles a conflict: `--keep-local` keeps the current file, `--use-copy` puts the conflict copy (its `copy` from `conflicts`) in its place. The other version goes to the backup history, never deleted.

```
> syncer-cli resolve hades "Profile1.sync-conflict-20261215-224107-LAPTOP7.sav" --use-copy
true
```

### accounts

The accounts, who plays on this PC (`active`) and the games with separate saves per account (`split`).

```
> syncer-cli accounts
{
  "enabled": true,
  "active": "a7x2kd",
  "accounts": [
    { "id": "a7x2kd", "name": "Flo", "color": "#3b82f6", "active": true },
    { "id": "k3v9qa", "name": "Sara", "color": "#ec4899", "active": false }
  ],
  "split": [
    { "game": "baldurs-gate-3", "label": "Baldur's Gate 3", "accounts": ["a7x2kd", "k3v9qa"] }
  ]
}
```

### account switch &lt;id|name&gt;

Switches who plays on this PC: that account's saves of every separated game are put in place, the previous account's are kept. Fails, with nothing changed, while a game runs or when the account's saves haven't reached this PC yet (saves Syncthing is still bringing in are waited for up to 90 seconds). `status` shows how far it is while it runs.

```
> syncer-cli account switch Sara
true
```

### account split &lt;folder-id&gt; --owner &lt;id|name&gt; [--copy-to-others | --empty-others]

Gives every account its own saves of a game, like *Separate saves* on the Accounts page. `--owner` is whose saves the folder holds now. With `--copy-to-others` (the default) every other account starts with a copy of them; with `--empty-others` only the owner keeps them and everyone else starts fresh. A restore point is taken first, and your other PCs do the same.

```
> syncer-cli account split baldurs-gate-3 --owner Flo --empty-others
true
```

### account merge &lt;game-id&gt; --keep &lt;id|name&gt;

Shares a separated game again, with `--keep`'s saves. `<game-id>` is the game's id from `accounts` (`split[].game`). Everyone's saves are kept as restore points first.

```
> syncer-cli account merge baldurs-gate-3 --keep Sara
true
```

### help

Lists the commands your Syncer knows.

```
> syncer-cli help
Usage: syncer-cli [--timeout <duration>] <command>

Commands:
  status                                         Syncer's state: Syncthing, the pause, the last backup
  folders                                        every save folder Syncer looks after, with its id
  ...
```

### call &lt;method&gt; [json | --stdin]

Sends one API method as it is ([api.md](api.md)) and prints its result. Paths in the params must be full paths. `--stdin` reads the params from standard input instead.

```
> syncer-cli call gameStatus "{\"title\":\"Hades\"}"
{
  "known": true,
  "folders": [ ... ]
}
```

The quoting above is for `cmd`. Windows PowerShell (5.1, and 7 before 7.3) strips the quotes inside an argument, so `'{"title":"Hades"}'` arrives as `{title:Hades}`; pipe the JSON in with `--stdin`, which works in every shell:

```
PS> '{"title":"Hades"}' | syncer-cli call gameStatus --stdin
```
