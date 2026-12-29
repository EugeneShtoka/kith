# Clients on other machines

kithd can serve clients on other machines as well as the socket on its own: it
listens on the addresses you name, over TLS 1.3, and serves only the devices paired
with it. It is off by default.

Once a machine has joined a bridge (`kith join`, below), `kith`, `kith-notify`,
`kith-mcp` and the desktop window there dial it instead of a kithd of their own.

## Device IDs

Every kithd and every machine a client runs on has a **device key**, made the first
time it is needed and kept in the OS keyring (or, only with `allow_token_file = true`
and no keyring, in a 0600 file). A **device ID** names that key: 52 letters and
digits in groups of four, such as

```text
C523-XW2U-B4T2-RKIG-PNZM-42UB-FX3Z-OLGG-UHU5-KVZ4-3YQV-KQR7-KXKA
```

Case, dashes and spaces do not matter when you paste one. Pairing pins the key, not a
certificate: a device and kithd each check the other's ID on every connection.

## kithd's recovery key

A backup holds no device key, so a kithd restored on a new machine, or after its
keyring is reset, would be a new device that every device and bridge must pair again.
Its **recovery key** brings the key back: kithd's device key written out as 56 letters
and digits in groups of four, such as

```text
MZXW-6YTB-OI2D-…-K3QA
```

Write it down, or keep it in a password manager, away from the machine. Anyone who
has it can pose as this bridge, so keep it like a password.

- **When kithd's key is first made**, kith asks for it, at a terminal, before it
  starts kithd: on kith's first run on a machine, or `kith pair`, `kith login` or any
  command that starts kithd there. `Recovery key (Enter for a new key)`: type the old
  kithd's recovery key and kith shows the device ID it gives, the old one, so the
  devices a restored backup lists stay paired. Press Enter for a new key, and kith
  prints its recovery key once.
- **After `kith restore`** it asks too. If kithd made a key already (an install that
  started kithd before the restore), it names that key's ID, and a recovery key typed
  replaces it; Enter keeps it.
- **`kith devices recovery-key`** prints it again, with the ID. It works only on
  kithd's own machine, where it reads the keyring; no device can ask kithd for it,
  over the network or the socket.

kithd itself never asks. Without a terminal (a script, a unit), or with kithd already
running, kith asks nothing and kithd makes a new key when it first needs one, as
before. A recovery key with a character mistyped is refused as a typo, and kith asks
again; case, dashes, spaces and line breaks do not matter.

## Listening

In the bridge's `config.toml`:

```toml
[remote]
listen = ["192.168.1.5:7443", "100.64.0.3:7443"]
```

kithd listens on exactly those addresses. Name the address of the network your
devices come from: a LAN address, or a tailnet one (Tailscale, say) to reach kithd
from anywhere without opening a port. `0.0.0.0:7443` and `[::]:7443` take every
interface, but only when written out: a bare `:7443` is refused. A change takes
effect when kithd re-reads the config (it notices an edit, and the settings screen
writes through it), with no restart.

If kithd has no device key (a locked keyring), the device list does not read or its
mesh store does not open, it listens nowhere and says why in its log; the socket on its
own machine is served either way. An address it cannot listen on is logged and skipped.

## Pairing by QR code

On a machine the bridge already trusts (its own, or a device already paired), start
a pairing:

```sh
kith pair            # or: kith pair laptop, to name the device here
```

It prints a QR code and the same as a line to paste, such as

```text
kith join 'kith://pair?addr=192.168.1.5%3A7443&exp=1793270400&id=C523-XW2U-…&token=K5QW…'
```

