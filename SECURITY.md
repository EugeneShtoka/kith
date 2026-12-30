# Security Policy

## Reporting a vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

Report privately via GitHub's
[Private vulnerability reporting](https://github.com/EugeneShtoka/kith/security/advisories/new)
(the **Security → Report a vulnerability** button on the repository). This keeps
the report confidential until a fix is available.

Please include, as far as you can:

- the affected version (`kith --version`),
- a description of the issue and its impact,
- steps to reproduce or a proof of concept,
- any suggested remediation.

You can expect an initial acknowledgement within a few days. Once a fix is
released, we're happy to credit reporters who wish to be named.

## Scope and things to keep in mind

kith is a local, single-user chat client for Matrix, WhatsApp, Telegram and Slack.
Because it holds every account's credentials and end-to-end-encryption key material, a few areas are especially
security-relevant — please flag anything in these areas:

- **Access token & credentials at rest.** The client stores a Matrix access
  token (and device ID) in the OS keyring, or in a `0600` file only when
  `allow_token_file` is set. A Telegram session and a Slack token and cookie are
  kept in the keyring too. A WhatsApp link — its device keys and Signal sessions —
  is a `0600` SQLite file in the data directory that only the daemon opens: whoever
  has it reads and sends as that account. Report any path that leaks any of these,
  logs them, or writes them with overly-permissive file modes.
- **E2EE key material.** The Olm/Megolm crypto store (device keys, session keys,
  cross-signing keys) and the keyring-held pickle key that encrypts it are
  sensitive. Report anything that could exfiltrate them, weaken verification, or
  cause the client to send to unverified/unexpected devices when it shouldn't.
- **The daemon socket.** `kithd` serves every client on its machine over a unix
  socket under `$XDG_RUNTIME_DIR`, and its `0600` permissions are the authorization
  there. Report any way another local user could reach it, or any request that
  reaches beyond the account the daemon serves.
- **A listening kithd** (`[remote] listen`): see [below](#a-listening-kithd). Report
  any way to be served without a paired key, to stay connected or reconnect after
  being unpaired, to pair without the confirmation on a trusted device, or to exhaust
  the listener from one address.
- **Assistant and model features.** `kith-mcp` lets an assistant read the cache and
  send or draft messages, within the rooms `[agent.read]` and `[agent.write]` allow; the
  optional model features send message context to a configured endpoint, within the
  rooms `[assist]` allows. Report anything that sends or reveals more than that
  configuration permits.
- **Server trust & TLS.** Report any case where the client would talk to a
  homeserver, or any network's servers, over an unvalidated TLS connection, or follow a redirect/`.well-known`
  discovery to an unexpected host without the user's intent.
- **Untrusted event content.** Message bodies, room names, and member display
  names are attacker-controllable. Report any rendering path where such content
  could inject terminal escape sequences, corrupt the display, or trigger
  unintended behavior.
- **Secrets in logs.** Report any case where tokens, keys, or decrypted message
  content end up on stderr or in the daemon's journal
  (`journalctl --user -u kithd.service`).
- **The desktop window** (`kith-desktop`): see [below](#the-desktop-window). Report
  any way content from a message, a name or a picture runs script in the window,
  navigates it, or reaches a call, a file or a stream the window's allowlist does not
  name; and any way to reach `kith-relay`'s socket from another user.

## A listening kithd

`[remote] listen` lets clients on other machines reach kithd over the network. The
threat model:

- **Off by default.** With `listen` empty, kithd opens no network port; the socket is
  all there is. It listens only on the addresses written, and refuses a bare `:port`,
  so every interface (`0.0.0.0`, `[::]`) is only ever taken when written out.
- **Pinned mutual TLS.** TLS 1.3 only. Each side presents a self-signed certificate
  for its device key (ECDSA P-256); the device ID is the SHA-256 of the key's
  SubjectPublicKeyInfo. kithd requires a client certificate and admits it only if
  its key's ID is in the device list (kept as ops signed by kithd's device key in
  `mesh-<instance>.db`, written out as `devices-<instance>.toml`, both in the data
  directory), checked in the handshake, before any call is read. No CA is involved;
  certificates are reissued at will, keys are what is pinned. Session tickets are
  off, so no session outlives an unpairing; the check runs on every handshake.
- **Paired = full authority.** A paired device may do everything the socket allows:
  read and send on every account, edit the config, pair and unpair devices. There
  are no per-device roles. Unpairing closes that device's live connections at once,
  and its next handshake is refused. Pairing is on an already-trusted device (the
  socket, or a paired device): by pasting an ID, or by QR code (below).
- **Pairing by QR code.** `kith pair` asks kithd for a token: 128 random bits, good
  for one pairing, for ten minutes, and only while the `kith pair` that asked waits.
  The QR code (or `kith://pair` URI) carries it with kithd's addresses and device ID,
  so the new device pins kithd's key from its very first connection: there is no
  trust on first use for an attacker in the middle to take. While a token is live,
  kithd completes the handshake with an unpaired key, but serves that connection
  only `Pair`; every other call is refused, and the connection is cut once no pairing
  is open. Tokens are compared in constant time; one device may answer a token, and
  any other is refused.
- **The confirmation digits.** The device that answers is held, not paired, until a
  person confirms it on the trusted device. Both screens show six digits derived from
  kithd's ID, the new device's ID and the token (SHA-256), so a QR code photographed
  or a URI copied, and used first by someone else, shows digits that do not match the
  person's own device: refused, it is never paired. A refusal, the ten minutes passing,
  or either side going away spends the token, drops the waiting key and cuts its
  connection. The digits guard the confirmation, not the token: whoever confirms
  without comparing them pairs whoever answered.
- **Bridges syncing (the mesh).** A kithd paired as a bridge (`kith join --bridge`) is
  in the device list like any device, with the bridge role and its public key. The sync
  call is served over `[remote] listen` only, and only to a connection whose key the
  list has as a bridge: the socket, a device's key, an unpaired key and a key let in to
  answer a pairing are refused before a frame is read. Every change in the mesh store
  is signed by the bridge that made it (ECDSA P-256 over one canonical encoding) and
  checked by every bridge it reaches, relayed or not: a change to the device list counts
  only if its signer was a bridge of the list as of what that change had seen, so a
  bridge joining checks the list back to its first entry rather than take the sender's
  word, and no bridge can write as another. Unpairing a bridge is unpairing a device: its
  connections are cut and its key is refused by every bridge that holds the removal; a
  change it signed before it saw its removal still counts everywhere, and nothing it
  writes after does. A bridge found signing two different changes under one number is
  removed by the bridge that finds it. Paired = full authority holds between bridges
  too: a bridge may pair and unpair anything, on every bridge. A peer whose clock is
  more than 60 seconds off is refused, and a change dated further ahead waits.
- **Before TLS.** Each remote address (an IPv6 /64 counting as one) gets a burst of
  10 handshakes, then one per two seconds; at most 32 handshakes run at once; a
  handshake, and each request's headers, must arrive within 10 seconds. A throttled
  connection is closed before a byte of TLS.
- **What an attacker on the network sees.** An open port that speaks TLS 1.3 and asks
  for a client certificate; kithd's certificate, which carries its device ID (public:
  it names a key, it grants nothing) and no account names. Without a paired key,
  nothing past the handshake. A refused handshake is logged at debug level only.
- **The client side.** A machine that joined a bridge dials only the addresses its
  `[[bridge]]` entry names and takes the connection only if the peer's key has the
  pinned ID, checked in the handshake (`VerifyConnection`, run on resumed sessions
  too); an address answering with any other key is passed over, never trusted. It
  presents its own `client-device` key. kithd's config travels to it over that
  connection, as everything else a paired device may read does. Idle connections are
  pinged (HTTP/2 PING) and dropped when unanswered, so a connection a network change
  left behind is not kept.
- **Links stay on their device.** `kith --open` hands a link through kithd to a
  window on the same device only, by the device each connection authenticated as, not
  by anything a client says of itself; the socket counts as kithd's own machine.
- **Key storage.** Device keys live in the OS keyring (account
  `<instance>|device` for kithd, `<instance>|client-device` for a client machine),
  or, only with `allow_token_file` and no keyring, in a `0600` file in the state
  directory. A corrupt key is reported, never silently replaced: a new key is a new
  device that every peer must pair again. kithd's key can be written out as a recovery
  key ([docs/remote.md](docs/remote.md#kithds-recovery-key)): only by `kith devices recovery-key` on kithd's own machine,
  reading the keyring there; no RPC carries it, over the socket or the network. A
  backup holds no device key. A rotation (`kith devices rotate`) is signed by the old
  key and the new one, and refused anywhere without both; a rotated bridge keeps its
  old key (`<instance>|device-rotated`) and answers with it, for 30 days, only a client
  whose TLS server name names that key's ID. A removal concurrent with a rotation takes
  the new key too. The device list holds no secrets, but it
  is the authorization: it is written `0600`, atomically, and a list that does not
  read keeps kithd from listening at all.

## A mailbox

`kith-mailbox` is a store the bridges of a mesh leave their changes with, for bridges
that are never on at the same time ([docs/remote.md](docs/remote.md#a-mailbox-for-bridges-that-never-meet)).
It is built on the assumption that whoever runs it reads nothing it holds.

- **Sealed.** Every change is sealed by the bridge that wrote it (AES-256-GCM, padded
  to a multiple of 4 KiB) under a content key wrapped for each member bridge's
  sealing key (HPKE, X25519); snapshots are sealed likewise, in boxes of at most 1 MiB,
  and signed by the bridge that made them. The mailbox holds no key that opens any of
  it, and cannot write a change, alter one, move one to another bridge or number, or
  splice two snapshots: each is refused by every bridge.
- **What it sees.** The device IDs of the bridges and the sealing keys in the epoch
  records it passes on; each bridge's IP address and when it connects; how many
  changes each bridge writes, when, and their padded sizes (which shows when someone
  uses kith, not what they read); epochs and revocations, which show that a bridge was
  removed, and when; snapshot sizes. Not keys, values, room IDs, names, drafts, config,
  tags or people. A bridge tells it how far it holds each bridge's changes as numbers
  only, never a hash of what one says.
- **What it can do.** Withhold or lose what it holds, or serve an old copy: an
  availability failure, which the bridges' own copies outlive. A bridge sees its own
  changes go missing (it says so in its log); another's, only by meeting that bridge
  directly or through a second mailbox. Two mailboxes are the answer to one that fails.
- **Admission.** Pinned mutual TLS 1.3 as for a listening kithd: a key is let in only
  once paired by hand at the mailbox (`kith-mailbox pair`, six digits confirmed on both
  sides), or named a bridge by one already admitted. A bridge removed from the mesh is
  revoked at each mailbox the others tell, its sessions cut, and the snapshots it made
  dropped; a key revoked is admitted again only by pairing it again. A mailbox never
  told still lets it in: it can read only what was sealed before the epoch its
  removal began, and what it writes is refused by every bridge.
- **Its store.** `mailbox.db` in its folder, encrypted under a key derived from its own
  device key (`key.pem`, `0600`); neither holds anything of the mesh's but what is
  above.
- **The recovery key** (`kith mesh recovery-key`): 32 random bytes, shown once and kept
  by no part of kith; an X25519 key derived from them is wrapped for in every epoch, so
  whoever holds it opens everything any mailbox holds of the mesh, past and future.
  Only its public half is in the mesh. It is a random key, not a passphrase: whoever
  runs the mailbox cannot try guesses at it offline. It is shown and used over kithd's
  socket only, never over `[remote] listen`. Recovering checks what it opens as any
  bridge checks a peer's: a snapshot counts only if its maker, a bridge, signed it.

## The desktop window

The desktop window ([docs/desktop.md](docs/desktop.md)) draws what other people wrote,
in Electron. Its renderer, the page, is treated as the part an attacker reaches first,
and holds the least:

- **The renderer is sandboxed.** `sandbox`, `contextIsolation` and no
  `nodeIntegration`, set explicitly although they are Electron's defaults. It has no
  Node, no file system and no network: the page is served from `app://kith`, not
  `file://`, under the policy `default-src 'none'; script-src 'self'; style-src 'self';
  img-src 'self' blob: kith-media:; media-src kith-media:; connect-src 'none'`. Every
  browser permission (camera, notifications, clipboard reads) is refused.
- **No HTML, ever.** Message bodies arrive from kithd already parsed and sanitized
  into text and spans; the page builds React elements from them, and a lint rule bans
  `dangerouslySetInnerHTML`, `innerHTML`, `outerHTML` and `insertAdjacentHTML`. Names
  are text.
- **No remote pictures.** A picture is `kith-media://<room>/<event>`, which main
  answers from kithd (`LoadImage`), so drawing one never fetches a URL a sender chose.
- **The window does not leave its page.** Navigation is refused and every
  `window.open` denied. Links show their target and open nothing yet.
- **The preload is the whole reach.** The page may call kithd's RPCs by name, in
  protobuf binary, and main serves only the names on an allowlist of what reading
  and writing messages needs, with the settings page, logging accounts in and out, and
  pairing. Calls beyond that (config edits, key export, pairing by a pasted ID) are left
  off until a feature needs one and its review adds it. A login's calls reach only a login the window
  began itself, as its current step allows (one answer at a time, its new account
  written once, through the relay); a login the window stops leading (it reloads or
  closes) is ended in kithd; and sign-out reaches only an account whose own space is
  on the profile's rail. What is typed into a login is not logged. Main checks
  that each request comes from the window's own `app://kith` frame, decodes it against
  the method's schema, and refuses anything else. Files go through main too: a file
  is read where the system's dialog, a drop or a paste put it, and the page holds only
  a token for it; an attachment is saved where the person picks in a save dialog.
  A queued message is canceled or retried only by an ID kithd showed the window, or
  queued for it, in the profile it runs in.
- **A sign-in window is apart from both.** A login's step may name a web page to read its
  answer from (Google Messages: Google's sign-in). Main opens the page `kithd` named, never
  one the page asks for, in a window with no preload, a session of its own held in memory
  alone, https navigation only, no permissions, downloads or further windows, and the
  site's name as its title. Main hands the answer (cookies that sign in to the account)
  to `kithd`; the page is told only that the step was answered. The session is cleared as
  the login ends.
- **Pairing is asked again by main.** A paired device has full authority over the
  bridge, and joining a bridge points this machine at another kithd, so the page can
  only ask for either: main shows the person a dialog of its own, parented to the
  window and drawn from what main read, not from the page's words, and only their
  answer there sends the call. **Confirming a pairing** reaches kithd only for a
  pairing the window opened (`StartPairing`, never opened again once it ends) in the
  window's current load and profile, still open, with the one device that answered it
  (a second, different answer for the token leaves nothing to confirm), once; the
  dialog shows that device's name, ID and digits, and a no there refuses it. A window
  that reloads, closes or leaves its profile ends its pairing in kithd. **Unpairing**
  reaches kithd only for a device the window's last `Devices` answer listed, in its
  load and profile, one at a time; the dialog names it, and says so when it is the
  device this window runs on (main asks the relay, `ThisDevice`; the page is never told
  which one that is), or that main could not tell. **Joining a bridge** goes through
  the relay (`JoinBridge`), which only main opens, after its dialog showed the bridge's
  addresses and ID as the relay read them in the URI (`Invite`); the relay does what
  `kith join` does with this machine's device key and writes `device.toml` only once
  the trusted device confirmed, and the page never writes `device.toml` itself. One
  join runs at a time, and a reload cuts it. `AddDevice` (pairing by a pasted ID, with
  no digits to compare) is not on the page's list.
- **The window reaches its profile's rooms only.** Main names the window's profile on
  every call (the page cannot), and kithd answers a call that names a room, a space or a
  message only when that profile holds it, as its rail does: a room or an invitation on
  the rail, a space the rail reaches, a message the cache holds in such rooms alone (one
  it holds nowhere is looked for in the room named, where alone the network answers
  it), a queued message in a room its queue lists. A room kithd does not hold is
  refused, but for joining: an address kithd holds nothing of (a public room, an alias)
  is no profile's yet. What each call names is read off its request, field by field,
  before any handler runs, and a field kithd has not classified refuses the call. The
  streams of every room (messages, reactions, typing) carry only the profile's rooms',
  and lists, counts and search are narrowed to them. Not narrowed yet: the word and
  emoji rankings asked for everywhere (`global`) draw on every room's. A client that
  names no profile (the terminal client run without one, the CLI, `kith-mcp`) is not
  limited by this: on the socket, a profile is a view a client chooses, not a boundary.
- **Filing a room never hands the page the config.** The page files a room into tags
  and spaces with two calls, `FilingPlaces` and `FileRoom`, and has neither
  `GetConfig` nor `UpdateConfig`: kithd writes the tags into `config.toml` itself, on
  the file as it is when it writes, so a page can change no other key. kithd refuses a
  room, tag or space that the profile main names does not hold, before anything is
  written or asked of a network, and makes the calls a filing needs (`AddToSpace`,
  `RemoveFromSpace`, `SetRoomArchived`, `MarkTag`) itself; none of those is on the
  page's list.
- **The page sets the bridge's settings one at a time, from kithd's list.** It has two
  calls, `ConfigSettings` and `SetConfigSetting`, and never the config's text: kithd
  lists the settings the page may set and sets one, by its TOML path, over the file
  at the revision the page read, checked as `UpdateConfig` checks a config. What may be
  set is a list in kithd (`internal/daemon/configsettings.go`), every other property
  refused whatever the page sends, and a test holds every property of the bridge's file
  to that list or to an exclusion with its reason. Excluded: anything naming a program,
  a folder, an address or a port, the networks' sections, `allow_token_file`, `[log]`,
  `[backup]`, the whole of `[assist]` (where a conversation is sent, with which key, from
  which rooms and how much of it) and `[agent]` (what an assistant may read and write),
  the clipboard's auto-copy of one-time codes, and the lists of places (a profile's page
  would be shown, and could drop, another profile's rooms). `ConfigChanged` reaches the
  page with the config's text taken out by main: the page learns that the config
  changed, and its revision.
- **The page reaches the phonebook only through kithd.** It reads and writes cards with
  four calls (`People`, `PersonCard`, `SetPersonField`, `PersonKeys`) and names a
  person by an ID, a card by the name kithd listed it under, or a DM; kithd looks a
  card up among the folder's own, so nothing the page sends becomes a path, and no
  answer names the folder or a file in it (a failure of the folder is in kithd's log).
  A new card's file name is made of the name the page gives with every separator,
  control and direction character taken out, and is never written over another file.
  A write is one key over the card as the page read it. The people a profile's
  `people.exclude` hides are neither listed, read nor written from that profile.
- **Your own commands run on this machine, named only.** `kith-relay`, not the page,
  runs the commands of the device's commands folder (the terminal client runs the same
  ones). The page names a command, a room and a message, and nothing else: the relay
  refuses a name that is not one executable file in that folder (no `/`, no `..`), a
  room outside the window's profile (main names the profile, the page cannot), and a
  room outside the command's `in` places. The program is given only what the relay
  looks up itself from kithd (the message, its link, the room's history) and its
  declared secrets from the keyring: no argument, text, path or variable of the page's,
  and no secret ever reaches the page. Output marked `send` is sent by the relay into
  the room it ran in, and `clipboard` is copied by main; the rest comes back to the
  page as text. One runs at a time, `[commands] timeout` bounds it, and it is killed
  when the window reloads, closes or the relay exits.
- **kith-relay.** The window reaches kithd only through `kith-relay`, a Go child
  process bundled with it. It listens on a socket in a new `0700` directory under
  `$XDG_RUNTIME_DIR/kith`, so only the same user can reach it, and exits when the
  window's end of its stdin closes, so it never outlives the window. On a machine that
  joined a bridge it holds the device key and pins the bridge's
  ([above](#a-listening-kithd)); the window's code never sees the key.
- **Fuses.** The packaged Electron binary has `RunAsNode`, `NODE_OPTIONS` and
  `--inspect` turned off, and loads its code only from its ASAR. The fuse that checks
  the ASAR against a hash embedded in the binary is on, but Electron enforces it on
  macOS and Windows only. On Linux the app's integrity is its files': the deb and rpm
  install them owned by root and writable by no one else, and the zip unpacks as the
  user who owns it.
- **What a release checks.** `scripts/desktop-package-check.sh` unpacks each deb, rpm
  and zip the release makes and refuses it unless its `kith-relay` is, byte for byte,
  the one GoReleaser built from the tag (and which says it was built from the tag's
  commit), the fuses read as above, the app is its ASAR alone, and no file in it is
  writable by group or others. The desktop's checksums are signed keyless, as kith's
  are, and each package has a build attestation. There is no auto-update: the window
  never calls home.

## Supported versions

This is a pre-1.0 project; only the latest release is supported. Please upgrade
to the newest release before reporting an issue.
