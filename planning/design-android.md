# Design: the Android client, phase one (step 1d)

Status: drafted 2026-11-25, decided 2026-12-18 ([Decisions](#decisions)): the app is
kith's Go client and a Gio window inside a thin Kotlin shell. Built: the `buf breaking`
check (#642); the `NotificationStream` backlog is in review (#673). It narrows design-clients.md's Phase 5 to a first phase and leaves its Phase 6 (a bridge on
the phone) for later. It changes nothing in [design-clients.md](design-clients.md),
[design-desktop-cache.md](design-desktop-cache.md) or
[design-failover.md](design-failover.md); the steps below follow them.

## Goal

An Android app that reads and writes through a kithd running somewhere else (the
elitedesk, a VPS, a laptop in the mesh), paired with it the way `kith join` pairs a
laptop ([docs/remote.md](../docs/remote.md)). Every network stays logged in on that
kithd; the phone holds no network session, only its own device key and a copy of what
the bridge answered.

Not goals in phase one:

- **A bridge on the phone** (design-clients.md Phase 6): no kithd on the phone, no
  linked-device slot spent on the phone. The spikes in the roadmap row (WhatsApp, Signal
  and Google Messages linked beside their official apps on one phone) answer only
  whether that bridge can work, so they move to phase two.
- **Logging in to a network from the phone.** Accounts are added on the bridge, from the
  terminal or the desktop window. Matrix single sign-on from a remote client is a
  phase-two item: its callback lands on the bridge's machine, not on the phone.
- **Writing offline** (design-clients.md, Mobile: no offline writes). A send needs a live
  connection; without one it fails where the user sees it.
- **Settings, pairing other devices, the mesh, verification, filing.** The phone reads,
  sends and is notified; everything else stays on the desktop and the terminal until
  someone asks for it on the phone.

## What the wire already gives

Nothing on kithd's side has to change for the phone to connect. It is one more device:

- **The device key is ECDSA P-256** (`internal/devicekey`), its ID the SHA-256 of the
  public key's SubjectPublicKeyInfo. Android Keystore makes and holds P-256 keys that
  never leave it, and signs with them.
- **TLS 1.3 with the key pinned, not a certificate.** The app is Go, so it dials as
  every other client does (`setup.JoinedBridge`, `daemon.Remote`): Go's own TLS, the
  bridge's ID as the server name, its key checked against the ID it paired with. Only
  the signature comes from Keystore: a `crypto.Signer` whose `Sign` asks the shell.
- **Pairing by QR**: `kith pair` (or Settings → Devices → Pair a device) shows a
  `kith://pair?…` QR; the app scans it and joins as `kith join` does
  (`internal/pairing`, `Pair`, the six digits).
- **Profiles**: the app names one with the `Kith-Profile` header, and kithd refuses
  anything outside it (`internal/daemon/named.go`). A phone is a profile like a laptop.

So phase one is the app, plus three things on kithd's side: the `buf breaking` check
(the wire now has a client that is not built from the same commit), the push sink, and a
backlog for `NotificationStream` ([Notifications](#notifications)).

## The app

Two parts in one APK, under `android/` in this repo:

- **Go: the client and the window.** `gogio -buildmode archive` builds an AAR of a Go
  main: kith-gio's screens laid out for a phone (one pane at a time, touch, the soft
  keyboard), over the code every other client uses: `daemon.Remote`, `internal/pairing`,
  and kith-proxy's store and failover (`internal/clientstore`, #632; #670) run in the
  app's own process instead of as a proxy. The desktop and the phone share one window
  codebase, as #666 began.
- **Kotlin: only what Android asks for in Java.** An activity that hosts the Gio view;
  the device key in Keystore (P-256, non-exportable, in StrongBox when the phone has
  one), signing for Go over JNI (`app.JavaVM`, `app.AppContext`); the UnifiedPush
  receiver; the foreground service; posting notifications. Each crosses to Go through a
  few exported functions, not the wire.

Around them:

- **No recovery key.** A lost phone is removed on the bridge (`kith devices remove`) and
  the next one paired, as remote.md says for any device.
- **The cache** is `internal/clientstore` in the app's private files. Its sealing key is
  kept beside it in those files, with backups off (`allowBackup="false"`): Android's
  sandbox and file-based encryption are what protect it ([Decisions](#decisions), 2).
- **Sending only when connected**: the composer's send is off while no bridge answers.
- **Failing over** across the bridges it joined, by #670's rules, once the proxy's
  logic is a package the app links.
- **`minSdk`** is what Gio and UnifiedPush need; Go's TLS needs nothing of Android.

## Notifications

- **While the app is open**, it holds `NotificationStream` on its connection and posts
  what arrives, as kith-notify does on a desktop.
- **While it is closed**, a UnifiedPush wake (design-clients.md, Push notifications,
  decided 2026-10-28 and 2026-11-18): the app registers with the phone's distributor,
  hands the bridge the endpoint URL and its RFC 8291 keys for its profile, and kithd's
  push sink in `internal/notify` POSTs an encrypted, empty wake to it for every
  notification that profile would show. The app wakes, connects for a moment as a
  foreground service, pulls the notifications it missed and posts them.
- **No distributor on the phone**: the app offers to hold the connection open as a
  foreground service instead, with its persistent notification.

Two changes on kithd's side:

- **A call registering (and dropping) a device's endpoint for a profile**, kept on the
  bridge beside the device's pairing. The endpoint is a secret and never logged.
- **A backlog.** `NotificationStream` sends only what is decided while it is open
  (`NotificationStreamRequest` is empty), so a woken app would find nothing. It gains a
  `since`: kithd keeps each profile's notifications of the last day and replays those
  after it, then streams on. Working them out on the phone from unread counts instead
  would skip kithd's notification rules and quiet hours.

## Steps

A try-out comes first ([docs/android.md](../docs/android.md)): kith-gio built for Android
as it is, with a join screen that takes a `kith://pair` link (opened through the
`kith` scheme or pasted) and dials the bridge as kith-notify does. Its device key is a
file; under 600 dp wide the window shows one pane at a time, its room rows with
previews. The steps below replace the file key and grow the layout.

Each its own PR, with a failure review where CONTRIBUTING.md asks for one (the push sink
and the cache do).

1. ~~**`buf breaking`**~~ against the base in CI's proto job (#642).
2. **The frame**: `android/` with Gradle and the Kotlin shell, a Go main built by
   `gogio` into an AAR, the device key in Keystore and a Go `crypto.Signer` over it whose
   ID matches what `internal/devicekey` computes for the same public key; a CI job that
   builds the APK and runs the shell's and the Go main's tests. Built: the Gradle shell,
   the AAR and the CI job (`make android-check`); the shell hosts Gio's own `GioActivity`,
   which alone takes the links the app is opened with. The Keystore key: the shell's
   `DeviceKey` (P-256, `DIGEST_NONE`, StrongBox when it signs so) and a Go `crypto.Signer`
   over JNI; a phone paired with a file key before keeps it.
3. **Join**: scan or paste a `kith://pair` URI, the six digits, the bridge kept;
   choosing a profile.
4. ~~**The proxy as a package**~~: kith-proxy's routing, held answers and failover move from
   `cmd/kith-proxy` into `internal/proxy`, which kith-proxy and the app both run. The app
   starts it before the window attaches, its socket in the app's own files, sealed with a
   key in a file beside the store (decision 2), and the window reaches it as a desktop's
   clients reach kith-proxy.
5. **Read**: kith-gio's rail, rooms and timeline in a phone layout; marking read.
6. **Send**: the composer, text and replies, only when connected.
7. **Notifications while open**, then ~~**the backlog**~~ (`since_unix_ms`), then **the
   push sink and UnifiedPush** (the call registering an endpoint, `internal/notify`'s
   sink, the shell's receiver), then ~~the foreground-service fallback~~ (built first:
   `runInBackground`, whenever Notifications is on).

Phase two, not planned yet: the spikes, then a bridge on the phone (Phase 6), Matrix
single sign-on from a remote client, settings on the phone.

## Decisions

Asked on the board 2026-12-18 (task roadmap-kith-android), after #641 merged with them
open:

- **Stack: Go and Gio in a thin Kotlin shell**, not an all-Kotlin app. Since #641,
  Gio became the desktop's next window (#666) and kith-proxy gained its store and
  failover in Go (#632, #670); a Kotlin app would write pairing, the pinned dial, the
  cache and failover a second time. The cost: Gio's text input and accessibility on
  Android are less native than Compose's.
- **#641's four, as recommended**: the app in `android/` in this repo; the cache
  protected by the sandbox, no SQLCipher; push in phase one; built in CI and here (a JDK
  17 and the Android SDK and NDK in `~/.local/opt` on the elitedesk).
