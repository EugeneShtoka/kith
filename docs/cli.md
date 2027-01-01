# Command-line reference

This page lists every flag and subcommand of `kith`, `kithd`, `kith-notify`, `kith-proxy` and `kith-mcp`, the
environment variables they read, and the Makefile targets you use to install and run
them.

Flags follow Go's conventions: `-flag` and `--flag` both work, and a value can be
given as `--flag value` or `--flag=value`. `--help` prints the flag list for any of
the binaries and exits.

## kith

```text
kith [flags]
kith login [--config path] [--code] [network [account]]
kith backup [--config path] [--no-media] [--new-key] [file]
kith restore [--config path] [--replace] [--media] [--key-file path] file
kith export [--config path] [--since when] [--last n] [folder]
kith import [--config path] network [account]
kith ignore [--config path] mxid
kith unignore [--config path] mxid
kith ignored [--config path]
kith devices [--config path] [add id [name] | remove id|name | id | recovery-key | rotate [--bridge]]
kith sessions [--config path] [rename id name | sign-out id...]
kith pair [--config path] [name]
kith join [--config path] [--name name] [--bridge] uri
kith mesh [--config path] [recovery-key | recover]
kith status [--config path]
kith mailbox add [--config path] [--name name] uri
kith config [--config path] conflicts | keep key n
kith send [--config path] [--id id] --room room ["text"]
```

With no flags, `kith` loads the config, attaches to the daemon (starting it if
needed) and opens the interface over whatever is logged in. A network account that is
not logged in is named on the status line, with the command that logs it in. Before it
starts a kithd that has no device key yet, it asks at a terminal for that kithd's
[recovery key](remote.md#kithds-recovery-key), as every command that starts kithd
does.

### kith login

```sh
kith login [--code] [network [account]]
```

Logs an account in through the daemon, starting it if need be: `matrix` (the default),
`whatsapp`, `slack` or `telegram`. Each network leads its own login, and the command
draws what it asks, with what each answer is and where to find it; a secret (a
password, a session, an api_hash) is read without echo, and a wrong answer is asked
for again.

- WhatsApp draws a QR code for the phone to scan, under Settings → Linked devices →
  Link a device, drawing each new one over the last as they expire. The QR code needs
  a terminal of at least 57 columns and 31 rows; in a smaller one, use `--code`. With `--code` it
  shows a code to type on the phone instead, under Link a device → "Link with phone
  number instead", and waits (up to fifteen minutes) for the phone to accept it. See
  [WhatsApp](whatsapp.md).
- Slack asks for the session a browser signed in to the workspace holds: its token
  (a line to paste into the browser console prints it) and its `d` cookie. See
  [Slack](slack.md).
- Telegram asks for the app to log in through (your own api_id and api_hash, or none
  for kith's own when the build carries one), then draws a QR code for a phone logged
  in to the account to scan (Settings → Devices → Link Desktop Device); with `--code`,
  it asks for the code Telegram sends instead. Then the two-step verification password
  when the account has one. See [Telegram](telegram.md).
- Matrix picks the sign-in path the homeserver advertises: OAuth 2.0 / OIDC
  (Matrix Authentication Service), SSO (`m.login.sso`), or password, in that
  order. OAuth and SSO open a URL for you to sign in to in a browser and come back
  on a loopback redirect; password reads your password on the terminal with echo
  off. kith keeps the session in the system keyring (OAuth sessions also keep a
  refresh token, used automatically before the access token expires); never the
  password. With no account named, it sets a new `[[matrix.account]]` up first. Every
  login is a new Matrix device: log in once per machine. When
  kithd already runs Matrix on another session, the new one is used from its next
  start.

`account` is the account's `name` in the config; it can be left out when the network
has one. With none, the command sets a new one up first: it asks what the network
needs (a number, a workspace, a homeserver and Matrix ID) and a name, and writes the
account into the config; the daemon takes it at once, with no restart. Logging in
again replaces the session kept for the account; one begun while
another of the same account is under way ends the first. `:login` inside kith does the
same, network by network.

Signing out is done inside kith: `L` on an account's own space in the rail (a Telegram
or WhatsApp account, a Slack workspace) ends its session on the network, as the
network's own "sign out" or "unlink device" does, and deletes the session kith kept.
It asks first whether the account's rooms and their history go from kith too (no keeps
them, readable), then whether to sign out. The account stays in the config, so logging
in signs it back in. It needs the account connected: the network is told through the
session. A bridge's own space for an account is not signed out from kith; that is
the bridge's to do.