good once, for ten minutes. The URI carries the bridge's addresses (each `[remote]
listen` address; `0.0.0.0` or `[::]` becomes every address of the machine another
device could reach, not loopback or link-local), its device ID, the token and when it
expires. With `[remote] listen` empty there is nothing to dial, and `kith pair` says
so.

On the new device, scan it or paste the line:

```sh
kith join 'kith://pair?…'          # --name desk to be listed as desk, not the hostname
```

`kith join` dials the addresses in order with this machine's device key, and takes
only the bridge whose key has the ID in the URI: its first connection is already
authenticated, with nothing to trust on first use. While a pairing is open, the
bridge lets an unpaired key complete the handshake, but serves it only the one call
that answers a pairing, and only with the token.

Both screens then show six digits, worked out from both device IDs and the token.
Check they match, then answer `y` on the trusted machine. The device is paired (listed
as added by the device that confirmed it), and `kith join` writes the bridge into its
`device.toml`:

```toml
[[bridge]]
name      = "192.168.1.5"
addresses = ["192.168.1.5:7443", "100.64.0.3:7443"]
id        = "C523-XW2U-B4T2-RKIG-PNZM-42UB-FX3Z-OLGG-UHU5-KVZ4-3YQV-KQR7-KXKA"
```

`name` is the first address's host until you change it; joining the same bridge again
updates its addresses and keeps the name.

Nothing is paired if the digits differ (answer anything but `y`), if ten minutes pass,
or if either side goes away first (`kith pair` interrupted, `kith join` closed): the
token is spent either way, the waiting device is cut off, and `kith pair` makes a new
one. Only one device may answer a token; a second is refused.

The desktop window does both from **Settings → Devices**: **Pair a device** is `kith
pair`, **Join a bridge** is `kith join`, and each confirmation is asked again in a dialog
of the window's own ([desktop.md](desktop.md#devices)).

## Pairing by pasted ID

On the device, print its ID:

```sh
kith devices id
```

On the bridge's machine (or on a device already paired), pair it, with a name to
know it by:

```sh
kith devices add C523-XW2U-B4T2-… laptop
kith devices                # this bridge's own ID, and every paired device
kith devices remove laptop  # or its ID
```

**A paired device may do everything** the socket allows: read and send on every
account, change the config, pair and unpair other devices. Pair only your own.
Unpairing closes the device's open connections at once, and it cannot connect again.

`kith devices` lists each device with its role: `device` for a client, `bridge` for
another kithd of the mesh ([below](#bridges-in-a-mesh)).

The list is kept in the mesh store, `~/.local/share/kith/mesh-<hash>.db`: each change
is an entry signed with the bridge's device key, which the other bridges of its mesh
check. It is not the config and not the cache, so rebuilding the cache never unpairs
anyone. kithd writes the list out to `~/.local/share/kith/devices-<hash>.toml` after
every change. You may edit that file by hand. The next change, listing or reload reads
it, against what kithd last wrote there, into the store as changes of the bridge's
own (a change another bridge made meanwhile is not undone by a file that never showed
it):

- **An entry taken out unpairs the device**, which is cut off then. This holds even if
  the device was paired after you opened the file: removing is the safer mistake, and
  you can pair it again.
- **An entry put in pairs it**, and a changed `name` renames it. The `role` is the
  bridge's: changing it between `device` and `bridge` changes nothing.
- **A device unpaired before stays unpaired** even if the file lists it, so a stale copy
  of the file cannot let a lost laptop back in. Pair it again with
  `kith devices add`. kithd logs each one it left out, and writes the file again
  without it.

A file that does not read, or a mesh store that does not open (another key's, or one
written by a newer kith), keeps kithd from listening until it is fixed, and nothing is
written meanwhile. A backup (`kith backup`) holds the store; restored where kithd keeps the same device
key, the same devices are paired. Onto a new machine, give `kith restore` the old
kithd's [recovery key](#kithds-recovery-key) when it asks, and kithd keeps that key.
If kithd's device key changes (a keyring reset, or a restore without the recovery
key), the store no longer lists it, and kithd does not listen. Move `mesh-<hash>.db`
aside, and the next start makes the store again from `devices-<hash>.toml`. After a
restore onto a new machine there is no such file, and the devices pin the old
machine's key anyway: pair each one again.

## Rotating a key

A key you think was copied, or one you replace on a schedule, is rotated: the device
keeps its name and what it is paired with, under a new key and ID. A lost key is not
rotated: `kith devices remove` it and pair the device again.

```sh
kith devices rotate            # on a device: this machine's key as a client of its bridge
kith devices rotate --bridge   # on a bridge's machine: kithd's own key
```

Each signs the move with the old key and the new one; a move missing either signature
is refused by every bridge.

- **A device.** It asks its bridge over its old key. The bridge lists it under its new
  ID from then on, refuses the old key, and closes the old key's connections a second
  after answering; every bridge of the mesh refuses the old key once the rotation
  reaches it. Restart `kith-notify`, `kith-mcp` and the desktop window on the device:
  until then they hold the old key. If the answer is lost on the way (the network
  dropped just then), the device may be left with its old key refused and the new one
  not kept: `kith join` the bridge again.
- **A bridge.** kithd moves to the new key at once and prints its new recovery key: the
  old one no longer restores it. For 30 days it answers anyone who still pins the old ID
  with the old key, and tells them its new one: a device takes it into its
  `device.toml` the next time `kith`, `kith-notify`, `kith-mcp` or the desktop window
  starts there, and a bridge of the mesh the next time it syncs. A device that does not
  start in those 30 days is refused, and says to `kith join` again. Only the latest old
  key is kept, so rotating again within 30 days leaves a device that has not started
  since the first rotation to join again.
- **Removed meanwhile.** A device or bridge removed on one bridge while it rotates on
  another stays removed: the removal takes the new key with it, on every bridge. So does
  pairing the old key again after its rotation.

If kithd stops between keeping its new key and writing the rotation, it writes the
rotation at its next start, with both keys.

## Bridges in a mesh

Two or more kithd (a home server and a laptop, say) can pair with each other as a
**mesh**. For now the mesh carries the device list and what you read: a device paired
with any bridge is admitted by every bridge, and one unpaired on any bridge is cut off by
every bridge; a room read in kith on one bridge, or marked unread, is so on every bridge,
and only the bridge where you read it sends the network a receipt. A read the network
reports (made on the phone) reaches each bridge from the network itself. The config is
shared too, but for the keys that name a machine
([Bridges of a mesh share the config](configuration.md#bridges-of-a-mesh-share-the-config)).
So are drafts, a room's and each thread's: a bridge passes one on once you have stopped
typing for 5 seconds, or at once when no window has its room open (you left it, or
kith-mcp wrote it). Two bridges writing one draft at once both keep their words: the
later version first, then what the other added, so text may repeat but none is lost; a
message sent on one bridge while words were added on another leaves just those words. A
draft over 1 MiB stays on its bridge, which says so in its log. Filters' moves and
your releases of rooms and people on networks with nowhere of their own to keep them
(all but Matrix, whose live in your account data) cross too, within a minute of a
filter's move and at once for yours: a release wins over a move another bridge made
at the same time, and a tag renamed on one bridge takes them along on every bridge
([filters.md](filters.md#where-moves-are-stored)). Each bridge still runs its own network accounts. Two bridges on one WhatsApp
account keep a chat under the person's number as soon as either learns it: a
chat known by the person's LID merges into the number's on every bridge running that
account ([whatsapp.md](whatsapp.md#what-works)).

On a device the mesh trusts, run `kith pair` as for a device. On the new bridge's
machine, with its kithd set up (its own `config.toml`), run

```sh
kith join --bridge 'kith://pair?…'   # --name laptop to be listed as laptop
```

That machine's kithd answers the pairing with its own key, offering the addresses in
its `[remote] listen` (none: it only dials the others). It lists the devices paired
with it, which every bridge admits once it has joined, and shows six digits; `kith
pair` on the trusted side says a bridge asks to pair. Once confirmed there, the new
bridge takes the mesh's device list in place of its own, pairs its own devices again
into it, takes the mesh's shared config (its own set aside in `config.toml.pre-mesh`,
and each key that differed listed), and `kith join` lists the members it admits from then on. If the confirmation
was given but its answer was lost, run the same line again: it takes the mesh's list
without asking a second time. A pairing refused, expired or abandoned changes nothing on
either bridge.

Each bridge dials every other bridge that has addresses, over the same pinned TLS as a
device, backing off from one second to five minutes while one does not answer; between
two that dial each other, one stream is kept. A bridge serves the sync only to a key
its list has as a bridge: a device's key, an unpaired one and the socket are refused.

```sh
kith mesh   # the other bridges: where each is dialed, the accounts it runs, last heard, lag, clock gap
```

- **Clocks.** Two bridges whose clocks are more than 60 seconds apart do not sync, and
  `kith mesh` names the gap; a change written by a clock further ahead waits until this
  bridge's clock reaches it. Set the clocks right (NTP).
- **Removing a bridge.** `kith devices remove <bridge>` on any bridge unpairs it
  everywhere. A change it made before it learned of its removal still counts on every
  bridge; once it knows, nothing it writes is taken. The removed bridge stops listening
  and syncs only to pass its removal on. `kith join --bridge` joins a mesh again.
- **A bridge back after weeks** gets the mesh's state whole and then sends what it wrote
  meanwhile; nothing is lost either way.
- **A forked bridge.** A bridge found to have signed two different changes under one
  number (its key copied, or a store restored from an old backup while it kept writing)
  is named in the log and in `kith mesh`, and removed from the mesh; pair it again.

## A mailbox for bridges that never meet

Bridges sync only while they reach each other. Two that are never on at the same time,
a desktop used by day and a laptop at night, say, would never converge. A **mailbox**
is a store both can always reach: each bridge leaves its changes there and picks the
others' up. It holds them sealed, so whoever runs it reads none of them
([SECURITY.md](../SECURITY.md#a-mailbox)).

On a machine that is always on (a VPS, a home server), run `kith-mailbox` (a release
archive of its own, or `make build-mailbox` from a clone):

```sh
kith-mailbox serve --listen :7444   # keeps its key and store in $XDG_DATA_HOME/kith-mailbox (--dir)
```

and open that port to the bridges. It speaks TLS with a key of its own, which the
bridges pin as they pin each other's. To pair a bridge with it, run on the mailbox's
machine

```sh
kith-mailbox pair --addr mailbox.example.net:7444   # where the bridges dial it; repeat --addr for more
```

which shows a `kith mailbox add '…'` line. Run that line on the bridge's machine
(`--name` names the mailbox in the mesh). Both show six digits; answer `y` at the mailbox
if they match. The bridge writes the mailbox into the mesh, and every bridge that hears
of it dials it, backing off as for a bridge. The mailbox admits the mesh's other bridges
as the paired one tells it of them; a bridge that never meets the one that added it
hears of the mailbox only by `kith mailbox add` there too (another `kith-mailbox pair`).

- **What it keeps.** Each change until a snapshot covers it and it has been held 30
  days, and the newest snapshot of each bridge that no other covers. A bridge leaves a
  snapshot when the mailbox holds none, or more than 30 days or 64 MiB of changes past
  its newest. A bridge away longer than 30 days catches up from it.
- **`kith mesh`** lists each mailbox: when it was last heard, its store's size, and how
  many changes of each bridge it lacks of those this bridge holds. A mailbox holding
  fewer of this bridge's changes than it did before (lost, rolled back, or withheld) is
  said in the log; the next sync fills it again.
- **Removing.** `kith devices remove <mailbox>` stops every bridge dialing it. Removing
  a bridge revokes its key at every mailbox the others reach; a key revoked is admitted
  again only by pairing it again. Two mailboxes may be listed; each is independent.

### A recovery key for the mesh

The mailbox cannot read what it holds, so if every bridge is lost, nothing can open it
unless you keep a way back. On any bridge, run

```sh
kith mesh recovery-key
```

which shows a key once, in the same letters and digits as kithd's own recovery key;
keep it on paper or in a password manager. Every bridge then wraps each content key for
it, including those of what the mailbox already holds. Making another replaces it; the
old one still opens what was sealed until then.

To recover, set up a new kithd, pair it with the mailbox (`kith-mailbox pair` there,
`kith mailbox add` here), and run `kith mesh recover`, which asks for the key. The new
kithd opens what the mailbox holds, checks it as any bridge would, and starts a mesh of
its own from it: read positions, drafts, the shared config and verdicts come back (of a
key's concurrent values, the latest); the old mesh's bridges and devices are listed as
removed, to pair again; the recovery key goes on opening the new mesh. Accounts are
logged in again on the new bridge. A kithd made from the old one's recovery key
(`kith devices recovery-key`) keeps its ID.

## Using a bridge

A machine whose `device.toml` names a `[[bridge]]` dials it: `kith`, `kith-notify`,
`kith-mcp` and the desktop window all reach kithd there over TLS and never start one
here. The config is the
bridge's, read and changed through it (`:set`, the settings screen); `device.toml` is
this machine's, and so are the media cache, the log and the scripts in `commands/`
beside it. With several `[[bridge]]` entries the first is dialed, unless `kith-proxy`
runs here: it hears every one ([Several bridges](#several-bridges)).

- **Addresses in order.** Each address is tried in turn, and the first that answers
  with the bridge's own key is used. One that answers with another key is passed
  over, never trusted, so a bridge's LAN address and its Tailscale address can both
  be listed.
- **A network that changes.** A connection with nothing on it for 15 seconds is
  pinged; with no answer in 10 more it is dropped and a new one dialed, and the
  message stream resumes where it stood: nothing that arrived meanwhile is lost.
- **Links.** `kith --open` hands a link to a window on this machine, never to one
  open on another device; with none here it opens a terminal here.
- **What stays on the bridge's machine.** Restarting kithd (`:login` turning a
  network on), the phonebook folder (`[phonebook] dir`), a `[commands] dir` the
  config sets, and `kith --add-dictionary` are the bridge machine's; do them there.
- **The desktop window.** Its `kith-relay` dials the bridge the same way, with this
  machine's device key, which the window never sees. The profiles it offers are the
  bridge's config's; the one in use is this machine's (`device.toml`). The window
  says which bridge it is connected to, and, if the bridge no longer has this device
  paired, says the bridge refused it until it is paired again.
- **One link per machine: `kith-proxy`.** Run as a user service
  (`systemctl --user enable --now kith-proxy`, or `io.github.eugeneshtoka.kith-proxy.plist`
  on macOS), it dials the bridge with this machine's device key and serves the clients
  here on a socket in the runtime directory that only you can open. Each client dials
  it when that socket answers as the client starts, and the bridge itself when it does
  not, so a machine without it works as before. Through it the bridge sees one client
  per machine. A client started while it ran goes on dialing its socket: restart the
  clients if you stop it for good. On a machine that joined no bridge it exits at once.
- **Reading offline.** `kith-proxy` keeps a copy of what the bridge answers, sealed with a
  key of its own in the keyring (`proxy-<instance>.db` in the data directory, one per
  machine): every profile's rooms, rail, unread counts, the settings and theme files the
  clients start with, and each room's history back to the oldest message kithd's cache holds,
  kept current by the bridge's streams. Every room's newest messages are copied
  first, then each room's older ones, the room with the newest message first, until
  `[cache] text_max_mb` (1024 by default, in `config.toml` for every device and in
  `device.toml` over it): past it, the oldest messages across every room go first, and
  the file gives back what they held the next time the proxy starts. It also keeps a
  preview of every picture in those messages, at most 320 pixels a side, newest first,
  until `[cache] previews_max_mb` (256 by default), past which the oldest go first; a
  picture the bridge cannot read as one has none. The spaces' and tags' picture icons are
  kept whole.
  Offline, the desktop window, the Gio window and Android show a picture's preview in its
  place (the Gio window until the room is opened again). Once the bridge
  has not answered for 10 seconds, the clients here read that copy: the rooms open, the
  timeline scrolls back as far as the copy holds, search finds what the copy holds, and
  anything that needs the bridge (sending, history older than the copy, a person's
  card) fails as it does with the bridge out of reach. Search offline leaves out the
  people the profile hides and finds starred messages, as kithd's does, from the lists
  the proxy keeps of both; until it has kept them once, search offline fails rather
  than show whom the profile hides. It differs in one way: a sender is named as their
  newest message held names them. A room read offline (opened, or
  marked read) shows read at once and is sent once the bridge answers, unless it was
  marked unread elsewhere meanwhile, which stands; marking a room unread needs the
  bridge. Once the bridge has answered again for 5 seconds, the clients are switched
  back; the message stream goes on where it stood, nothing read again. While offline the window says "Offline:
  showing what this device held at" and when it last heard the bridge, the terminal
  client's status line says "offline · as of" that time, and kith-mcp adds a note
  saying so to every answer. A profile is answered offline only from the
  rooms the bridge last listed for it. The copy is deleted when the bridge refuses
  this device's key and when this machine leaves the bridge; without a keyring there
  is no copy, and the proxy only forwards.

### Several bridges

Where more than one bridge runs the same accounts (each linked as a device of its
own), `kith-proxy` keeps this machine on the one that holds each account. It fills
`device.toml`'s `[[bridge]]` list from the mesh's roster every ten minutes, adding a
bridge the mesh has and dropping one it no longer does, and listens to each bridge's
heartbeat. An account is taken from the first bridge in the list that holds it:
connected, caught up and heard within its network's window. When that bridge's
connection drops the account moves at once; when it says nothing for `stale_after`
(90 seconds), or the account is stuck there, it moves to the next bridge that holds
it. It moves back once the first has held it again for `move_back_after` (2 minutes).
Both are `[failover]` settings, in `config.toml` for every device and in `device.toml`
for this one.

The clients see one bridge. Each account's rooms, unread counts and messages come from
its bridge; the message stream resumes at the new bridge from when the last one was
last heard holding the account, so what reached only the new one is not lost. A
message sent while its bridge drops is held up to five seconds and sent through the
next with the same transaction ID, so it goes out once. A file upload in flight
fails, and the client starts it again. While any account is served from a bridge other
than the first, the terminal client's status line says "via" and the bridges, and the
window says so too.

What does not follow an account to its bridge: search, a person's card and the other
calls that name no account go to the first bridge that answers.

### Standby bridges

By default every bridge connects all of its accounts. Give one a priority and it
stands by instead: `[failover] priority` in that bridge's own `config.toml` (a key
that never crosses to the other bridges). Higher goes first; equal priorities go to the
lower bridge ID, and a bridge with none never stands by. Clients rank bridges by the
same priorities before their `[[bridge]]` order.

A bridge with a priority listens to every other bridge's heartbeat and connects only
the accounts no bridge above it holds. It lets one go once a bridge above has held it
for `stand_down_after` (2 minutes), and connects it again once none has for
`take_over_after` (5 minutes). An account on standby keeps its session and its rooms;
it is connected once every `standby_connect_every` (a day) until caught up, so its
network does not drop it as an idle linked device, and Google Messages only every
`standby_connect_gmessages_every` (ten days), since its connect takes the one web
session from the bridge using it, which takes it back afterwards. `kith status` on the
standby bridge says "standby" and which bridge holds each such account.

A bridge only goes by the heartbeats it hears itself. Two bridges that cannot reach
each other both connect an account; when they can again, the lower one stands down.

## Reaching a bridge from outside its network

kith does not find a bridge across the internet by itself, and needs no port opened for
it: put the bridge and the devices on one [Tailscale](https://tailscale.com) tailnet
(or any VPN that gives the bridge an address the devices can reach).

1. Install Tailscale on the bridge's machine and on each device, signed in to one
   tailnet. `tailscale ip -4` on the bridge prints its tailnet address (`100.x.y.z`).
2. Add that address to the bridge's `[remote] listen`, beside its LAN one
   ([Listening](#listening)).
3. Pair as usual. A device paired before the address was added gets it when it joins
   the bridge again, or add it to the `[[bridge]]`'s `addresses` in its `device.toml`
   by hand. The LAN address first and the tailnet one after is the usual order: at
   home the LAN answers, away the tailnet does.

The tailnet only carries the connection. The device still checks the bridge's own key,
and the bridge the device's, so Tailscale cannot read or change what crosses it, and a
machine on the tailnet that is not paired is refused as on a LAN.

## What an attacker on the network sees

A TLS 1.3 handshake that asks for a client certificate. A key that is not paired is
refused in the handshake, before any call is read, except while a pairing is open, and
then it may answer the pairing and do nothing else. Before TLS, each address (an IPv6
/64 as one) gets a burst of 10 handshakes and then one every two seconds, at most 32
handshakes run at once, and one that stalls is dropped after 10 seconds. See
[SECURITY.md](../SECURITY.md#a-listening-kithd).
