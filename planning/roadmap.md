# Roadmap

What is planned, in order. Items land when they are ready, each behind configuration
that defaults to today's behaviour. For what already exists, see
[docs/README.md](../docs/README.md).

**Design docs for the larger initiatives** live beside this file:

- [design-clients.md](design-clients.md): failover between bridges, the client's
  local store, and an Android client
- [design-mesh.md](design-mesh.md): the mesh's steps: the shared config, drafts and
  verdicts crossing bridges, and key rotation
- [design-mailbox.md](design-mailbox.md): a mesh peer that holds sealed ops it cannot
  read, for bridges that are never online at the same time (built: steps 9 and 10)
- [design-desktop-cache.md](design-desktop-cache.md): the client's local store, every
  room's history kept by a proxy every client on a machine dials, for offline reading,
  offline search and instant start (designed 2026-11-21)
- [design-failover.md](design-failover.md): the step-by-step plan for failover between
  bridges (step 1b), with the calls the design left to the build (2026-11-23)

Every item below is described here in full; nothing depends on notes kept elsewhere.

## Next

Ordered. Anything that makes later work cheaper or safer goes first; anything that
changes a default goes while changing defaults is still free.

| step | items | why these together |
| --- | --- | --- |
| **1a: the rest of the mesh** (the mailbox) | 9: the self-hosted mailbox, a bridge admitted by pairing, a lost mesh recovered by a random recovery key | **Done** (#624, #625): `kith-mailbox`, `kith mailbox add`, `kith mesh recovery-key` and `kith mesh recover` ([design-mailbox.md](design-mailbox.md), As built). **Steps 1a–1d are multi-device and client topology; see [design-mesh.md](design-mesh.md), [design-mailbox.md](design-mailbox.md) and [design-clients.md](design-clients.md).** Profiles, replay, remote clients, bridges pairing with read positions crossing, the desktop client, every op sealed, between bridges too (5a, #609), the shared config (5, #613), drafts crossing bridges (step 6), tag and person verdicts crossing on networks that keep none (step 7), key rotation for a device or a bridge (step 8: `kith devices rotate`, the old key answered by SNI for 30 days, clients rewriting their pin), and the self-hosted mailbox (step 9: `kith-mailbox`, a bridge admitted by pairing, `kith mailbox add`) are built. Each numbered step is its own PR with a failure review. Ops written before #609 reach a mailbox only in a snapshot. Matrix's verdicts stay in account data, which already reaches every bridge. A lost key is not rotated: the device is removed and paired again. |
| **1b: failover between bridges** (Phase 3) | a heartbeat every 30 s with each account alive-as-of and caught up, by the per-network table in design-clients.md · a client's `[[bridge]]` list, by pinned priority, failing over on disconnect or a stale heartbeat · resuming at another bridge from the time last heard, deduped by network ID · sends buffered 3–5 s with an ID that stops a second bridge sending them again · a bridge offered only once verified with its keys restored · standby bridges: one active at a time by device priority, the rest keeping their sessions alive, each account active on the highest bridge where it is alive (one rule, 2026-11-25) · a client on several bridges · notification IDs from the message · kithd's version in `Status` | **Done** (#645, #654, #660, #661, #662, #670, #672; gaps under Follow-ups, Failover between bridges). The heartbeat table's windows are decided (2026-11-19); LinkedIn's and Meta's are measured as it is built. Bridges reach each other across the internet over Tailscale, which kith documents and does not build ([remote.md](../docs/remote.md)). Standby gives one Google Messages session instead of several taking it from each other, at a WhatsApp and a Signal slot per device given a priority. The step-by-step plan is [design-failover.md](design-failover.md) (2026-11-23, its calls decided 2026-11-25): six PRs, the heartbeat and kithd's version first, the hold times settings in `[failover]`. |
| **1c: the client's local store** | 1: `kith-proxy`, one per machine, which every client dials when it answers · 2: the proxy holds its bridge's answers in one sealed store per machine, shared by every profile, held and live with hysteresis · 3: all history up to 1 GB of text, and offline search · then failover in the proxy with 1b | **Done** (#629, #632, #670, #697, #702; steps 4 and 5 are 1c.4 and 1c.5 below). Offline search leaves hidden senders in and refuses the starred filter ([remote.md](../docs/remote.md)). Offline reading and search, and instant start, for the window, the TUI and kith-mcp alike. The design phase is **done** ([design-desktop-cache.md](design-desktop-cache.md), decided 2026-11-21): two caches by what the clients read, so a standby laptop keeps a store too; a cache of the bridge's answers, not a mesh replica; integer keys for rooms and senders from the start; the store deleted when the bridge refuses this device or the machine leaves it. Each numbered step is its own PR with a failure review. |
| **1c.4: image previews in the client's store** | step 4 of [design-desktop-cache.md](design-desktop-cache.md): image previews scaled by the bridge (`LoadImageRequest.max_side`), kept up to 256 MB | **Done** (#753): `LoadImageRequest.max_side` answered by kithd with a JPEG of up to 320 px a side; kith-proxy fetches one for every picture it holds, newest first, up to `[cache] previews_max_mb` (256 by default), and answers a held `LoadImage` that asks `max_side` from them; the window's main asks for the preview when the whole picture does not load because the bridge is out of reach, and keeps the whole one once it loads. Not built: previews in place of the original on a slow link that still answers. The Gio window and Android show the preview offline too, until the room is opened again; the terminal shows none. |
| **1c.5: reads made offline** | step 5 of [design-desktop-cache.md](design-desktop-cache.md): a read made while the bridge is out of reach is kept in the store and sent before the client goes live | **Done**: the proxy keeps a room read offline (opening it, `m`) in its store and shows it read, and sends it before the clients go live, checked against the bridge first: a mark-unread made elsewhere meanwhile stands, and a room the bridge holds read as far is not sent again. On Matrix a late read reads the room through its newest message, as every read there does. Marking unread stays refused offline. |
| **1d: Android client** (Phase 5) | phase one, a client of a kithd elsewhere ([design-android.md](design-android.md), decided 2026-12-18: kith's Go client and a Gio window in a thin Kotlin shell): ~~a `buf breaking` check~~ (#642) · the app's frame with its device key in Keystore · joining by `kith://pair` QR · kith-proxy's store and failover as a package the app runs · reading · sending only when connected · notifications, a `NotificationStream` backlog (built: `since_unix_ms`, a day kept in memory) and a UnifiedPush sink in `notify` (encrypted, wake only, a secret endpoint per profile) · failing over per 1b. Phase two: spikes (WhatsApp, Signal and Google Messages linked beside their official apps on one phone), then a bridge on the phone (Phase 6), Matrix single sign-on from a remote client | **Done** (#641, #642, #671, #673, #675, #677). Takes the most calendar time of step 1. The push carries a wake and nothing else: the app syncs from the bridge over TLS right after. The spikes decide only whether the phone can be a bridge, so the client does not wait on them (Eugene, 2026-11-25). |
| **2: names, everywhere the same way (S4)** | the rest of the name pipeline | **Done** (#599): `[display] first_name_only` (off by default) and `[[display.name_rule]]` (`first_name_only`, `strip`, `name`; per space, room and person, narrowest wins), shaped by kithd for every window and notification. The whole global → space → room pipeline, each rung narrowed by sender, goes through `domain.Narrowest`, the resolver every other setting uses; a room resolves against its first home by `[display] priority`. The default was decided first: a room no rule names shows names as it did before. |
| **3: Matrix sessions** | list an account's other sessions, rename them, sign old ones out | **Done** (#705): `kith sessions` lists the account's sessions (kith's own marked), `rename` names one, `sign-out` ends old ones with the account password (UIA), which revokes their access tokens; it refuses kith's own session. A homeserver that takes no password for it (single sign-on, OAuth) is sent to its own account page. Command line only: the windows have no screen for it yet. |

## Follow-ups

Gaps that finished work left, most found by its failure reviews. Not ordered; each is
small and ships on its own.

### Desktop client

- **A thread whose root cannot be fetched** never loads older replies: the root is
  asked for first and not again after a failure.
- **Banners clear only on the next connection check.** A failed page's banner comes
  down when that page is read (#449); every other failure (reactions, receipts, sends,
  search, links, filing) stays until a device or status read succeeds.
- **A draft that still fails to save when the window closes is lost.** On a profile
  switch and a reload it is kept (#450).
- **Failed sends** go to the window's own "Not sent" list; the terminal client queues
  them in kithd instead.
- **The person card**:
  - Ignore and Block, as the terminal client has them;
  - starting a DM from a card when there is none;
  - a member list, so a card opens from one, and **Card** on rooms other than DMs;
  - `from:key:value` in search, resolved through the people call.
- **Settings**:
  - the lists of records, each written whole: notification rules (with quiet hours as
    a time range), name rules, identities, space rules and filters;
  - place lists, with Places settings narrowed to the profile;
  - the tag editor;
  - rows that pair two keys, such as a code's length as one range.
- **The filing picker**: a filter box, and New tag and New space rows.
- **Commands**: their key bindings and setting up their secrets, which are in the
  terminal client only.
- **A second bridge** joined from the window is added after the first, which stays
  the one dialed; choosing between them waits for Phase 3.
- **The verification dialog** is wider than a phone's screen.
- **`kith --open` with no window running** starts a terminal client; whether it starts
  the desktop instead is a device setting, undecided.
- **Version skew with a remote bridge**: the relay matches the app, but a kithd on a
  server may be older. A version in `Status`, refused on mismatch, would serve the
  remote terminal client too.
- **Keyboard-first use**: whether the desktop wants a vim-style navigation layer like
  the terminal client's, or conventional shortcuts are enough.
- **Shown names after a home change** (#599): a room the network moves into a space, or
  one a rule-matched tag picks up, changes home without a reload, so the window keeps
  the old shown names until it reads them again.
- **People-named room labels** keep whole names under `first_name_only`; only the
  terminal client shortens them (#599).

### Terminal client and kithd

- **The terminal client onto kithd's narrow calls**:
  - filing (`FileRoom`): it still rewrites the whole config, and so can still drop an
    entry that also names another profile's rooms, which kithd's filing no longer does;
  - settings (`ConfigSettings`, `SetConfigSetting`);
  - the phonebook (`People`, `PersonCard`, `SetPersonField`), needed once the terminal
    client dials a remote bridge.
- **One command runner.** kith-relay runs a copy of the terminal client's code for
  `[[command]]` scripts (capture, timeout, failure text); one package should hold it.
- **A scheduled message asked for again after it went out** is queued again, under the
  same transaction ID. Matrix drops the duplicate; other networks may not.
- **Rankings across profiles.** Word completion and emoji ranking with the `global`
  scope rank from every room, whatever profile asks; so do direct-chat candidates, the
  directory and message counts. Room key export is not narrowed to a profile either.
- **A profile's calls and lists judge rooms differently.** Calls follow the rail, while
  lists, streams and the queue also hold a room kithd no longer lists. So a draft in a
  room since left is listed but cannot be edited, and a room just created or joined
  from a terminal client that names a profile is refused until the next sync lists it.
- **A profile's own notification rules.** A `[[profile]]` block may hold notification
  rules, quiet hours among them, which replace the shared ones for that profile's rooms
  (decided 2026-11-19; design-clients.md open question 1). Nothing else is overridden
  yet.
- **Words typed during a profile switch**, for a room the new profile does not hold,
  are saved only once a profile that holds it is back.
- **Creating a room from a script**: a `create_room` tool on kith-mcp and a
  `kith room new` command, both over kithd's existing `CreateRoom`, so a hook can open
  a group without the app.
- **Rooms and senders by integer key in the cache.** `messages` keeps the network's
  room and user IDs as text in every row (38 and 24 bytes on average), and again in
  the indexes that lead with them; Telegram's and Slack's event IDs repeat the room ID
  as their prefix. Measured 2026-11-21 on a 401 MB cache of 238k messages: 50 MB of
  text, 32 MB of IDs and names in the rows, 20 MB of full-text index, so most of the
  file is IDs and their index copies. `rooms` and a new senders table get integer
  keys, and `messages`, its indexes and the tables keyed by message reference them;
  `room_aliases` and `MergeRoom` move to the integer key. A **migration that keeps
  every row**, never the rebuild: the cache holds history the networks no longer
  return. It must be a no-op on a new file, as every migration is, and an older
  binary opening the migrated cache rebuilds it (docs/database.md), so the release
  says not to go back, and the copy kept aside is checked before the upgrade.
  `sender_name` stays: it names a sender who is no member of the room.
- **Encrypted archive copies of the same bytes share one file too** (design and plan
  first). Plain copies already do: a video reposted in many messages is one file, each
  message's name a hard link to it. A sealed copy (`encrypt_media`) is bound to its own
  name (the name is the cipher's additional data), so two messages cannot share one.
  The design picks how a shared sealed body is named and bound (by its content's hash,
  with a per-message pointer, or a sealed index), what a restore on another machine
  re-seals, how turning `encrypt_media` on or off moves a shared copy, and how a copy
  deleted by hand frees its space; it keeps "one copy cannot pass for another's".

### Remote clients

- **Matrix single sign-on from a remote client.** The OAuth and SSO flows
  (`internal/matrix/oauth.go`) run in kithd and listen for the browser's redirect on
  kithd's own loopback, but the browser opens on the client's machine, whose loopback
  is another; the login cannot finish. A password login works remotely; SSO must be
  done on kithd's machine for now. The fix: the client listens on its own loopback and
  hands kithd the redirect it receives (the code and state) over the login's stream,
  kithd keeping the PKCE verifier and the token exchange. Logins that read a browser's
  cookies (Meta, Instagram, LinkedIn) need the same check: whose browser they read when
  the client is remote.

### Failover between bridges

What step 1b left ([design-failover.md](design-failover.md), As built):

- **A Google Messages visit moves Google Messages down for good.** A standby bridge's
  connect to stay linked takes the one web session, the higher bridge's adapter does not
  take it back on `BROWSER_INACTIVE`, and 5 minutes later the standby takes Google
  Messages over. First a live probe of whether Google tells the higher bridge it may
  take the session back once the visit ends; if not, the highest bridge holding Google
  Messages takes it back after a visit (drafted, not run). The probe needs a second
  pairing on the phone.
- **Nothing of 1b has run against live bridges.** Step 4's probes (one send from two
  bridges of one account, on each network) and open question 8's (how long WhatsApp,
  Signal and Google Messages keep an idle linked device) need a second bridge linked to
  each account; until then the proxy resends across bridges on the strength of the
  derived IDs.
- **Calls that name no account go to the primary**: search, `MessagesAround` and
  `MessagesFrom`, a person's card, logins. Streams the proxy only forwards are not ended
  by a move, and a key rotated by a bridge other than the first is followed at the next
  start.
- **A clock apart by more than a network's alive window** misjudges held, in the proxy
  and in standby.

### Tests

- **The slowest tests, made faster or removed.** Every push runs `make quick`, and the
  desktop's tests alone take about 87 s of it. Time each suite, Go and desktop, and list
  the slowest. Remove a test whose cases another test already covers; rewrite the rest
  to check the same cases in less time. The desktop's remaining fast-check properties
  (16 files) are likely candidates: they repeat random runs, and a replacement is
  deterministic, an exhaustive search within a bound as the timeline's tests are
  (#457). A replacement must still fail on the bugs its test was written for.

## Backlog

Not ordered; taken when a reason appears.

- **Unread summary in the terminal window title**, for example `kith (3)`, so a
  backgrounded terminal tab shows something is waiting.
- **Per-message delivery status** from bridges that report one (sent to the remote
  network, failed there), shown on the message as kith's own send status is.
- **Following the other networks' links**: Messenger (`m.me`), Instagram (`ig.me`,
  `instagram.com/direct`), Slack message links and LinkedIn messaging links go to the
  chat in kith, the way Matrix, Telegram, WhatsApp and Signal links already do.
- **Server-side search** for history that was never cached locally (Matrix's
  `/search`, and the networks that have one), merged into the same results pane as a
  separate, slower tier.
- **iMessage**, only through a helper on a Mac (the shape of `kith-signal`); no other
  approach works today.

## Later: platforms

- **Full Windows support**, released as a zip and through Scoop or winget. It builds
  for Windows today but has never run there. What it takes: Windows in the test matrix;
  toast notifications (the desktop sink is D-Bus); the native file dialog (the picker
  uses the XDG portal); clipboard and link-opening defaults; `matrix:` and `tg:` links
  through the registry and Windows Terminal; starting `kithd` at login; signed
  binaries so SmartScreen does not warn. Windows Terminal will be required: the old
  console cannot draw the TUI.
- **The desktop client on macOS and Windows**: it is packaged for Linux only.
- **Native macOS notifications.** Today the desktop notification sink is D-Bus; on
  macOS the notification command hook is the way to be notified.

## Deferred

- **Pinned messages (#76)**: reading `m.room.pinned_events` and listing a room's pins.
  Deferred on a measurement: pins turned out to be rare in the rooms it was measured
  on. It comes back when someone needs it.

## How to read this

- **IDs** (`#100`, `S4`) are stable identifiers, not order: commit messages refer to
  them, so they are never renumbered. They are not GitHub issue numbers.
- Every item ships on its own, behind configuration that defaults to today's
  behaviour.
