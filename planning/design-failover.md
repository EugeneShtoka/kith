# Plan: failover between bridges (step 1b)

The step-by-step plan for Phase 3 of [design-clients.md](design-clients.md): the heartbeat,
a client failing over between bridges, resuming at another bridge, sends that go out
once across bridges, standby bridges, and a client on several bridges. What it must do
is decided there (Discovery, selection, failover; Standby; Heartbeat per network; open
questions 2, 6 and 9). This file is how it gets built, against the code as of
2026-11-23 (`7b4af62a`), and the few calls the design left to the build.

## Where the code stands

- **One bridge per client.** `device.toml` holds a `[[bridge]]` list (`config.Bridge`:
  name, addresses, key ID), but `setup.JoinedBridge` takes `Bridges[0]`, and
  `kith join` writes only the bridge joined. `dialBridge` already tries a bridge's
  addresses in order and pings an idle HTTP/2 connection (15 s idle, 10 s wait).
- **kith-proxy** (#629, open) is where failover goes (DECISIONS 2026-11-22): every client
  on a machine dials it, so the TUI, the window, kith-mcp and kith-notify fail over
  together and none of them learns about bridges. Its store (#632, open) numbers its
  own changes and keys messages by room and event ID, so a second bridge's copy of a
  message lands on the first's row.
- **Liveness.** `Status` gives each account a phase (`LOGGED_OUT`, `CONNECTING`,
  `ONLINE`, `FAILED`) and `online_at`. Nothing says an account is still alive, or has
  caught up, after it went online; no network's keep-alive is recorded. LinkedIn's
  `Heartbeat` handler only refreshes cookies; Signal's helper beat is between kithd and
  the helper. `Status` carries no version.
- **Resuming.** `Messages` resumes from a change number in the bridge's epoch, at most
  5000 behind (`tailBehind`), else `read_again`. Another bridge's number is always
  another epoch, so today a client failing over reads everything again.
  `message_changes` has no time column.
- **Sends.** `Draft.txn_id` dedupes a repeated send on one bridge. Across bridges it
  already holds where the network ID is derived from it: Telegram's `random_id`
  (fnv of the txn), Google Messages' tmp ID (SHA-1 UUID of it), LinkedIn's origin
  token (the txn itself). It does not where the ID is minted and remembered in memory:
  WhatsApp (`messageIDFor`), Signal (`sentAt`, the send time is the ID), Instagram
  (`otid`). Messenger mints a fresh `otid` on every send, so even a retry on one bridge
  is a second message. Matrix's `txnId` dedupes per device only. Every client mints a
  txn (kith-mcp too).
- **Notifications.** A notice's ID is `<boot>-<count>` (`Notifications.notify`): unique,
  but two bridges notifying one message give two IDs, so kith-notify shows both.
- **The mesh's roster** lists every bridge with its key and addresses
  (`Store.Bridge`), and every device; a bridge renders the roster into the paired
  devices it admits. So a client
  joined to one bridge can find and dial the others with the key it has.

## Calls

Decided 2026-11-25: 2, 3 and 5 as recommended, 7 with every hold time a setting; 1, 4
and 6 left on the recommendation (6's #632 has merged).

1. **The beat is a stream.** `Beat` (server stream on BackendService) sends the bridge's
   whole status every 30 s and at once on any account's change. The proxy holds one per
   bridge in its list; a standby kithd holds one per higher bridge. *Rejected:* polling
   `Status` every 30 s (an account going stuck waits for the next poll, and each poll is a
   request where the stream is one frame).
2. **One rule, per account, for both standby and the client's choice.** An account is
   *held* by a bridge when its beat is fresh and the account is alive and caught up (or
   stuck for a reason that is not the bridge's: the GM phone, a network down). It is
   *active* on the highest-priority bridge that holds it. A standby bridge connects an
   account only when no higher bridge holds it; a client takes each account's rooms from
   the bridge where it is active. When the top bridge holds everything, that is the
   whole-bridge rule of 2026-11-19; when it holds all but WhatsApp, WhatsApp alone moves
   down, rather than the whole bridge being unhealthy while its other accounts are fine.
   *Rejected:* whole-bridge health first and per account only when no bridge is healthy
   (two rules, and the switch between them is a third place to flap).
3. **Priority is the bridge's own**, `[bridge] priority` in that machine's `device.toml`
   (higher first; none means never standby: always active, as today), sent in its beat.
   Clients and standby bridges read it from the beat, so they cannot disagree. Ties go
   to the lower key ID. A client's `[[bridge]]` order is only the order it dials in to
   hear the beats. *Rejected:* a priority per client (two laptops choosing different
   active bridges while the bridges themselves agree on another).
4. **The `[[bridge]]` list is filled from the roster.** The proxy asks its bridge for the
   roster's bridges and adds those missing, by key ID, with the roster's addresses
   (tailnet ones included, per remote.md); a bridge removed from the roster is dropped.
   *Rejected:* `kith join` per bridge (one join already admits the device everywhere).
5. **Send IDs derived from the txn on every network.** WhatsApp's message ID, Instagram's
   and Messenger's `otid` and Signal's send time computed from the txn rather than
   remembered, so the second bridge sends the same message the network or its clients
   already hold; the txn carries its own time (`kith-<ms>-<random>`) for Signal's. Matrix
   puts the txn in the content (`kith.txn`) and the bridge checks the room's last 50
   events for it before sending. *Each is probed live before it counts* (step 4).
   *Rejected:* the timeline check on every network (WhatsApp and Signal do not echo own
   sends to a second device reliably, and the check is a race the derived ID is not).
6. **Failover builds on the proxy's store (#632).** The proxy resumes each bridge from its
   own position and writes what arrives into the one store, which already dedupes by
   room and event ID; clients keep reading the proxy's numbering and never see a
   failover. *Rejected:* failing over in a forwarding-only proxy (it would have to
   renumber, or send every client `read_again` at each failover).
7. **Hold times, each a setting** (Eugene, 2026-11-25): `[failover]` in `config.toml`,
   for every device, and in `device.toml` over it, as `[gui]` is: `stale_after`,
   `move_back_after`, `stand_down_after`, `take_over_after`, `standby_connect_every`.
   Their defaults: a client fails over at once on a dropped connection and after 90 s
   without a beat; it moves back up to a higher bridge after that bridge has held the
   account for 2 min. A standby bridge stands an account down after a higher bridge has
   held it for 2 min, and takes it over after 5 min with no higher bridge holding it.
   A standby bridge connects each idle account once a day until caught up (WhatsApp and
   Signal drop a linked device after about 30 days idle; checked in step 6, open
   question 8).

## Plan

Each step is its own PR, lands working behind defaults that keep today's behaviour,
and gets a failure review (CONTRIBUTING.md) before it is done.

### Step 1, feat: each account's heartbeat, and kithd's version

- `NetworkStatus` gains `alive_at` (the last evidence in the table's "alive" column),
  `caught_up` (since the latest connect), `not_ours` (stuck for a reason every bridge
  shares: the GM phone, the network down) and, for Matrix, `keys_ready` (this device
  cross-signed and the key backup restored, or none to restore). `StatusResponse` gains
  `version` (`buildinfo`) and `priority` (zero until step 6).
- Each adapter records its evidence: Matrix's `/sync` answers; whatsmeow's keep-alive
  (`KeepAliveTimeout`/`KeepAliveRestored`) and `OfflineSyncCompleted`; the Signal
  helper reporting the server websocket's keep-alive and `QueueEmpty`; Telegram's ping
  and `getDifference` with no gap; Slack's ping and hello; LinkedIn's realtime
  `Heartbeat` and the sync-token listing; GM's long poll and phone events; messagix's
  keep-alive and first sync.
- `Beat` (call 1) and the per-network windows; `kith status` shows each account as held
  or stuck and why, and the version.
- **Measuring.** kithd logs each account's longest gap between alive evidence per hour.
  A week of it on elitedesk's LinkedIn, Messenger and Instagram accounts sets their
  windows (3 min, 90 s, 90 s until then), recorded in design-clients.md's table.
- **Failure review** (caches a derived result: held is derived from events): a generator
  over each adapter's event sequences (connect, keep-alive, timeout, restored, queue
  drained, disconnect, reconnect mid-drain, the clock passing the window) asserting
  held exactly when the table says; blind spots: a reconnect that resets `caught_up`
  before its drain, a keep-alive answered on a connection already replaced, a quiet
  account.

**As built** (2026-11-25):

- **Two kinds of alive.** Only Matrix (each `/sync`), Slack (each pong, `LatencyReport`)
  and LinkedIn (each realtime `Heartbeat`) hand kith one event per answer. whatsmeow,
  signalmeow, gotd, libgm, messagix and instameow say only when their keep-alive *fails*,
  and reconnect on their own; for them an adapter reports `HeardAnswering` when it
  connects and `HeardSilent` (with the last answer) when the library says so, and the
  account is alive at any moment in between. A silence whose last answer is from before
  the account last went offline is an earlier connection's, heard late, and ignored.
- **Caught up**, per network: Matrix the first sync; WhatsApp `OfflineSyncCompleted`;
  Signal `QueueEmpty`, which the helper now forwards (`signal.v1.QueueEmpty`, so helper
  and kithd must be the same build), kept until logged out: signalmeow sends it once the
  signed-in socket is up, which can be before it says connected (both sockets), and not
  again when only the other socket reconnects (found live 2026-11-27); Slack the catch-up fetch finishing; LinkedIn the
  sync-token listing; Messenger messagix's connect, which comes after its first sync;
  Instagram the changes taken reaching the latest sequence ID there was at connect;
  Google Messages the long poll open with the phone answering. **Telegram** counts as
  caught up when gotd's update manager starts, before its `getDifference` returns: gotd
  has no hook for that.
- **not_ours** is only Google Messages' phone (`PhoneNotResponding`). A network down for
  everyone is not told apart from one down for this bridge.
- **keys_ready**: cross-signed and holding the backup key *or room keys* (a restore by
  recovery key or passphrase imports keys without keeping the backup key), or no
  cross-signing at all. A device with keys only from its own sends counts as ready.
- **version** is `buildinfo.Short`: the version and the commit's first 12 characters,
  since every local build is "dev".
- **Measuring**: an `alive gaps` line per account per hour in kithd's log
  (`longest`, `window`). It measures only the three networks with an event per answer;
  for Messenger and Instagram there is nothing to measure, since messagix and instameow
  report no answer, only a dropped socket, so their 90 s stands for a silence the
  library has already turned into a reconnect.
- **Held** is computed by whoever reads the status (`daemon.NetworkStatus.Held`) against
  its own clock; a client whose clock is off a remote bridge's by more than a window
  misjudges it. Step 5 should judge a beat by when it arrived.
- **Failure review**: `TestStateHeldFollowsItsConnection` walks every sequence of five
  steps (12 kinds) from four named starts against a model that tracks connections, not
  times; each guard in `State` was removed in turn and the test caught it. Left: a
  caught-up from an earlier connection arriving after the next connect (adapters order
  their own events, and none sends one late that we know of), and a quiet account that
  is actually broken on an answering-kind network (the library's own keep-alive is
  trusted).

### Step 2, fix: a notification's ID is its message's

- The notice ID is the message's event ID, and its revision for an edit that raises one;
  notices with no message (backups, media) keep `<boot>-<count>`. kith-notify and the
  window already show one ID once per profile; they now show one message once across
  bridges (two active after a partition, or a client failing over mid-notification).
- Small and independent; can go first.

**As built** (2026-12-03):

- **The message's ID alone, no revision.** The one edit that notifies is a stand-in's
  (a placeholder the network later fills in), and the placeholder itself never
  notified. A bridge that missed the placeholder sees only the filled message, so the
  ID must not depend on having seen it.
- **A captured code is a notice of its own**, `code:<event ID>`: one message can raise
  both, and under one ID the listener would drop the second.
- A burst summary or a "from earlier" fold carries the ID of the message that raised it,
  so a bridge counting a message another showed is shown once, whichever arrives first.
- Test: `TestOneMessageGivesOneIDOnEveryBridge`; Deliver minting, the code sharing the
  message's ID, and the code minting were each caught.

### Step 3, feat: a stream resumes from a time

- Schema: `message_changes` gains `at` (when this bridge committed the change), indexed;
  rows before the migration get the message's own time.
- `MessagesRequest` gains `since_time`. The bridge replays every change committed at or
  after it less a 2 min grace (clock skew, and a message the old bridge took a moment
  before this one); older than its oldest change, `read_again` as today.
- **Failure review** (merges what two writers wrote: two bridges' copies of one
  message): `TestTheCacheAndTheClientResolveHistoryAlike` gains a second bridge whose
  changes arrive in another order and at other times, resumed from any time the first
  was last heard; the store's rows must equal either bridge's cache once settled. Blind
  spots: an edit or redaction that reached one bridge only, a clock 90 s apart, a resume
  time inside a burst, ties at one millisecond.

**As built** (2026-12-09):

- **A side table, not a column**: `message_change_times`, a row beside each
  `message_changes` row. SQLite has no `ADD COLUMN IF NOT EXISTS`, so a column could not
  be migrated (docs/database.md).
- **Rows from before the upgrade take the upgrade's time**, not the message's: an edit
  since the message was sent is newer than its own time, and a resume would skip it. A
  resume from before the upgrade reads again instead.
- `MessagesRequest.since_unix_ms`, read only when `since_epoch` is not the cache's;
  `Cache.ChangeSince` turns it into a number and the stream goes on as from one.
- Test: `TestASecondBridgeResumedFromATimeSettlesAlike` (internal/db) takes every order
  on each bridge, steps at once, 1 s and 1 min apart, the client heard just before
  each step, and the second bridge as early as the grace allows (30 s ahead, its clock
  90 s slow). Caught: a change keeping its first time, no grace, a 31 s lead.
  `TestChangeSinceResumesBeforeTheFirstChangeAtTheTime` caught `>` for `>=`, the last
  change for the first, and no oldest-change check; the upgrade test, the message's own
  time.
- Left: a change that reached the second bridge more than the grace before the client
  last heard the first, and never the first, is not replayed until it changes again
  (the step 5 proxy cannot tell). An edit deleted without `[display.deleted] keep`
  does not settle alike on two bridges even without a failover (one shows the older
  version, one nothing); left out of the test.

### Step 4, feat: a send goes out once whichever bridge sends it

- Call 5 on every network, Messenger included (its `otid` from the txn, which also
  makes a retry on one bridge safe); the proxy mints a txn for a send that comes
  without one.
- **Probes before merging**, each on a live account: the same send from two bridges of
  one account delivered once on WhatsApp (to another phone, and in a group), Signal,
  Telegram, Instagram, Messenger, LinkedIn and Matrix. A network where it shows twice
  gets the timeline check, or is listed in the PR as not safe to retry across bridges
  (the proxy then does not resend there, step 5).
- **Failure review** (concurrent): a send whose answer is lost after it went out, retried
  at a second bridge; the first bridge sending late, after the second; both at once; an
  edit of a message only one bridge has seen.

**As built** (2026-12-09):

- **The txn carries its time**, `kith-<unix ms>-<random>` (`domain.NewTxnID`, and the
  window's composer). `domain.TxnTime` takes that time only within 5 min of now: a send
  retried at another bridge comes within seconds, while a queued send (its txn minted when
  it was scheduled), one held through a long outage, a client clock far off, or a txn from
  an older client goes at the time it is sent, as before, rather than dated in the past.
- **WhatsApp**: the message ID is WhatsApp Web's prefix and 9 bytes of the txn's
  SHA-256, with no time in it, so it holds at any age; the remembered map is gone.
  **Signal**: the sent time is the txn's. **Instagram**: the `otid` is the txn's
  milliseconds above 22 bits of its FNV hash (`domain.TxnEpochID`). Both still remember
  each unfinished send's value, so a retry here past the 5 min keeps it.
  **Messenger**: the plain thread's `otid` and the encrypted chat's message ID are
  `TxnEpochID` too, which also fixes a retry on one bridge going twice; like Instagram it
  remembers each unfinished send's, so a queued send retried past the 5 min keeps it.
- **Files** carry the txn too (`SendFile`'s `txn`, `SendFileRequest.txn_id`): the queue
  and kith-mcp pass theirs, and each network's file send takes its ID from it as its text
  send does (Instagram's caption, a message of its own, from the txn plus `-caption`).
  Slack's upload takes no retry key, so a retried Slack file can still post twice.
- **Matrix**: the content carries `kith.txn`; before sending, the bridge reads the
  room's latest 50 events and sends nothing if one of its own carries the txn.
- **Edits** are left as they were: one applied twice sets the same text.
- **The proxy does not mint a txn yet**: every client mints one, and the proxy only
  forwards until step 5 makes it resend; it mints there.
- **Probes not yet run.** They need a second bridge linked to each account.
- **Failure review**: `TestASendLandsOnceWhicheverBridgeSendsIt` walks every sequence
  of up to three tries at two Matrix bridges (separate devices, so the homeserver's own
  txn dedupe does not help), each answer kept or lost, with other people's messages, one
  quoting the txn, and an own message of another send between tries, up to the first try
  being the 50th newest event. Dropping the check, the `kith.txn`, or the own-sender
  guard each failed it. The derived IDs' tests (`TestATxnIsOneMetaIDOnEveryBridge`,
  `TestATxnGoesAtOneSentTimeOnEveryBridge`, the WhatsApp and Instagram ones) compare two
  adapters; removing each derivation or memory failed them. Left: the Matrix check is a
  race, so two bridges sending at once, or the first bridge's send landing after the
  second's check, go twice; a first try pushed out of the latest 50 events; an
  encrypted room whose key has not reached the second bridge yet; on Signal two
  sends minted in one millisecond by one account (as before, when it was the send time).

### Step 5, feat: the proxy fails over

- The `[[bridge]]` list filled from the roster (call 4), and the client half of
  `[failover]` (call 7); the proxy dials every bridge's
  `Beat`, and serves each account's rooms from the bridge where it is active (call 2),
  which while no bridge has a priority is the first in the list that holds it.
- On a switch: `Messages` resumed at the new bridge from the time last heard (step 3),
  its own position kept per bridge in the store; the unary calls go to the account's
  bridge.
- `Send` buffered up to 5 s when the bridge drops, then sent to the next with its txn
  (step 4); an upload in flight fails, as today, and the client starts it again.
- `Status` through the proxy names the bridge in use per account; the window and the TUI
  show it beside the connection line.
- This is where "a client on several bridges" lands too: one store, each room from the
  bridge whose accounts hold it, each profile's room set merged across bridges
  (design-mesh.md decision 6, design-desktop-cache.md, Failover).
- **Failure review** (concurrent, merges writers): a model test of the proxy against two
  or three fake bridges whose beats go stale, drop and come back in every order, with
  sends and a client's streams in flight; it asserts no message a bridge delivered is
  missing from the store once settled, no send is lost or sent through two bridges
  without its txn, and the proxy does not swap bridges inside the hold times. Blind
  spots: a bridge back before the 2 min hold, two bridges going at once, the roster
  removing the bridge in use, a bridge whose key rotated (it is the same bridge).

**As built** (2026-12-18):

- **The message stream is the store's, live as held** (call 6). Every client reads the
  proxy's numbering, so neither a move nor the bridges going and coming back has it
  read again. Each bridge's `Messages` is followed all the time, its position kept as
  `messages/<bridge ID>` (the one bridge's old `messages` taken over); a message is
  written only from the bridge its account is served from, of the others only where
  the stream stands. A move reopens the new bridge's stream from when the last bridge
  was last heard holding the account (`since_unix_ms`, step 3); an account's first
  bridge replays from the proxy's start. A room no profile holds yet has the profiles'
  rooms read before its first message is written, or a client's stream in a profile
  would pass over it for good.
- **Routing.** A call goes to the bridge of the account the first ID in its request
  names (a room's, an event's, an account's `on`), read from the request in the
  client's own encoding; one naming none goes to the primary, the first ranked bridge
  whose beat is fresh. The answers that list accounts (`Rooms`, `Spaces`, `Rail`,
  `CachedUnread`, `LastMessages`, `CachedInvites`, `Drafts`, `Selves`, `Accounts`,
  `Identities`, `Status`) are asked of every bridge some account is served from and
  merged entry by entry, an entry naming no account taken from the primary; the
  streams that say what changed are fanned in the same way, and end at any move so the
  client reopens them where the accounts are now. The store's kept answers are read
  through the same merge.
- **The choice** is call 2 with call 7's two client hold times, `[failover]
  stale_after` and `move_back_after`; a dropped `Beat` stream moves at once. At the
  start an account waits up to 10 s for a higher bridge not heard yet rather than
  taking the first beat. Held is judged at the beat's arrival on this machine's clock;
  a bridge whose clock is off by more than a network's window is misjudged.
- **Sends**: a `Send` without a txn gets one; a bridge that does not answer has it held
  5 s and tried every 250 ms at the account's bridge then. An answer, an error among
  them, is the client's.
- **Status** carries `NetworkStatus.bridge`; the TUI's status line says "via" and the
  bridges, the window a banner, while any account is served from a bridge other than
  the first.
- **The roster** is asked of the primary bridge (`MeshStatus`) 10 s after the start and
  every 10 min after; a changed list is written to `device.toml` and the proxy serves
  the new one from the start. The store is kept while the bridge it was filled from is
  any in the list.
- **`[failover]`** is read at the start, `device.toml`'s over the bridges' config as the
  store kept it; a change applies at the next start.
- **Not followed to an account's bridge**: search, `MessagesAround`/`MessagesFrom`, a
  person's card and logins go to the primary; streams the proxy only forwards (logins,
  `Beat`, `ConfigChanged`) are not ended by a move. A key a bridge other than the first
  rotates is followed at the next start; each bridge's key is checked one after
  another at the start, up to 10 s for one not answering.
- **Step 4's probes are still not run**: the proxy resends across bridges on every
  network on the strength of the derived IDs.
- **Failure review**: `TestAnAccountMovesOnlyAsTheHoldTimesSay` walks every sequence
  of beat steps (held, stuck, silent, dropped at each bridge, 30 s passing), two
  bridges to five steps and three (the third ranked first) to four, against a model
  that keeps its own record of how long each bridge has held the account. No move-back
  hold, no failover to the holder, no move off a dead bridge, no staleness, a drop not
  moving at once, the held-since kept across a break and no first wait each failed it
  (staleness and the drop only once the model judged freshness itself).
  `TestAFailoverLosesNoMessageAndSendsOnce` runs the proxy against two fake bridges
  linked to one WhatsApp account through every ordered pair of twelve events (each
  bridge out of reach and back, gone for good, silent with its connections open, the
  account stuck and holding again, messages, sends, a send whose answer is lost) with a
  message after each, and asserts every message the network delivered is in the store
  once settled, every send told it went out reached the bridges under one txn, none
  without, and a lost answer is sent by the other bridge when it is there. Dropping the
  replay on a move (caught once the test had a bridge going silent and waited for the
  first fill), the minted txn and the retry each failed it;
  `TestAnAccountIsAnsweredFromItsBridge` caught the merge keeping every bridge's
  entries. Left: the stream's own filter (writing every bridge's copy) is not caught,
  since two bridges' copies settle alike; it keeps a late, older copy from a bridge an
  account is not on from showing meanwhile. The roster removing the bridge in use is
  not run end to end (the restart keeps the store, `TestTheStoreIsOneBridges`).

### Step 6, feat: standby bridges

- `[bridge] priority` (call 3) and the standby half of `[failover]` (call 7); kithd dials each higher bridge's `Beat` over the mesh's
  addresses and connects only the accounts none of them holds (call 2), with the hold
  times of call 7. A standby account connects once a day until caught up.
- `kith status` and the settings say which accounts are on standby and which bridge
  holds them.
- **Probes**: how long WhatsApp, Signal and Google Messages keep an idle linked device,
  and how long each queues messages for it (open question 8); the daily connect is
  changed if any is shorter.
- **Failure review** (concurrent): the model test of step 5 gains the bridges' own
  decisions, partitions between them and between them and clients, and clocks apart; it
  asserts that once connected and settled each account is active on exactly one bridge,
  the highest holding it, and that a partition leaves it active on each side and no
  account on none. Blind spots: two bridges of equal priority, a bridge that holds an
  account but whose beat cannot reach the standby one, Google Messages taken by a lower
  bridge while a higher one still holds it.

**As built** (2026-12-18):

- **The priority is `[failover] priority` in `config.toml`**, a key of the machine's own
  (`config.Local`), not `[bridge] priority` in `device.toml`: kithd never reads
  `device.toml`, and `[bridge]` cannot sit beside its `[[bridge]]` list. The standby
  hold times are `[failover]` keys beside it, shared: `stand_down_after` (2m),
  `take_over_after` (5m), `standby_connect_every` (24h) and
  `standby_connect_gmessages_every` (240h: Google Messages' connect takes the one web
  session from the bridge using it; decided 2026-12-18). The beat's `priority` is it.
- **Standing down is the config without the account.** kithd hands each network the
  config less its accounts on standby (`config.WithoutAccounts`), which every adapter
  already treats as a removed account: connection closed, session and rooms kept. One
  account changes per call, so Signal never reads one gone and one come as a rename.
  `State` marks those rows `standby` with `held_by` (new `NetworkStatus` fields 11 and
  12); `Held` says a standby account is not held, even while it connects to stay
  linked, so neither a client nor another bridge takes it from there.
- **The rule** (`standbyRule`) goes by the beats this bridge hears itself, through the
  mesh's dialers (`Devices.followBeat`, one `Beat` stream per roster bridge while the
  priority is set): a bridge above is one of higher priority, or equal and a lower
  ID, heard at least once. An account connects at kithd's start unless a bridge above
  holds it once all are heard (or failed), up to 10 s; one whose owner was never
  learned here connects to learn it. It stands down after a bridge above has held it
  for `stand_down_after`, and connects again after none has for `take_over_after`.
- **Staying linked**: each account's owner and last catch-up here are kept in
  `standby-<instance>.toml` in the state dir. A standby account connects once its
  interval has passed since, until caught up on that connect (a row left from before
  does not count), or for 15 minutes; one that did not catch up is tried again after
  an hour. One never seen is counted from when first seen.
- **Shown**: `kith status` on the bridge says "standby" and why; neither the TUI's
  down mark nor kith's logged-out notice counts a standby account; the desktop's
  status table says who holds it. The proxy reads the beat with the same mapping
  (`daemon.BeatStatus`), so a standby account is never taken from its bridge.
- **Failure review**: `TestEachAccountSettlesOnTheHighestBridgeHoldingIt` runs two or
  three bridges, each with its own rule, beats judged by `Held` on the receiver's clock,
  through every sequence of links dropped, silent and healed, bridges down and back
  (a fresh rule), the account stuck and not at each, and time passing (two bridges to
  four events, three to three or two), from settled starts, started together, clocks
  60 s apart, two of equal priority, and the lowest ranked first. Settled, each bridge
  not stuck holds the account exactly when no bridge above it that it hears does, and
  bridges all stuck still connect it; on the way, none stands down or takes over
  before its hold time by the model's own record of what it was shown.
  `TestAStandbyAccountConnectsToStayLinked` and
  `TestStandbyHandsEachNetworkOneAccountAtATime` cover the visits and the handing.
  Each of these failed them: freshness or the open stream left out of holding, no
  ID tie-break or the wrong way round, standing down or taking over at once or never,
  no first wait, a held-since kept across a break, an old row counted as caught up, no
  Google Messages interval, no visit limit, no wait before a retry, every change handed
  in one call, and `Held` ignoring standby. The hold-time checks bound both ways: no
  move before its time, and none left undone after it.
  Left: beats are not relayed, so with a link cut between two bridges that both reach
  a third, both connect (the partition case, tolerated); a clock apart by more than a
  network's alive window less its gap misjudges held, as in step 5. The
  probes of open question 8 are not run (published figures in the step's board notes: WhatsApp 30 days, Signal
  45, Google Messages a few weeks). Nothing has run against live bridges.
- **Google Messages' one session goes back to the highest bridge** (2026-12-28). A
  standby bridge's connect takes the session, and the adapter leaves one another took
  (`BROWSER_INACTIVE`), so a bridge that has the account connected for good asks for it
  back (`Adapter.TakeBack`) once a bridge below it was seen connected to the account and
  is no longer only visiting, every 30 s until it is online again. A bridge that took
  over for good is asked too, so a visit missed, or a restart in the middle of one, ends
  the same way. A session your browser took with no bridge below connecting is left. An
  account let go no longer says online on the beat, or a visit would never be seen to end.
  `TestTheHighestBridgeEndsWithTheOneSession` walks visits, refused takebacks, restarts
  and a cut link over two real `Standby`s. Not run against Google: whether it hands the
  session over on `SetActiveSession` right after a visit is still to be seen live.

## Left as is

- Lowest-latency selection and sending through two bridges at once (decided against).
- A relay for bridges behind NAT: Tailscale, documented in remote.md.
- Clients that do not run kith-proxy (another OS, or it not answering) dial their first
  bridge as today and do not fail over.
