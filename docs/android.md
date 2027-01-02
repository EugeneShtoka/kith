# Trying kith on Android

| The room list | A room |
| --- | --- |
| ![The room list: each room's newest message, unread counts, and the places along the bottom](images/android-rooms.png) | ![A group chat open: replies, reactions and a right-to-left message](images/android-room.png) |

*Every chat and name here is made up.*

An early build of the Gio window (`kith-gio`) runs on an Android phone as a client of a
kithd on another machine, joined the way `kith join` joins a laptop
([remote.md](remote.md)). It is a try-out, not the Android app
([planning/design-android.md](../planning/design-android.md)):

- **One pane at a time**: the room list, under the place's name with the places along
  the bottom, or the open room, which back leaves. No new chat yet.
- **The magnifier on the list's bar** opens Go to: rooms, places and people, everywhere or
  in the place shown (tap the word at the field's end to change it).
- **The ⋮ on the list's bar** has message search (everywhere or in the place shown),
  People and Settings, one column wide. Settings has the profile (with more than one) and
  everything the desktop window's page has but Import a chat, which does not use the
  phone's file picker yet. Back closes each of them; it is also the way back through
  rooms, which the desktop's ← → walk.
- **Hold a message** for half a second for what the keys do to it: reply, react, copy its
  text or a link, open a link, vote, view, play or save its file, open or start a thread,
  its edit history, and on your own, edit and delete. **Hold a room's row** to select
  it, mark it read or unread, name it, file it into a space or tag, or open the person's
  card in a direct chat; **hold a place** along the bottom to select it, mark it read or set how
  names show there (**Names here**, on a room's sheet too).
- **Select** turns on checkboxes: tap more rooms (or places), then **⋮** acts on them
  all. Rooms: mark read, mark unread, mute, unmute, archive (into their network's
  archive tag, `[telegram.archive] tag` and the like, else Archived) and leave. Places:
  mark read, hide, mute and unmute (the place's own rule, which its rooms follow), mute
  and unmute all rooms (a rule for each room), and leave (spaces you joined; their rooms
  stay). Each action shows **Undo** for 3 seconds (`[gui.notices] undo`); leaving waits
  until the bar goes, so its Undo leaves nothing. Back, or ✕, ends the selection. On the
  desktop window, holding a room or a place selects it straight away.
- **Attach** opens Android's document picker; the file chosen is sent under its own name.
  Pasting a copied file or image, and sharing into kith from another app, are not there yet.
- **Notifications**, once **Notifications** is on in Settings (device.toml's
  `notifications.enabled`, off until then, as on a desktop): each room with something
  unread has one Android notification, its newest message, and a tap opens the app. A new
  message sounds as what kithd would show this profile; what was unread already is posted
  silently. It goes once the room is read, on any device; one you swipe away comes back with
  the room's next message. The number on the app's icon is the unread messages those rooms
  hold, on a launcher that shows a number (Android's own shows a dot).
  Which messages notify is the bridge's rules, as everywhere: a muted room has none. How
  each sounds is Android's: a notice posts on the channel of its most specific rule with a `name`, else
  on "Messages", and a silent one on "Quiet messages"; **Sound and vibration per rule** in
  Settings opens Android's settings for them, where each channel has its own sound,
  vibration and pop-up. Turning Notifications on asks Android for the permission.
- **While Notifications is on the app keeps running** after you leave it or swipe it away,
  and Android shows "Connected for notifications" for as long, as it asks of every app that
  stays connected. That notice is on a channel of its own, "Running in the background", which
  the icon's number leaves out and Android's settings can hide. What came while the phone
  had no connection is posted once it has one, up to a day back. After a reboot, a Force stop, or
  Android ending the app for memory, nothing arrives until you open it again.
- **What the phone read before opens at once, and offline**: the app keeps its own store
  of the bridge's answers, as kith-proxy does on a desktop. It starts from that store,
  saying "Connecting to kithd…", then "Offline: showing what this device held at …" once
  no bridge has answered for 10 seconds, and moves to the bridge's live answers once one
  does. Sending still needs the bridge.
- **The device key is in Android Keystore** (in StrongBox where the phone has one) and
  never leaves it. A phone that paired with an earlier build keeps the file key it paired
  with, in the app's private storage, until its data is cleared and it pairs again.
- **Emoji are drawn from a font the app carries** (Noto Color Emoji, Emoji 15.0): Android
  15's own draws as blank space in the window. Emoji newer than 15.0 are still blank, and
  the font is most of the APK's size.
- **Voice notes and videos play in Android's own player, in their own message.**
  A video shows its network's thumbnail with ▶ over it (WhatsApp, Telegram), which
  plays it; the picture follows the message as the list scrolls and hides while it is not
  wholly shown (a thread's video plays in a dock over the timeline). Opening another room
  stops what plays. The
  bar has play/pause, stop, a ball that shows where it is and drags to seek, a speaker
  that mutes, a volume slider where the bar is wide enough, the speed, which each tap
  steps through 0.75×, 1×, 1.25×, 1.5× and 2×, for a recording how far it is, and for a
  video fullscreen, which turns the phone the way the video is. Skip is
  [keys.player], so only from a keyboard attached to the phone.

## Build it

On a machine with a JDK 17 and the Android SDK with an NDK:

```sh
export JAVA_HOME=~/.local/opt/jdk-17 ANDROID_HOME=~/.local/opt/android-sdk
make apk                 # kith.apk, for arm64 phones
make apk APK_ARCH=amd64  # for an x86_64 emulator instead
```

`gogio` builds the window and kith's Go client into `android/app/libs/kith.aar`, and the
Gradle project in `android/` packages it with the app's manifest and the launcher icon
(`cmd/kith-gio/appicon.png`). The Gradle wrapper fetches Gradle and the Android Gradle
plugin on the first build.

The first build makes a signing key in `~/.local/share/kith-android/debug.keystore`;
later builds sign with it, so installing one updates the app in place, an APK `gogio`
built before the Gradle shell included.

Each merge to main also builds the APK in CI and keeps it as that run's `kith-apk`
artifact for 90 days. The newest from a run whose every check passed:

```sh
gh run download -n kith-apk \
  "$(gh run list -w ci.yml -b main -e push -s success -L1 --json databaseId -q '.[0].databaseId')"
```

CI signs it with the keystore in the repository's `ANDROID_SIGNKEY` secret, so it updates an
app installed from a local build signed with that key:
`gh secret set ANDROID_SIGNKEY < <(base64 -w0 ~/.local/share/kith-android/debug.keystore)`.
Without the secret, CI still builds the app but keeps no APK.

With the `APK_MAIL_USER` and `APK_MAIL_PASSWORD` secrets (an SMTP login; for Gmail, the
address and an app password), CI mails the APK's direct link once every check of the merge
passed, to `APK_MAIL_TO` or else to that address. `APK_MAIL_SMTP` names another server than
`smtps://smtp.gmail.com:465`.

## Install it

With USB debugging on and the phone plugged in, `adb install -r kith.apk`. Or copy
`kith.apk` to the phone and open it, allowing installs from that app when Android asks.

## Join a bridge

The phone must reach an address the bridge listens on (`[remote] listen`): the same
LAN, or Tailscale on the phone for a tailnet address.

1. On a machine the bridge trusts, run `kith pair`. It prints a QR code and a
   `kith join 'kith://pair?…'` line.
2. Open the `kith://pair?…` link on the phone: scan the QR with a scanner that opens
   links, or copy the link (without `kith join` and the quotes) to the phone and paste
   it into the app's field, then tap **Join**. Over adb:
   `adb shell am start -a android.intent.action.VIEW -d "'kith://pair?…'"`.
3. The app shows six digits. Check that `kith pair` shows the same, and answer `y`.

The app then opens the room list, in the config's first profile; a room is marked read
once you open it. `kith devices` lists the phone as `android`;
`kith devices remove android` unpairs it. Clearing the app's data makes it a new device.

## No notifications?

1. In kith, **⋮ → Settings → Notifications** is on.
2. "Connected for notifications" is in the notification shade. If not, open the app once;
   if it is still missing, look in Android's Settings → Apps → kith → Notifications:
   they must be allowed, and the channels "Messages" and "Running in the background" on.
3. The app shows no "Offline" line: the phone reaches the bridge (Tailscale is up).
4. The message is one the bridge's rules let through ([notifications.md](notifications.md)):
   a desktop running kith-notify in the same profile shows it too.
5. It arrives with the screen on but not after a while with it off: set Settings → Apps →
   kith → Battery to **Unrestricted** (some makers stop background apps regardless).

Over adb, `adb logcat -s org.kith.android` shows what the app logs about it.