### kith backup

```sh
kith backup [--config path] [--no-media] [--new-key] [file]
```

Writes your history, config, local records and pictures into one file encrypted to your
backup key: `file`, or a dated one in the backups folder, where kithd's scheduled ones
are kept and deleted with it (see `keep` in [usage.md](usage.md#backing-up-and-moving-to-a-new-machine)).
kithd may keep running.
The first backup makes the key and prints its private half once (`AGE-SECRET-KEY-PQ-1…`),
then offers to save it to a file; it is the only way to restore. Each backup lists what
went in, with sizes, and what it leaves out (network sessions, and what refills
itself). When `[backup] key` names the key, that one is used and none is made. Once
there is a key, kithd also backs up on its own, as `[backup]` says (by default every
24h into `export_dir/backups/`, keeping seven). See
[usage.md](usage.md#backing-up-and-moving-to-a-new-machine).

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file whose history to back up. |
| `--no-media` | Leave the picture cache out. WhatsApp and Signal pictures cannot be fetched again once their servers drop them, so they are in by default. |
| `--new-key` | Replace a lost backup key: after a warning and a yes, make a new key, print it once as the first backup does, then back up to it. Backups made before stay encrypted to the old key and open only with it; kith cannot re-encrypt them. kithd's scheduled backups use the new key from the next one. Run it in a terminal; the old key stays until the new one is kept. Refused while `[backup] key` names the key: change it there. |

### kith restore

```sh
kith restore [--config path] [--replace] [--media] [--key-file path] file
```

Puts a `kith backup` back: the config, then the cache, the paired devices (the mesh
store), records and pictures where that config keeps them on this machine, and the backup key's public half, so this machine's
backups go on to the same key. It asks for the backup key without echo. Stop kithd
first; it refuses while kithd runs on that config. It ends by listing a `kith login`
line for each account, since a backup holds no sessions. Nothing is changed until the
whole backup is read and checked. At a terminal it then asks for kithd's
[recovery key](remote.md#kithds-recovery-key), so the restored kithd keeps the device
ID its paired devices know (Enter for a new key, or to keep one kithd made already);
a backup holds no device key.

| Flag | Meaning |
| --- | --- |
| `--config path` | Where the restored config goes, and so which instance's files it restores. |
| `--replace` | Set aside the config, cache and records already there (renamed `<name>.before-restore-<time>`) instead of refusing. Nothing is deleted. |
| `--key-file path` | Read the backup key from this file instead of asking for it. |
| `--media` | Put a media backup (`kith-media-<time>.tar.age`, made on the `[backup.media]` schedule) back into the media archive of the config already there: restore the history first. Copies already in the archive stay, and kithd may keep running. |

Both are run by kithd, which owns the cache: `kith` runs the `kithd` installed beside
it, or else the first on `PATH`, and only when it is the same build; another one is
refused, naming both versions. A kithd that fails is always reported.

Keep the backup key off the machine, in a password manager or written down: without it
no backup opens, and kith keeps no copy. It is not the keyring's cache key, which a
restore never needs. See [usage.md](usage.md#backing-up-and-moving-to-a-new-machine)
for what to do after the first backup, what losing the key means, and moving to a new
machine.

### kith export

```sh
kith export [--config path] [--since when] [--last n] [folder]
```

Writes every room the cache holds to its own Markdown file, as `/export` writes one
room: each day a heading, each message its time, sender, reply, words, attachment and
reactions. The files go into `folder`, or into a folder for the day under
`[storage] export_dir`. It prints each file with its message count, then the total. It
starts kithd if it isn't running. An export is for reading and sharing; kith cannot load it back. To
keep history you can restore, use [`kith backup`](#kith-backup).

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file whose rooms to export. |
| `--since when` | Only messages from then on: `2h`, `7d`, `yesterday`, `2026-09-18`. |
| `--last n` | Only each room's last `n` messages. With `--since`, both apply. |

### kith import

```sh
kith import [--config path] network [account]
```

Copies an account's folders (Telegram's) into tags, once, as `:import` does in kith. It
lists each folder with what the copy would do, then asks per folder: whether to make a
new tag, and for a tag that differs, whether to take the app's chats, merge them in, or
keep kith's (the default). `account` can be left out when the network has one. A
network without folders says so. It has nothing to do with backups: to bring history
back, use [`kith restore`](#kith-restore).

### kith ignore, unignore, ignored

```sh
kith ignore [--config path] mxid
kith unignore [--config path] mxid
kith ignored [--config path]
```

`kith ignore @alice:example.org` adds a Matrix user to the account's ignored list
(`m.ignored_user_list`): the homeserver stops sending that user's events, on every
device of the account. `kith unignore` takes them off it; one who was not ignored
changes nothing. `kith ignored` prints the ignored users, one per line, alphabetically.
Each takes a Matrix user ID only (`@name:homeserver`) and starts kithd if it isn't
running. Ignoring reaches only Matrix, and leaves no history for a filter to judge: to
sort a sender's messages away instead, use a tag such as Spam ([filters.md](filters.md)).

### kith devices

```sh
kith devices [--config path]
kith devices [--config path] add id [name]
kith devices [--config path] remove id|name
kith devices [--config path] id
kith devices [--config path] recovery-key
kith devices [--config path] rotate [--bridge]
```

The devices paired with this config's kithd, which it serves over `[remote] listen`
([remote.md](remote.md)). With no argument it prints kithd's own device ID (what a
client pins) and each paired device: name, ID, when and by which device it was
paired. `add` pairs a device by the ID printed on it, under an optional name (the
rest of the line); `remove` unpairs one by its ID or name and closes its open
connections. `id` prints this machine's own device ID as a client, making its key the
first time, to paste into `kith devices add` on another machine's kithd; it needs no
daemon. `recovery-key` prints kithd's [recovery key](remote.md#kithds-recovery-key),
to write down, and its device ID. It reads kithd's key from the keyring on kithd's own
machine and needs no daemon; on a machine that only dials a bridge elsewhere it has
nothing to show. `rotate` gives this machine a new device key as a client of the bridge
it joined, and `rotate --bridge` gives kithd on this machine a new one and prints its new
recovery key ([remote.md](remote.md#rotating-a-key)). An ID is taken in any case, with or
without its dashes. Each but `id` and `recovery-key` starts kithd if it isn't running.

### kith sessions

```sh
kith sessions [--config path]
kith sessions [--config path] rename id name
kith sessions [--config path] sign-out id...
```

The sessions logged in to the Matrix account: every device or client its homeserver
lists, kith's own among them. With no argument it prints each one's ID, name, when and
from which address it was last seen, most recent first, and marks kith's own. `rename`
sets the name other clients show for one session (the rest of the line). `sign-out`
asks for the account password and ends the sessions named, which revokes their access
tokens: a lost laptop's session stops working at once. It refuses kith's own session,
and a homeserver that signs sessions out only through its own account page (single
sign-on). Each acts on the default Matrix account, and refuses when several are logged in and none is the default. Each
starts kithd if it isn't running.

### kith pair

```sh
kith pair [--config path] [name]
```

Pairs a new device with this config's kithd by QR code ([remote.md](remote.md#pairing-by-qr-code)).
It prints a QR code and the same as a `kith join 'kith://pair?…'` line, good once for
ten minutes, and waits. When a device answers, it names the device and the six digits
it shows, and asks whether to pair it (`y`; anything else refuses). A name given here
is what the device is listed as, over the one it gives. It needs `[remote] listen`
set, starts kithd if it isn't running, and exits non-zero unless the device was
paired; interrupting it ends the pairing with nothing paired.

### kith join

```sh
kith join [--config path] [--name name] 'kith://pair?…'
```

Answers a pairing `kith pair` showed, on the new device: it dials the bridge at the
addresses in the URI, in order, with this machine's device key, and takes only the
key the URI names. It prints six digits to compare with the other screen; once they
are confirmed there it writes the bridge into this device's `device.toml` as a
`[[bridge]]`, replacing the entry for the same bridge if one is there. `--name` is how
the bridge lists this device (default: the hostname). It needs no daemon.

With `--bridge`, it is this machine's kithd that joins, as another bridge of the
paired bridge's mesh ([remote.md](remote.md#bridges-in-a-mesh)): `kith join` asks it
over its socket (starting it if it isn't running), and it dials the URI's addresses
with its own key, offering the addresses it listens on. It prints the devices paired
here, which every bridge admits once joined, then the six digits; once confirmed on
the other side, the members this bridge admits from then on. A join confirmed whose
answer was lost is finished by running the same line again.

### kith mesh

```sh
kith mesh [--config path]
```

This bridge's mesh as it sees it: its ID, where it is dialed, the accounts it runs and
the size of its mesh store; then each other bridge with the same, whether a sync
stream is open with it, when it was last heard, how many changes it has not
acknowledged, and how far its clock is off this one's. A bridge found to have signed
two different changes under one number is named, and removed. Then each mailbox:
where it is dialed, when it was last heard, its store's size, and how many changes of
each bridge it lacks.

`kith mesh recovery-key` makes a recovery key for the mesh and shows it once; `kith mesh
recover`, on a new kithd paired with the mailbox alone, asks for it and starts a mesh
anew from what the mailbox holds
([remote.md](remote.md#a-recovery-key-for-the-mesh)).

### kith status

```sh
kith status [--config path]
```

kithd's version, then each network account as **held** or **stuck**, when its network
last answered, and why: an account is held while it is online, caught up since it
connected, and has answered within its network's window (90 s, or 3 min for Telegram,
LinkedIn and Google Messages); a Matrix account also needs this device verified and its
keys restored. One stuck for a reason every bridge shares (Google Messages' phone not
answering) counts as held. This is what kithd's heartbeat (`Beat`) tells clients, every
30 s and on any change ([design-failover.md](../planning/design-failover.md), step 1).

### kith mailbox add

```sh
kith mailbox add [--config path] [--name name] 'kith://pair?…'
```

Pairs this machine's kithd with a mailbox: the line is the one `kith-mailbox pair`
shows. Both show six digits; once they are confirmed at the mailbox, the mailbox is
written into the mesh as `name` (default `mailbox`) and every bridge that hears of it
dials it ([remote.md](remote.md#a-mailbox-for-bridges-that-never-meet)).

### kith config

```sh
kith config [--config path] conflicts | keep key n
```

The config the bridges of a mesh share
([configuration.md](configuration.md#bridges-of-a-mesh-share-the-config)). `conflicts`
lists each key two bridges changed at once with different values: every value,
numbered, the bridge that wrote it and when, the one in force first. `keep key n` keeps
the `n`th, which ends the conflict on every bridge.

### kith send

```sh
kith send [--config path] [--id id] --room room ["text"]
```

Sends one message, for a script or a timer: `kith send --room Cleaner "See you at ten"`.
Without the text argument it is read from standard input. The text is Markdown, as in
the composer. It starts kithd if it isn't running.

It sends only to the rooms `[send] rooms` lists in the config
([configuration.md](configuration.md#let-a-script-send-messages)); with none listed, the
default, it sends nowhere. Any other room is refused with
`not authorized: <room> is not in [send] rooms` and exit status 3. On a machine that
joined a bridge, the bridge's config decides.

`--room` takes a room's ID, or its whole name as kith shows it, in any case. Part of a
name is not enough, and a name several rooms share is refused, listing their IDs.

`--id` makes a repeat safe: a message sent to a room with an id that already went out
there is not sent again, whatever its text, and the command succeeds. Use a new id for
each message, such as one with the date in it. Ids are kept on the machine that ran the
command, for 90 days after they were last used. A failed send can be repeated with the
same id. If the answer to it was lost, so kith cannot know whether it went out, the repeat
goes with the same transaction ID, by which the network can drop the duplicate; Slack
takes none, so there it may arrive twice, and Signal, Messenger and Instagram may repeat
it if kithd restarted in between.

Nothing is queued: when the network is not connected, the command fails, and the caller
tries again. It sends text only, no files or replies.

### General flags

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file to read. Default: `$XDG_CONFIG_HOME/kith/config.toml`. If it doesn't exist, an annotated default is written there and kith exits. |
| `--version` | Print the version, commit and build date, then exit. |
| `--print-config` | Print the fully documented default configuration, then exit. It needs no config or session. |
| `--print-device-config` | Print the fully documented default device settings (`device.toml`), then exit. It needs no config or session. |
| `--log-level level` | How much to log: `debug`, `info`, `warn` or `error`. Overrides `KITH_LOG_LEVEL` and `[log] level`. See [troubleshooting.md](troubleshooting.md#logs). |
| `--log-target target` | Where to log: `journal` (tagged `kith`), `file` (`$XDG_STATE_HOME/kith/kith.log`), or `auto`, the journal when there is one. Overrides `KITH_LOG_TARGET` and `[log] target`. Never the terminal. See [troubleshooting.md](troubleshooting.md#where-the-log-goes). |

### Maintenance flags

These run against the daemon before the interface opens. They can be combined, and
run in this order: `--clear-cache`, `--bootstrap-keys`, `--restore-keys`,
`--export-keys`, `--import-keys`. `--bootstrap-keys` and `--export-keys` exit when
they finish. The others continue into the client, so you see the result right away.
Every secret is read from the terminal with echo off and passed to the daemon over its
0600 socket; none of them is ever taken on the command line.

| Flag | Meaning |
| --- | --- |
| `--clear-cache` | Ask the daemon to empty the local message cache and rewind to a full initial sync. The encryption store is untouched. See [troubleshooting.md](troubleshooting.md#rebuild-the-cache). |
| `--restore-keys` | Prompt for the account's recovery key or passphrase and import room keys from the server-side key backup. The backup's key is kept, so a room key missing later comes from the backup by itself. |
| `--bootstrap-keys` | Set up cross-signing, secret storage and a key backup for an account that has none. It prompts for the account password, prints the recovery key once, and exits. It refuses to run if the account already has secret storage or a backup. |
| `--export-keys file` | Write this device's room keys to `file`, encrypted with a passphrase you enter twice, and exit. The file is created with mode 0600 and never overwrites an existing one. |
| `--import-keys file` | Add the room keys from a Matrix key export (for example, one from Element), after prompting for its passphrase. It reports how many keys were new out of how many were in the file. |

Details and workflows: [encryption.md](encryption.md).

### Local flags

These do one local job and exit. They need no session, no daemon and no network
beyond the download they perform.

| Flag | Meaning |
| --- | --- |
| `--add-dictionary tag` | Install a spelling dictionary, such as `en_US` or `he_IL`, into `~/.local/share/kith/hunspell/`. `list` shows what is available, with sizes and what is already installed. |
| `--add-frequencies tag` | Install word-frequency counts for a language, by dictionary tag. The `[spell] flag_rare_words` check reads them. `list` shows what is available. |
| `--add-model tag` | Install the local completion model's weights, checked against a pinned SHA-256. `[complete.model]` reads them. `list` shows what is available. |
| `--set-model-key ref` | Store an API key for the `[assist]` endpoint in the OS keyring under `ref`, the name `[assist] key_ref` refers to. It reads from the terminal, or from standard input when that isn't a terminal. An empty answer removes the key. |
| `--agent-log` | Print everything an assistant has written on your behalf through `kith-mcp` (sent, queued, drafted, or refused by `[agent.write]`/`[agent.read]`), oldest first, and exit. It reads the config only to find the account. |

See [composer.md](composer.md) for spelling and completion, [assist.md](assist.md)
for the model endpoint, and [mcp.md](mcp.md) for the assistant ledger.

### Link flags

| Flag | Meaning |
| --- | --- |
| `--open uri` | Hand a `matrix:` / `https://matrix.to/#/…`, `tg:` / `https://t.me/…`, `whatsapp:` / `https://wa.me/…`, `sgnl:` / `https://signal.me/…` / `https://signal.group/…` or `kith:` link to the `kith` already attached to the daemon, and exit. If no client is attached, it starts one in a terminal (see `terminal` in the config). This is what the desktop's `matrix:`, `tg:`, `whatsapp:`, `sgnl:` and `kith:` handlers run. A `tg://` link opens the Telegram chat it names: one the account is in, a new chat with somebody (by `@username` or phone number), or, after asking, a group or channel to join (by `@username` or invite). A WhatsApp link opens the chat with a number (a new one if there is none), or, after asking, joins a group by invite (`chat.whatsapp.com/…`). A Signal link opens the chat with the person it names, by number or username link (a new one if there is none), or, after asking, joins a group by invite (`signal.group/…`). A suggested `text=` goes into the composer. A `kith:` link (`kith:<room>[?event=<event>]`, by kith's own IDs, each escaped) opens that room, at that message. See [getting-started.md](getting-started.md#open-matrix-tg-whatsapp-and-signal-links-in-kith). Anything else is refused. The kith that gets the link runs `[clipboard] raise_command`, if set, to bring its window forward ([configuration.md](configuration.md#bring-kith-forward-when-a-link-is-clicked)). |
| `--profile name` | Run in this [profile](configuration.md#profiles): the room list, unread counts, invitations, drafts and search hold only its rooms. A room you name directly (a link, a jump) still opens. Without it, the profile `device.toml`'s `profile_in_use` remembers; none remembered with several in the config, the window asks. `--profile` is not remembered. A name the config does not have is refused, listing the ones it has. |
| `--follow uri` | Start the client and go to this link once it has loaded. `--open` uses it when it has to open a terminal. You rarely need it yourself. |

### Exit status

| Status | When |
| --- | --- |
| `0` | Normal exit, including `--help`, and a first run that only wrote the default config. |
| `1` | An error. The message is printed to stderr prefixed with `kith:`. For example: the daemon can't be started or never becomes ready, or the config is invalid. |
| `2` | A flag kith doesn't know, or a flag missing its value. |
| `3` | `kith send` to a room `[send] rooms` does not list. Nothing was sent. |

When the daemon isn't running, `kith` starts it with
`systemctl --user start kithd.service`. For a config
other than the default one, it first writes that config's own unit,
`~/.config/systemd/user/kithd-<instance>.service`: `kithd --config path`, under the
same sandbox as `kithd.service`, allowed to write only the directories its
`[storage]` names. kith rewrites the unit when those change; `systemctl --user enable
kithd-<instance>` starts it at login. If systemd can't start the daemon, or the
config's files are somewhere a unit can't name (a path with whitespace, quotes, a
backslash or `$`, or under `/tmp`, which the sandbox hides), kith falls back to
`setsid kithd`, then waits up to 60 seconds for the daemon's first sync.

## kithd

```text
kithd [--config path] [--log-level level] [-v] [--log-target target] [--log-file path] [--version]
kithd backup|restore …
```

`kithd backup` and `kithd restore` are what [`kith backup`](#kith-backup) and
[`kith restore`](#kith-restore) run, with the same arguments, in the terminal.

The daemon. It runs in the foreground and logs to stderr, which the journal captures
under systemd. Started by `kith` without systemd, it logs to the journal itself,
or to `--log-file` when there is none. It runs logged in to nothing too: a network
with no session waits for `kith login` (or `kith login whatsapp`, `kith login slack`, `kith login telegram`), which logs it in
through the daemon and starts it without a restart.

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file to read. The daemon re-reads this same path when a client asks it to reload. A config other than the default one gets its own daemon: its files are wherever its `[storage]` says, named by its instance, and kith starts that daemon through a systemd unit it writes for that config (`kithd-<instance>.service`, see above). |
| `--log-level level` | How much to log: `debug`, `info`, `warn` or `error`. Overrides `KITH_LOG_LEVEL` and `[log] level`. |
| `-v` | Short for `--log-level debug`. |
| `--log-target target` | Where to log when not a systemd unit: `journal` (tagged `kithd`), `file` (the `--log-file`), or `auto`, the journal when there is one and the `--log-file` otherwise. Overrides `KITH_LOG_TARGET` and `[log] target`. A unit always logs to its stderr, which is the journal. |
| `--log-file path` | Log to this file (capped at 1 MB, one old copy kept) instead of stderr when there is no journal, or always with `--log-target file`. `kith` passes it when it starts the daemon itself, so the daemon never writes over the interface. |
| `--version` | Print version information and exit. |

Behavior worth knowing:

- **One daemon per account.** The daemon takes an exclusive lock before it opens any
  store. If another `kithd` already serves the account, the new one **exits 0
  without printing anything**. When two clients race to start a daemon, whichever
  loses has nothing to report, because someone else got there first.
- **An unreachable homeserver doesn't stop it.** It serves cached history, logs
  `cannot reach the homeserver; serving cached history and connecting when it is back`,
  and retries with a backoff capped at 30 seconds.
- **No Matrix account doesn't stop it.** The daemon runs Matrix with none until one is
  set up (`:login matrix`, or a `[[matrix.account]]` written into the config and
  `kith login matrix <name>`), and starts it then. Each account has its own encryption
  store, so one added, removed or moved to another homeserver by a config change starts
  or stops without a restart, the others running on.
- **Neither does a rejected session.** An invalid or revoked token leaves Matrix logged
  out, with the reason in the daemon's status and log, and the daemon waits for
  `kith login`. (A token rejected later, after the homeserver was first unreachable,
  needs a restart after the login.)
- **Optional parts fail soft.** Encryption that can't be enabled (for example, with no
  keyring) or scheduled messages that can't be set up each log one `level=ERROR` line,
  and the daemon carries on without that part. The cache is not optional: one that
  can't be opened stops the daemon, naming the file and why.
- **It shuts down cleanly on `SIGINT` and `SIGTERM`.** It stops accepting clients,
  waits for its workers, and removes its socket.

| Status | When |
| --- | --- |
| `0` | Clean shutdown, or another daemon already holds the lock. |
| `1` | A fatal error: no config, an invalid config (one naming no network at all), no network that could be set up, a cache or a socket that can't be opened. |

## kith-notify

```text
kith-notify [--profile name]... [--config path] [--log-level level] [--log-file file] [--version]
```

Shows kithd's desktop notifications on this machine
([notifications.md](notifications.md#where-popups-appear-kith-notify)). It listens to
the profiles it is given (`--profile`, else `device.toml`'s `[notifications] profiles`), the first without either, and shows each notification once
however many of them carry it. `kith` starts it; its systemd user unit
`kith-notify.service` starts it at login. Only one runs per config: a second exits at
once. It waits for kithd when kithd is not running, and listens again when kithd
restarts.

| Flag | Meaning |
| --- | --- |
| `--profile name` | A profile whose notifications to show, in any case; repeat it for several. Given, the flags are used instead of `[notifications] profiles` in `device.toml`. One the config lacks stops it, naming those it has. |
| `--config path` | Config file to read: where kithd's socket is, and the profiles. |
| `--log-level level` | How much to log: `debug`, `info`, `warn` or `error`. Overrides `KITH_LOG_LEVEL` and `[log] level`. |
| `--log-file file` | Log to the journal, or to this file when there is none, instead of stderr. `kith` passes it when it starts kith-notify without systemd. |
| `--version` | Print version information and exit. |

## kith-proxy

```text
kith-proxy [--config path] [--version]
```

On a machine that joined a bridge, the link every client here dials
([remote.md](remote.md#using-a-bridge)): it forwards their calls to the bridge with
this machine's device key, and while the bridge is out of reach answers them from the
copy of its answers it keeps ([remote.md](remote.md#using-a-bridge), Reading offline).
Its systemd user unit `kith-proxy.service` starts it at login. It exits at once when `device.toml` names no `[[bridge]]`, and when another
runs for the same config.

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file whose `device.toml` names the bridge, and whose storage holds this machine's files. |
| `--version` | Print version information and exit. |

## kith-mailbox

```text
kith-mailbox serve [--dir dir] [--listen addr]...
kith-mailbox pair --addr host:port... [--dir dir]
kith-mailbox --version
```

A mailbox for a mesh's bridges ([remote.md](remote.md#a-mailbox-for-bridges-that-never-meet)),
run on a machine of its own. `serve` runs it until stopped (SIGINT or SIGTERM);
`pair` opens a pairing for ten minutes, shows the `kith mailbox add` line to run on a
bridge, then the six digits once the bridge answers, and asks whether the bridge shows
the same.

| Flag | Meaning |
| --- | --- |
| `--dir dir` | Where it keeps its key (`key.pem`) and store (`mailbox.db`); default `$XDG_DATA_HOME/kith-mailbox`. |
| `--listen addr` | An address to listen on, `host:port`; repeat for more. Default `:7444`. |
| `--addr host:port` | Where the bridges dial it, carried in the pairing line; repeat for more. |

## kith-mcp

```text
kith-mcp [--config path] [--log-level level] [--version]
```

An MCP server over stdio: newline-delimited JSON-RPC on stdin and stdout, with logs on
stderr. An MCP client, the assistant's host application, starts it and talks to it.
You don't normally run it by hand. It attaches to the running daemon's socket and
doesn't start one itself, so keep `kithd` running.

| Flag | Meaning |
| --- | --- |
| `--config path` | Config file to read. `[agent.read]` and `[agent.write]` decide what may be read and written. |
| `--log-level level` | How much to log to stderr: `debug`, `info`, `warn` or `error`. Overrides `KITH_LOG_LEVEL` and `[log] level`. |
| `--version` | Print version information and exit. |

It exits 0 when the client closes stdin, and 1 on a startup error, such as an
invalid config or no account set. Tools, scope and the write policy are covered in
[mcp.md](mcp.md).

## emoji-probe

A diagnostic that ships in the repository but not in release archives. It checks that
every emoji kith offers takes up as many columns in *your* terminal as kith
expects. Run it from a clone:

```sh
go run -tags goolm ./cmd/emoji-probe                       # the configured set and tone
go run -tags goolm ./cmd/emoji-probe -set complete -tone light
go run -tags goolm ./cmd/emoji-probe -text 'a line that leaves residue'
```

| Flag | Meaning |
| --- | --- |
| `-set name` | `curated`, `standard` or `complete`. The default is the config's `[display.emoji] set`. |
| `-tone name` | `none`, `light`, `medium-light`, `medium`, `medium-dark` or `dark`. The default is the config's. |
| `-text string` | Measure this text instead of the emoji set. `-` reads standard input. |

It needs a real terminal, prints one line for each glyph whose width disagrees, and
exits non-zero if there are any. See
[troubleshooting.md](troubleshooting.md#emoji-break-the-layout).

## Environment variables

| Variable | Effect |
| --- | --- |
| `XDG_CONFIG_HOME` | Where `kith/config.toml` is found. |
| `XDG_DATA_HOME` | Cache, crypto store, dictionaries and models (`kith/` under it). |
| `XDG_STATE_HOME` | Scheduled-message queue, assistant ledger, the ids `kith send --id` used, opt-in token file. |
| `XDG_CACHE_HOME` | Media cache (`kith/media/`), unless `[display.media] cache_dir` is set. |
| `XDG_RUNTIME_DIR` | The daemon's socket and lock (`kith/<hash>.sock`). The client and the daemon must agree on it. |
| `XDG_DOWNLOAD_DIR` | Where `s` saves attachments when `[display.media] download_dir` is empty. The fallback is `~/Downloads`. |
| `DBUS_SESSION_BUS_ADDRESS` | The session bus, used for the keyring (Secret Service), desktop notifications and the file-chooser portal. |
| `WAYLAND_DISPLAY`, `DISPLAY` | Needed by the daemon's clipboard command for `[clipboard] auto_copy`. |
| `VISUAL`, `EDITOR` | The external editor when `[composer] editor` is empty, tried in that order, with `vi` as the last resort. |
| `DICPATH` | Extra directories searched for hunspell dictionaries. |

The systemd units forward `WAYLAND_DISPLAY`, `DISPLAY` and `DBUS_SESSION_BUS_ADDRESS`
from the user manager, which only has them if something imported them. `make deploy`
imports them for you.

## Makefile targets

These are the targets you need to install and run kith from a clone. Development
targets (`test`, `lint`, `check`, …) are covered in
[CONTRIBUTING.md](../CONTRIBUTING.md).

| Target | What it does |
| --- | --- |
| `make build` | Build `./kith`, `./kithd`, `./kith-mcp`, `./kith-notify`, `./kith-relay` and `./kith-proxy` in the repository root. |
| `make install` | Build, then install the binaries to `$(BINDIR)`, the systemd user units (`kithd.service`, `kith-notify.service`, `kith-proxy.service`) to `~/.config/systemd/user/`, and the `matrix:` / `tg:` / `whatsapp:` handler to `~/.local/share/applications/`. It starts nothing. |
| `make deploy` | `install`, then import the desktop environment variables, enable and restart both units, and wait for the daemon's socket. |
| `make undeploy` | Stop and disable `kithd.service`, `kith-notify.service` and `kith-proxy.service`, remove them and every `kithd-<instance>.service` and `kith-notify-<instance>.service` kith wrote for a config of its own, the `kith`, `kithd`, `kith-mcp`, `kith-notify` and `kith-proxy` binaries, the desktop entry, and the `matrix:` / `tg:` / `whatsapp:` handler associations if they still name kith. Config, cache, crypto store and keyring are left alone. |
| `make daemon-status` | `systemctl --user status` for `kithd.service`. |
| `make daemon-logs` | Print that unit's last 100 journal lines. |
| `make daemon-restart` | Restart that unit, for example after an upgrade. |
| `make daemon-stop` | Stop that unit. |
| `make run` | Run the client from source (`go run`). |
| `make run-daemon` | Run the daemon from source in the foreground. Stop the unit first, or it exits at once because the lock is held. |

| Variable | Default | Meaning |
| --- | --- | --- |
| `PREFIX` | `~/.local` | Install prefix. |
| `BINDIR` | `$(PREFIX)/bin` | Where the binaries go. The units' `ExecStart` and the desktop entry's `Exec` are rewritten to match. `sudo` is used only if this directory isn't writable. |
| `UNITDIR` | `~/.config/systemd/user` | Where the units go. |
| `APPDIR` | `~/.local/share/applications` | Where the desktop entry goes. |
| `LAUNCHAGENTDIR` | `~/Library/LaunchAgents` | macOS only: where `deploy` writes the LaunchAgent. |

For example, a system-wide copy of the binaries:

```sh
make deploy PREFIX=/usr/local
```

The daemon's socket is named after the config's instance, which the Makefile can't
read from the config. So `deploy` waits for whichever socket appears after the
restart, which is the new daemon's.

Without `systemctl`, `install` and `deploy` skip the systemd steps and print what to
do instead. On macOS, `deploy` renders `packaging/macos/io.github.eugeneshtoka.kithd.plist`
into `LAUNCHAGENTDIR`, loads it with `launchctl bootstrap`, and logs to
`~/Library/Logs/kithd.log`. `undeploy` unloads and removes it. The daemon-* targets are systemd-only.
