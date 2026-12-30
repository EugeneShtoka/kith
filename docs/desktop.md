# The desktop window

`kith-desktop` is a window for kith: the same daemon, profiles and rules as the
terminal client, drawn with pictures at full size, drag and drop, and a native file
picker. It is a client of `kithd`, as `kith` is, so everything the daemon keeps (the
accounts, the cache, the keys, the drafts) is the same in both, and you can use either.

This first release reads and writes messages:

- the rail and room list, with unread counts, and invites;
- the timeline, with replies, edits, reactions, polls, pictures, voice notes and videos
  (played in place, with seeking and speed), and files;
- the composer, with markdown, mentions, emoji, attachments and drafts, and
  [spelling and word completion](#spelling-and-completion), and
  [sending later and commands](#sending-later-and-commands);
- search, the Go to switcher, and threads beside the room;
- a message's history (`H`, or clicking "(edited)" or "Message deleted"): every
  version it had, who deleted it and why, and its attachment, the only place a deleted
  message's is shown, kept under `[display.deleted] keep`;
- a settings page for the settings it shares with the terminal client, this device's
  and every device's ([where settings live](#where-settings-live));
- [accounts](#accounts): logging a network account in, setting a new one up, and
  signing one out;
- [verifying this session](#verifying-this-session) against another of your own;
- [devices](#devices): pairing another device by QR code, unpairing one, and joining a
  bridge from here;
- [filing a room](#filing-a-room) into tags and spaces;
- [people and their cards](#people-and-their-cards): the phonebook.

What the settings page leaves out of the bridge's settings (programs, folders,
addresses, accounts, keys, the log, what an assistant may reach), the notification
rules, Places and the tag editor stay in the terminal client and the command line for
now. Links in messages show where they go, but the window does
not open them yet.

## Install

The desktop ships with every kith release, built from the same tag as `kithd`. Get the
files from the [releases page](https://github.com/EugeneShtoka/kith/releases):

| System | File |
| --- | --- |
| Debian, Ubuntu | `kith-desktop_<version>_amd64.deb` or `_arm64.deb` |
| Fedora, RHEL, openSUSE | `kith-desktop-<version>-1.x86_64.rpm` or `.arm64.rpm` |
| Any other Linux | `kith-desktop_<version>_linux_amd64.zip` or `_arm64.zip` |

The window needs a `kithd` to reach, so install kith itself too, from the same release
([getting started](getting-started.md#install)). The `.deb` recommends the `kith`
package, so `apt` installs both. The `.rpm` cannot say so, so install both files:

```sh
sudo apt install ./kith_*_amd64.deb ./kith-desktop_*_amd64.deb     # Debian, Ubuntu
sudo dnf install ./kith-*.x86_64.rpm ./kith-desktop-*.x86_64.rpm   # Fedora, RHEL
sudo zypper install ./kith-*.x86_64.rpm ./kith-desktop-*.x86_64.rpm # openSUSE
```

The packages install:

| Path | What |
| --- | --- |
| `/usr/lib/kith-desktop/` | The app: Electron, the window's code in `resources/app.asar`, and `resources/kith-relay` |
| `/usr/bin/kith-desktop` | A link to the app |
| `/usr/share/applications/kith-desktop.desktop` | The menu entry, named kith |

The zip holds the same app directory, `kith-linux-<arch>/`. Unpack it anywhere you own
and run `kith-linux-<arch>/kith-desktop`. On Ubuntu 24.04 and later the zip needs one
more step, under [Troubleshooting](#the-window-does-not-start-the-suid-sandbox-helper).

macOS and Windows are not built yet.

### Verify a download

The desktop's files have their own checksum file, signed as kith's `checksums.txt` is,
and each has a build attestation:

```sh
gh attestation verify kith-desktop_*_amd64.deb --repo EugeneShtoka/kith
cosign verify-blob kith-desktop_SHA256SUMS \
  --bundle kith-desktop_SHA256SUMS.sigstore.json \
  --certificate-identity-regexp '^https://github.com/EugeneShtoka/kith/\.github/workflows/release\.yml@refs/tags/v.*$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum --check --ignore-missing kith-desktop_SHA256SUMS
```

## First run

1. Set kith up as the [getting started](getting-started.md) guide says: log in to an
   account and run `kithd` (the systemd unit, or `kith` starts it).
2. Open **kith** from the application menu, or run `kith-desktop`.
3. Pick a [profile](configuration.md#profiles). The window reaches that profile's rooms
   alone. A profile has one window at a time: if a terminal client holds it, the window
   offers to take it over, and that client steps aside.

A second start brings the first window forward rather than opening another.
Closing the window ends it; there is no background process to quit.

Your drafts are written before the window switches profile or closes. One that kithd
does not take (it is down, or it refuses the write twice) stays in the window, which
says so, and comes back in its composer when you open the room again, in whichever
profile holds it. A reload keeps it the same way.

Notifications are not the window's: `kith-notify` shows them, as it does for the
terminal client, so a message never pops up twice. Clicking one opens its message in
the kith window kithd picks.

## The window

The window fills its height, and each part scrolls on its own:

- **Across the top**, the search bar, back and forward, **Go to** and **Settings**.
- **On the left**, the profile menu (when the config has more than one), the rail of
  places, and the room list beside it. A room with something unread is in bold with
  its count; a red count with an @ means something there names you. Each room shows its
  network's mark (WA, TG, SL, …) where the network is known. **Connection**, at the
  bottom, shows the cache's state and each account's. The place and the room you are
  on are marked bright in the list that has the focus, faded in the other, and faded
  in both while you are in the room.
- **Moving through the room list** shows each room you stop on, a moment after you
  stop: running down the list shows none on the way, and back and forward pass them
  by. Moving to another place on the rail does the same for the room its list starts on
  (the room open stays, where the place lists it), or shows none for a place with no
  rooms, so the timeline is never a room the list does not show. A room shown is read only once you go into it (`enter`, `l`, `right` or a click,
  which put you in its composer), unless `[display] read_delay` (or a
  `[[display.read_rule]]`'s `delay`) says how many seconds resting on it reads it, as
  in the terminal. In a tag marked `sticky` (Unread, say), the room you read stays
  listed until you move off it or leave the tag.
- **A room's threads** with unread replies are listed under it, newest first, each led
  by `[display.threads] marker` (`↳`) and named by its first message, as in the
  terminal. A thread you read keeps its row while it is open or the cursor is on it.
  After `max_in_room_list` of them (5; `[[display.threads.rule]]` sets it per room or
  place) one row counts the rest; rooms a silent tag holds list none, and so does
  `in_room_list = "never"` (`"all"` lists the unread ones here, for now). Going into a
  thread's row opens its room with the thread beside it, and reads the thread only:
  neither that nor resting on the row reads the room, until you go into the room
  itself. Clicking "+N more threads" (or `enter` on it) lists all of that room's
  threads, past the cap, until you leave the room. The small chevron beside a room
  with thread rows, or `rooms.fold_threads` (`za`) on the room's row or one of its
  threads' rows, folds them away, or back; the room's badge still counts them, and the
  fold is kept in device.toml (`[display.threads] folded`), so it outlives a restart and
  the terminal shares it.
- **In the middle**, the open room: its name, network and topic above, its messages,
  and the composer under them. Messages are split by day, and one sender's messages a
  few minutes apart are drawn as one group, with the time of each in the margin when
  you point at it. Pointing at a message shows its actions: react, reply, reply in a
  thread, and edit or delete your own. The composer's bar puts Markdown around what is
  selected (bold, italic, code, a link); it is there only while **Send Markdown
  rendered** is on.
- **On the right**, a thread, when one is open.

A **poll** shows its question and each answer with its votes and share, your own
answer marked. Press an answer to vote for it, or, where the poll takes several, tick
them and press **Vote**; **Take my vote back** takes it back, and an ended poll takes no
more votes. **Who voted** lists who chose each answer, as far as the network names them
(Telegram may name them only once you have voted). **Poll**, under the composer, asks
one in the open room: a question, two answers or more, and whether voters may choose
several. You vote wherever the terminal client's `P` does (Matrix, WhatsApp, Telegram
and Signal); asking a poll works in Matrix rooms, as the terminal's `/poll` does, and
elsewhere the window says the network cannot.

A room shows its picture (a person's, in a direct chat) in the room list and above
its timeline, and each message its sender's, where the network gives one (each
network's page says which). People
and rooms without a picture are drawn as their initials, each in a color of their own
that stays the same everywhere: a person in the color the terminal client gives them in that room,
until you pick one ([Theme](#theme)). Phone numbers are shown as the network gives them.
A person a message mentions is drawn in that color too, without the `@` the message
names them with (the message itself keeps it).

**👤** in a message's actions makes its sender's account **the same person as** others
on any network, as the terminal client's `a` does (`[[display.identity]]`): pick a
person or start a new one, give them a color of their own if you like, and choose their
picture. That is each account's own (and where one has none, another of theirs), one
account's picture for all of them, or **a picture of your own**, which kithd keeps in its
data dir for them.

What an act came to (a copy, a filing, a name, marking read) is a note under the top
bar, at one of three levels: a **message**, a **warning** (nothing was done, or only
part of it) and an **error** (it failed, in red). A message goes after 5 seconds and a
warning after 10; an error stays until you dismiss it with **×**, which takes any of
them down. `[gui.notices]` sets each level's seconds (`message`, `warning`, `error`;
`0` or `-1` keeps that level until dismissed), in config.toml for every device and in
device.toml, key by key over it, for this one.

The **☰** button at the left of the top bar folds the left column away in steps:
the first click hides the rail of places, the second the room list too (a search still
shows its results there), and the third brings both back. Its icon draws the columns,
places, rooms and the room, with a folded one hollow.

As the window narrows, the columns narrow with it. Under about 960 pixels the rail
folds away behind the **☰** button in the top bar, and a thread opens over the room
instead of beside it; under about 640 pixels the whole left column folds away too, and
picking a room or a place folds it again.

**Zoom** with ctrl+= and ctrl+-, and ctrl+0 to go back to 100%. **Text size** is on the
settings page, under **This window**. Both are kept by the window for the next start,
not in `device.toml`, so the terminal client is not affected.

The colors follow the system's light or dark setting, unless the [theme](#theme) says
otherwise.

### Keys

The window's keys are the terminal client's: it reads `[keys]` from this device's
`device.toml` ([Keybindings](keybindings.md)), so a key you rebind there moves in both.
It binds these so far, with their defaults:

| Action | Default | Does |
| --- | --- | --- |
| `jump_to` | `ctrl+k` | Go to a room, person or space, while typing too |
| `jump_back` | `ctrl+o` | Back to the room you were in before, while typing too |
| `jump_forward` | `ctrl+i`, `alt+o` | Forward again, while typing too |
| `settings` | `,` | Settings, when no field takes typing |
| `help` | `?` | These keys, as bound now, with a box to find one; `esc` clears it, then closes |
| `focus_next`, `focus_prev` | `tab`, `shift+tab` | The next pane, or the one before: places, rooms, the open room, its thread. Into the open room is into its composer; `esc` goes on to the message focused last |
| `focus_rail`, `focus_rooms`, `focus_timeline`, `focus_composer` | `ctrl+shift+1` to `ctrl+shift+4` | Straight to places, rooms, the open room's messages or its composer, while typing too. A pane the **☰** button or a narrow window folds away is shown first |
| `nav.up`, `nav.down` | `k`, `up`; `j`, `down` | The pane's cursor up or down: a place (picked as you go), a room, a message |
| `nav.open` | `l`, `right`, `enter` | Into the next pane: a place's rooms, a room (opening it, ready to type in its composer) |
| `nav.back` | `h`, `left`, `esc` | Back a pane; from a message, the open thread closes first |
| `nav.page_up`, `nav.page_down` | `pgup`, `pgdown` | The cursor a screen up or down |
| `nav.half_page_up`, `nav.half_page_down` | `ctrl+u`, `ctrl+d` | Half a screen |
| `nav.select_oldest`, `nav.scroll_oldest` | `gg`, `home` | The first row; in the timeline the room's first message, loading back to it |
| `nav.select_newest`, `nav.scroll_newest` | `G`, `end` | The last row, or the newest message |

On a message, the cursor's, the `[keys.timeline]` keys act as they do in the terminal:

| Action | Default | Does |
| --- | --- | --- |
| `timeline.insert` | `i` | Write a message: the composer takes the keys |
| `timeline.reply` | `r` | Reply to it, in the composer |
| `timeline.edit` | `E` | Edit it, if it is yours |
| `timeline.redact` | `x` | Delete it, if it is yours: asked first, Keep chosen |
| `timeline.react` | `e` | React: the quick reactions open, the first one chosen |
| `timeline.go_reply` | `enter` | Go to the message it answers |
| `timeline.open_thread`, `timeline.start_thread` | `t`, `T` | Open the thread under it, or start one on it |
| `timeline.next_mention`, `timeline.prev_mention` | `m`, `M` | The next or previous message that names you |
| `timeline.next_attachment`, `timeline.prev_attachment` | `f`, `F` | The next or previous message with a file |
| `timeline.next_day`, `timeline.prev_day` | `]`, `[` | The next day's first message; back to this day's start, then the day before |
| `timeline.person` | `I` | The sender's phonebook card |
| `timeline.name` | `a` | Name the sender: the same person as others, with their color and picture (`esc` closes it) |
| `timeline.download` | `s` | Save its attachment |
| `timeline.play` | `p` | Play its voice note or video, or pause it |
| `timeline.vote` | `P` | Its poll's options, to choose one |
| `timeline.copy_text` | `yy` | Copy its text |
| `timeline.copy_url` | `yu` | Copy a link from it |
| `timeline.open_url` | `gx` | Open a link from it: a chat link in kith, any other in the browser, and stay here |
| `timeline.open_url_focus` | `gX` | The same, going to the browser for a web link |

The copy and open keys ask which link when a message holds several. A chat link
(Matrix, Telegram, WhatsApp, Signal) goes to whichever kith window kithd picks, desktop
or terminal alike, as a link clicked elsewhere does: the one with its chat open, else
the one used last whose profile holds it, else the one used last, which may be this
one. A web link names a chat only on a network kithd holds rooms on; any other opens in
the browser.

The searches look through the messages loaded so far, and take a count (`3m`).

While a voice note or video you played is in the window, `[keys.player]` comes ahead of
the rest, as the terminal's bar does: `space` plays or pauses it, `[` and `]` skip by
`[display.media.audio] skip`, `{` and `}` change the speed, `=` goes back to `speed`
(which a note starts at), and `P` stops it. Once it ends, the keys are the panes' again.
A place's own speed rule, and `save_speed`, are the terminal's only for now.

Your `[[keys.jump]]` chords go where they do in the terminal: to a room by its ID, or to
the first rail row a `space:`, `tag:` or `place:` entry names. `?` lists them after the
window's own keys. `/shortcut g w` in a room's composer binds `g w` to that room, replacing
its earlier chord; `/shortcut` alone asks, starting from the room's chord, and an empty one
unbinds it. A sequence already bound, or one that starts a bound one or is started by one,
is refused.

On a room in the list, `rooms.name` (`a`) gives it a name of your own, as the
terminal's does: written into `[[display.name]]`, and shown in place of its own name
wherever the room is named, in both clients. `prompt.submit` (`enter`) keeps it,
`prompt.cancel` (`esc`) leaves it as it was, and an empty name gives the room its own
back.

On a room in the list, `rooms.spaces` (`S`) files it into tags and spaces, and
`rooms.person` (`I`) opens a direct chat's phonebook card. In the filing picker the
cursor starts on the first place: `nav.down` and `nav.up` move it, `picker.toggle`
(`space`) ticks the place under it, `picker.accept` (`enter`, `tab`) applies, and
`picker.close` (`esc`) closes.

`rooms.mark_read` (`m`) marks the room under the cursor read without opening it, or,
on a thread's row, that thread only; `rooms.mark_all_read` (`M`) marks the room and all
its threads read; `rooms.mark_unread` (`ctrl+m`) marks the room unread, or clears the
mark (a thread's row has none to set); and `rail.mark_read` (`m`) on a place marks every
unread room in it read once you confirm, as the terminal's do. Each receipt is announced
or private by `send_receipts` and your read rules; the line under the rooms says what
came of it.

Your `[[keys.tag]]` chords (`!` into Spam, an archive tag) file the room under the
cursor into their tag, or out of it if it is in, as the terminal's room list does; `?`
lists them too. In the timeline the terminal marks the message's sender with them; the
window does not yet.

A thread open beside the room has a cursor of its own, moved and acted on by the same
keys. `t` and `T` take the focus into the thread they open; `nav.back` in it closes it,
back to the room's messages. A thread starts on none of its replies.

In the composer, the `[keys.insert]`, `[keys.completion]` and `[keys.emoji]` keys act as
they do in the terminal, and the correction walk takes `[keys.spell]`:

| Action | Default | Does |
| --- | --- | --- |
| `insert.send` | `ctrl+enter`, `alt+enter` | Send |
| `insert.newline` | `enter` | A new line (`shift+enter` makes one too) |
| `insert.cancel` | `esc` | Back to the message cursor, dropping a reply or a correction |
| `insert.complete`, `insert.complete_all` | `right`, `tab` | Take a word of the completion, or all of it |
| `insert.choose_1` … `insert.choose_5` | `alt+1` … `alt+5` | Take one of the next words offered |
| `insert.attach` | `alt+u` | Attach a file |
| `emoji.open` | `ctrl+e` | The emoji picker; `emoji.accept` (`enter`, `tab`) takes the first found, `emoji.cancel` (`esc`) closes it; `down` goes from the search into the emoji, the arrows move among them (`up` from the top row back to the search), and `enter` takes one |
| `spell.open_insert` | `alt+s` | The correction walk |
| `completion.next`, `completion.prev` | `ctrl+n`, `down`; `ctrl+p`, `up` | The next or previous name, emoji or command offered |
| `completion.accept`, `completion.dismiss` | `tab`, `enter`; `esc` | Take it, or close the list until the next one opens |

To make `enter` send, swap `send` and `newline` in `[keys.insert]`: the terminal changes
with it. In the quick reactions a message's `e` opened, `left` and `right` (and `home`,
`end`) move among them, `enter` reacts with the one you are on, `react.pick_1` …
`react.pick_10` (`1` … `0`) react with that one at once, and `react.cancel` (`esc`)
closes them.

Digits before a motion are a count, as in the terminal: `5j` moves five rows, `12G` goes
to the twelfth. A sequence such as `g j`, and a count, wait for the next key, shown at the
top. While a field takes typing the pane keys stay out of the way, as the terminal's do:
`shift+tab` moves from the composer to the rooms, but `j` types a `j`. On a button or a player,
`enter` and the arrows keep their own meaning. The rest of the terminal client's keys
come to the window in later releases.

## Theme

**Settings → Theme** sets how the window looks: its mode (as the system is, light or
dark, or a [theme file](configuration.md#theme-files) such as `cobalt`, the terminal
client's colors), its faces (people's and rooms' pictures, else their initials; or
initials always), each mode's colors (accent, background, surface, text, muted, link, selection,
unread and mention, the bar, buttons, borders, badges and the focused row), each account's color, and the colors you picked for people. To
pick someone's color, point at a message of theirs and press **◐** in its actions.

Each row is written for every device at once: it goes into the bridge's `config.toml`
(`[gui.theme]`), through `kithd`, so a machine that [joined a bridge](remote.md) writes the
bridge's. Turn on a row's **only this device** and its color is kept in this machine's
`device.toml` instead, over every device's; turning it off takes it out again, and every
device's shows. **Reset** takes a color out of the file it is in.

Until you pick them, an account is drawn in its network's color and a person in their
color in the terminal client's room (its `[tui.theme.networks]` and sender colors);
someone the terminal client has not colored yet is drawn in the window's own color for
them. The terminal client keeps its own palette, `[tui.theme]`, and reads none of
this. The keys are in [configuration.md](configuration.md#the-graphical-clients-theme).

The terminal client's settings screen, another window, or an editor may change either
file while the page is open. The window then reads the theme again and writes your
change onto it. If the same color was changed there, the window keeps that one and says
so. A `[gui.theme]` edited by hand into one that does not check (a color that is not
`#rrggbb`) is refused, as `kithd` refuses any bad config: the window keeps drawing the
theme it had.

## Accounts

**Settings → Accounts** lists every network `kithd` can log in to, with its accounts.
**Sign in** logs an account in again; **New account** sets one up. As with the terminal
client's `:login`, the network leads the way a step at a time: it asks for what it needs
(a phone number, a code it sent, a password), shows a code to type on your phone, or
draws a QR code for your phone to scan, with another way to link when it offers one
(**Link with a code typed on the phone instead**, say). A new account is written into
the bridge's `config.toml` through `kithd`, as the terminal client writes it, and `kithd`
starts it. **Cancel** ends the login.

Where a network's answer is on a web page (Google Messages), **Sign in in a window** opens
that page in a window of its own, its title naming the site: sign in there, and the
desktop reads the answer and hands it to `kithd`, with nothing to copy. The window is
signed in to nothing when it opens, and what it signed in to is forgotten when the login
ends. Closing it leaves the step to answer by hand.

What you type goes straight to `kithd` and is not kept: a password shows as dots once
sent, and its field is emptied. A login waits 15 minutes at most. Reloading or
closing the window ends a login it was leading, so none is left waiting on a phone.
Beginning a login of an account the terminal client (or another window) is logging in
ends that one, as `kithd` allows one login per account at a time; the other says so.

A login that needs `kithd` restarted first (Matrix, the first time) says so: restart
`kithd`, then sign in again. The window does not restart it, as a terminal client attached
to a [bridge](remote.md) does not.

**Signed in** lists each account whose own space is on the rail. **Sign out** asks first,
and whether to forget its rooms and their history here too: its session ends on the
network, and **Sign in** brings it back. This is the terminal client's leaving an
account's space from the rail.

## Verifying this session

A new session reads your encrypted history once another of your sessions (Element, a
phone) vouches for it. **Settings → Verify this session** asks your other sessions, as
the terminal client's `:verify` does; with several Matrix accounts and none the
default, each has its own **Verify**. Accept on the other session, and both show seven
emoji, each with its name: **They match** if they are the same in the same order, **They
don't match** if not. A request from another of your sessions opens over the window at
any time, with **Accept** and **Decline**; **Cancel** calls off your own.

Every client of `kithd` is shown each request and its emoji, so the terminal client and
the window can both answer one. `kithd` takes the first answer to each step and refuses
the other, and the other client says the step was answered elsewhere and waits.

The window verifies your own sessions only. A request from someone else is not shown
(the terminal client shows it), and the window answers only a verification it was
shown or asked for. If the window loses `kithd` mid-verification (a restart forgets
it), reloads, or switches profile, the verification ends there: start it again. One
the other session cancels, or that times out after ten minutes, says so.

## Devices

**Settings → Devices** lists the devices paired with `kithd`, with its own device ID,
as `kith devices` does ([clients on other machines](remote.md)). A paired device may do
everything the window may, so the three things that change who may are each asked
again by the window itself, in a dialog of the system's own over the page: the page's
buttons only ask for it.

- **Pair a device** is `kith pair`: it shows the pairing as a QR code and as a line to
  copy, good once for ten minutes. On the new device, scan it, or paste the line into
  `kith join` or another window's **Join a bridge**. When the device answers, the page
  shows its name, its ID and six digits. **Confirm** if the device shows the same
  digits; the window then asks once more, showing the device and its digits, and only
  **Pair** there pairs it. **Refuse**, **Cancel**, closing the page, reloading the window
  or switching profile ends the pairing with nothing paired. With `[remote] listen`
  unset, `kithd` listens nowhere a device could dial, and the page says to set it.
- **Unpair** cuts a device off at once. The window's dialog names the device, and says
  so when it is the device this window runs on: unpairing that cuts this window off
  from the bridge until it joins again.
- **Join a bridge** is `kith join` on this machine: paste the line a trusted device
  shows. The window first shows the bridge's addresses and ID; **Join** there answers
  the pairing with this machine's device key. Both screens then show six digits:
  confirm on the other device. Once confirmed, the bridge is written into
  `device.toml` as `kith join` writes it, and the window reconnects through it (as do the
  terminal client and `kith-notify` on this machine from their next start). Cancelling,
  or the other side refusing, leaves `device.toml` as it was.

Pairing by a pasted device ID (`kith devices add`) stays in the terminal client: it has
no digits to compare.

## Spelling and completion

The composer checks your spelling and finishes your words as the terminal client does,
with the same settings (`[spell]` and `[complete]` in `device.toml`,
[composer.md](composer.md#spell-checking)).

- **Spelling** is checked by `kithd`, after a pause in typing, with the dictionaries
  and your own words the terminal client uses: a word you add in one is known in the
  other. A misspelling is underlined (`underline`: curly, line or none), a rare word
  more quietly (`rare_underline`), and never the word you are still typing. The
  window's own browser spellchecker is off, so a word is marked once and no word leaves
  for a spelling service.
- **Right-click** a marked word, or press **alt+S** (`spell.open_insert`), for the
  correction walk: its suggestions (**1**–**9**), **Add to dictionary** (**a**; for a
  rare word, **It's fine**), **Ignore** for this session (**i**), **Skip** (**s**),
  **Ignore all** (**I**), **Skip all** (**S**) and **Stop** (**esc**), by default: the
  walk takes `[keys.spell]`. A suggestion taken puts right the word and its later copies.
- With `check_before_send`, a send with a word marked opens the walk first, and the
  message goes once you are through it (`rare_before_send`: rare words too).
  `autocorrect` puts right a word as you finish it, only when the fix is certain.
- **Completion** draws the word you are typing, dimmed after the caret, when one
  clearly leads; **Tab** takes it, **→** takes it too (**←** in a right-to-left word),
  and Tab with nothing clearly leading lists the candidates. At a word's end the next
  words are offered, from the completion model on the `kithd` machine and from what
  the room said before: drawn as ghost text, numbered above the composer when there
  are several, taken with **alt+1**…**alt+5**. While the model answers, the composer
  shows ⌂ and its name.

The first time the window has rooms, it offers the completion model, and the
dictionaries and word counts your own writing calls for once a newly set up account's
history has arrived, as the terminal client does; **Settings → Spelling → Find
dictionaries for what I write** reads your messages for them now. Ticked rows are
installed (each checked against its pinned hash); an unticked row is written to
`declined`, `frequencies_declined` or `[complete.model] declined` and not offered
again; **Not now** puts the offer away until it is made again.

## Sending later and commands

A message can go later, as the terminal client's `/at` and `/in` send it
([scheduled messages](composer.md#scheduled-messages)). `kithd` keeps the queue and
sends from it, so it goes on time whether the window is open or not.

- **Later**, beside **Send**, asks when: **At** a clock time (`09:00`, `1504`, `9pm`,
  `3:45pm`; one already past today means tomorrow) or **In** a delay (`30m`, `2h`,
  `1h30m`). The words in the composer go then, with the message they reply to, the
  thread open and their mentions, and the composer empties as a send empties it.
  `/at 09:00 good morning` and `/in 2h see you then` do the same from the composer.
- **Queued here** (in the Later form), or `/scheduled`, lists what waits to go out in
  this room; **Every room** lists the whole queue. Each row has **Cancel**, and a message
  that failed or was refused has **Try again** and says why. The list is read again
  while it is open, so a message that goes out meanwhile leaves it. Canceling one whose
  time came first says it was no longer waiting, rather than that it was canceled.
- A message `kithd` did not take (it was not reachable) stays above the composer,
  **Not queued**, with **Queue again**: it is asked for under the same transaction ID,
  so it is queued once even when the first answer was lost.

A `/` at the start of the composer lists the commands, as the terminal client's does
([commands](commands.md#composer-commands-)): `/me`, `/plain`, `/at`, `/in`,
`/scheduled`, `/search`, `/upload` (it opens the file dialog), `/poll`, `/topic` (shown in
full), `/replacement` and `/shortcut` work in the window; the rest say they are in the terminal
client and keep your words. `//` starts a message with one slash.

Your own commands ([your own commands](commands.md#your-own-commands): the executables
of the commands folder, with their `[[command]]` settings) are listed after them, those
whose `in` places hold the open room. `kith-relay` runs them on this machine, as the
terminal client does: by name only, in a room of the window's profile, given the
message (the one you reply to, else the room's newest), its link and the room's history
as `kithd` holds them, and their secrets from the keyring. The window passes the
command no words of its own: `/zoom tomorrow` is refused, and `/zoom` runs it. Its
output goes where `output` says: into the composer, sent to the room, a status line,
a panel to read, or the clipboard (main copies it). `[commands] timeout` bounds a run,
one runs at a time, and closing or reloading the window stops it. Key bindings
(`keys`) and setting up a command's secrets stay in the terminal client.

## Filing a room

**Tags and spaces**, in the open room's header, or a right-click on a room in the list,
opens the filing picker, as the terminal client's `S` does
([putting a room in a tag by hand](filters.md#putting-a-room-in-a-tag-by-hand)): the
spaces you made, then the tags you file rooms into by hand, in the same order, the
ones holding the room ticked. `[display] filing_spaces` in `device.toml` names the
spaces offered here as it does there. Tags their rule fills (Unread, DMs, All) are not
offered, nor a bridge's own space.

Tick or untick, then **Apply**: only what you changed is filed. `kithd` writes the
tags into `config.toml` itself, on the file as it is when it writes, so another window,
the terminal client or a hand edit landing at the same moment is kept, not overwritten.
As in the terminal client, taking a room out of a tag a filter moved it into records a
release so no filter moves it back, and filing a chat into or out of a network's
[mirrored archive](configuration.md#follow-a-networks-own-archive) archives or
unarchives it on the network. One line above the window says where the room went, and
what a network or a space refused. The rail follows when `kithd` says it changed.

A room of another profile cannot be filed from this one. Making a new tag or space,
the tag editor and the Places settings stay in the terminal client.

## People and their cards

The [phonebook](phonebook.md) is `kithd`'s: the window reads and writes the cards in
the `[phonebook] dir` of the config `kithd` runs with, through `kithd`, and never the
folder itself. On a device that [joined a bridge](remote.md), that is the bridge's.

A person's **card** opens from a sender's name on a message, or **Card** in a DM's
header, as the terminal client's `I` does. It lists their identifiers, then their
fields; click a value to edit it (commas make a list, nothing clears it). **Add a
field** offers the keys the other cards use, then **New field** to name one. A person
with no card gets one the first time a field is written, named after them, holding
every identifier kith knows of theirs, as the terminal client makes it. **Everything
they said** lists their messages in the profile's rooms, by every ID kith knows them
by, in the search pane; **Your conversation** opens your DM with them.

**People**, at the top, lists every card, as `:people` does: typing narrows it by name
and aliases, and a field term (`role:attorney`) by the cards' fields. Typed words also
find people by the names their networks give them, someone with no card yet listed
by that name and opened as "no card yet". Choosing one
opens the card. In the switcher (ctrl+K), a field term lists the people whose card
meets it after the rooms; choosing one opens your conversation with them, else their
card.

A field is written over the card as the window read it. If anything changed the card
since (a notes app, the terminal client, another window), the window reads it again
and writes the field onto it, unless that field changed too, or the card is another
now: then it keeps what is there, shows the card as it is, and says so. A card whose
front matter cannot be read is listed by name under People and never written.

A profile's [`people.exclude`](configuration.md#people-in-a-profile) reaches the
cards: the people it hides are not listed, and their cards are neither read nor
written from it. `from:role:attorney` in a search still asks you to use the terminal
client.

## How it finds kithd

The window never talks to `kithd` itself. It starts `kith-relay`, a small Go program
shipped inside the app (`resources/kith-relay`) and built from the same release, as a
child process, and reaches `kithd` only through it:

- The relay reads your config (`~/.config/kith/config.toml` and `device.toml` beside
  it) as `kith` does, finds the daemon's socket, and forwards the window's calls to it.
- On a machine that [joined a bridge](remote.md) (`kith join`), it dials that bridge
  instead, over pinned TLS with this machine's device key from the keyring.
- Its own socket is `relay.sock` in a fresh directory under `$XDG_RUNTIME_DIR/kith`,
  which only you can open. It prints the path to the window, and it exits when the
  window does, crashed or not.

Until the daemon answers, the window says that `kithd` is not reachable and tries
again, so starting the window first and the daemon second is fine.

## Links

`matrix:`, `tg:`, `whatsapp:` and `sgnl:` links keep going to `kith --open`, the
handler the kith package installs
([getting started](getting-started.md#open-matrix-tg-whatsapp-and-signal-links-in-kith)).
It hands the link to the client `kithd` has attached: the window with that room open,
else the one used last whose profile holds it. When that is the desktop window, it
comes forward and opens the room. When no client is attached, `kith --open` still
starts the terminal client.

## Where settings live

| What | Where |
| --- | --- |
| Accounts, rooms, rules: the bridge's config | `~/.config/kith/config.toml`, read by `kithd` |
| This machine's settings, shared with the terminal client (the profile in use, read receipts, typing, emoji, media) | `~/.config/kith/device.toml` |
| Pictures the window has shown | the media cache, `[display.media] cache_dir` in `device.toml` |
| The window's theme: every device's, and this device's over it | `[gui.theme]` in `config.toml`, and in `device.toml` ([Theme](#theme)) |
| The window's zoom and text size | `~/.config/kith-desktop/scale.json` |
| Electron's own store (its caches and the single-window lock) | `~/.config/kith-desktop/` |

**Settings**, in the window's header, opens a page for the shared settings the window
follows: read receipts and the read receipt rules, the unread line, Markdown, asking
before an SMS, sending typing, the emoji skin tone, the emoji set and your own
shortcodes, how the reaction palette is ranked and the emoji it starts from, how
misspellings and rare words are marked and corrected, and word completion. There
is no Save button: each change is written to `device.toml` at once, and the open room
follows it. A rule's `delay` is the terminal client's, so the page does not show it, and
a rule you change keeps it. **This window**, at the end of the page, holds the text
size, which the window keeps itself ([above](#the-window)).

The terminal client's settings screen, or an editor, may change `device.toml` while the
page is open. The window then reads the file again and writes your change onto it, so
both are kept. If the same setting was changed there, the window keeps that value, and
the page says so and shows it. Every other setting is changed with kith's settings
screen, or in `device.toml`.

**Every device's settings**, below them, are the bridge's own, in `config.toml`, which
`kithd` keeps: notifications' rate limit, names, deleted messages and tracked words,
the unread count, network colors on the rail, time and date formats, the spelling
checker and its dictionaries, the completion model's limits, the shape of a
verification code, and how late a scheduled message is still sent. They are listed
under the terminal client's settings groups, each with its default, a **Reset** to it,
and **What it does**, `default.toml`'s text. `kithd` lists them and sets one at a time
over the file as the page read it, checked as it checks any change (every network
judging its section), so the page never holds the file. Another writer meanwhile (the
terminal client, an editor, another window) is handled as for `device.toml`: your
change is set onto theirs, unless they changed the same setting, whose value is then
kept and shown. These are the bridge's, not a profile's: a change made in one profile
holds in every one. What names a program, a folder, an address, an account, a key or
the log, decides what an assistant may reach, or lists places (codes' rooms, the rail's
order, the priority) stays with the terminal client's settings screen and the file.

## Troubleshooting

### "kith-relay exited … before it listened"

The relay could not start, and the window closes after saying so. Run it by hand to see
why; it prints its socket's path when it works (press ctrl+D to end it):

```sh
/usr/lib/kith-desktop/resources/kith-relay
```

The usual reasons are a config that does not read (it names the line), or, on a
machine that joined a bridge, a keyring that is locked
([Keyring unavailable](troubleshooting.md#keyring-unavailable)).

### "kithd is not reachable"

The relay runs, but no daemon answers on the socket. Start it, and see its log:

```sh
systemctl --user status kithd
journalctl --user -u kithd -n 50
```

Socket errors are covered in
[troubleshooting](troubleshooting.md#socket-errors-permission-denied-or-connection-refused).

### The window does not start: the SUID sandbox helper

Run from a terminal, it says "The SUID sandbox helper binary was found, but is not
configured correctly". Chromium sandboxes the window with unprivileged user namespaces, and falls back to a
setuid helper, `chrome-sandbox`, where they are restricted, as on Ubuntu 24.04 and
later. The `.deb` installs the helper setuid root. The zip cannot, so give it that mode
yourself:

```sh
sudo chown root:root kith-linux-x64/chrome-sandbox
sudo chmod 4755 kith-linux-x64/chrome-sandbox
```

The `.rpm` installs the helper without the setuid bit and counts on user namespaces,
which Fedora and openSUSE allow. If yours turns them off
(`user.max_user_namespaces = 0`), set the mode as above on
`/usr/lib/kith-desktop/chrome-sandbox`. Do not run the window with `--no-sandbox`: it
draws what other people send you.

### Seeing what the window says

Run `kith-desktop` from a terminal: what the window and the relay log goes there.

## Uninstall

```sh
sudo apt remove kith-desktop   # or: sudo dnf remove kith-desktop
rm -rf ~/.config/kith-desktop  # Electron's store; your kith config and data stay
```
