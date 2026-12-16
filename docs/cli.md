# syncer-cli

`syncer-cli.exe` controls Syncer from a terminal, for you, your scripts and other tools: list and add save folders, set which files are skipped, turn sync and backup on or off per folder, pause and resume, sync and back up now, list restore points and restore. It never deletes saves or backups, and doesn't touch accounts, linked PCs or the Google sign-in: those stay in Syncer's window.

## Where it is

- **Installed Syncer:** `%LOCALAPPDATA%\Programs\Syncer\syncer-cli.exe`, next to `Syncer.exe`. It isn't put on `PATH`; call it by its full path or add the folder yourself.
- **Portable Syncer:** download `syncer-cli.exe` from the [releases page](https://github.com/ApolloF/syncer/releases/latest) and put it next to `Syncer.exe`.
- **Updates:** Syncer's own updates replace only `Syncer.exe`. To get the CLI on a copy that updated itself, or a newer CLI, run the release's installer (or download `syncer-cli.exe` again). The CLI rarely needs updating: Syncer reads the commands itself, so `syncer-cli help` always lists what your Syncer can do. When the CLI says "reinstall Syncer to update the CLI", it does need it.

## How it works

- It needs *Settings → Launchers → Let Seaglass and scripts use Syncer* (on by default). With the switch off it stops with exit code 3 and starts nothing.
- It talks to Syncer over its local API ([api.md](api.md)). When Syncer isn't running, it starts `Syncer.exe --api`, which serves the API without a window and quits after a minute of nothing to do. If Syncer doesn't come up within 30 seconds, the CLI gives up (exit code 3).
- Results are JSON on standard output (indented by two spaces), except `help`, which is text. Errors go to standard error, in plain words.
- Relative paths (`folder add Saves`) are taken from the folder you run the command in.
- `<id>` is a folder's `id` from `syncer-cli folders`.
- Durations: `90m`, `2h30m`, `7d` or plain seconds (`600`).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | Done. |
| 1 | The command was right but didn't work (the message says why), or Syncer didn't answer in time. |
| 2 | Wrong command or arguments. |
| 3 | Syncer isn't available: the switch is off, it isn't installed or didn't start, it's too old for the CLI, or the pipe isn't Syncer's. |

### Waiting

The CLI waits 2 minutes for an answer. `folder add`, `sync`, `backup` and `restore` can take longer, so for those it waits up to 35 minutes; Syncer's own limits end them sooner (adding a big folder that joins one shared with other PCs takes a safety snapshot first, `sync` waits at most 2 minutes, `backup --wait` at most 30). `--timeout <duration>` sets another limit, anywhere on the command line: `syncer-cli --timeout 10m backup --wait`.

## Who can use it

Any program that runs as you can use the CLI, or the API behind it, without asking you: there is no confirmation. That's the point of it, and the reason for the switch. Every change is written to Syncer's activity log (*Settings → Activity log*) as one line, such as `api: setFolderSync hades false`, so you can see what changed it. Other Windows users on the PC can't: the API only lets your own account in, and the CLI refuses to talk to a pipe that another account serves. Nothing listens on the network.

## Commands

### status

Syncer's state: whether Syncthing runs, the pause, the last backup.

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
  "conflicts": 0
}
```

`window: false`: the windowless helper answered.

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

### backup [--wait]

Backs up now, like *Back up now*. `--wait` returns when the backup has finished (at most 30 minutes; `finished: false` after that).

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

### call &lt;method&gt; [json]

Sends one API method as it is ([api.md](api.md)) and prints its result. Paths in the params must be full paths.

```
> syncer-cli call gameStatus "{\"title\":\"Hades\"}"
{
  "known": true,
  "folders": [ ... ]
}
```

The quoting above is for `cmd`; in PowerShell 7.3 or later, `'{"title":"Hades"}'` works.
