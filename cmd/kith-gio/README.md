# kith-gio

![The Gio window: the rail, the room list and a group chat with reactions, replies and a right-to-left message (every name made up)](../../docs/images/desktop.png)

kith's desktop window drawn by [Gio](https://gioui.org), to replace the Electron one. It began
as a spike to measure what a native window costs, and now does what the desktop does, except
on Wayland (raising the window for a link handed to it, playing a video in place) and a gap
after color emoji; see Found, below. The Electron window goes once the two have been compared
side by side.

It attaches to the local kithd as the terminal client does (`daemon.Remote`, no kith-relay)
and looks like the desktop: its theme from `[gui.theme]` (the device's over the shared), the
top bar (the panels' menu, back and forward through the rooms opened, Go to), kithd's rail with
each row's unread, the room list with faces and counts, the room's header, and a timeline
of sender runs with their pictures (initials on their hue otherwise, as `faces.ts`), day
dividers, inline images, scrollback paging, thread summaries, "Message deleted", and files
as Save buttons (to `~/Downloads`). A video shows its network's thumbnail with ▶ over it (WhatsApp, Telegram; ▶ and
its name elsewhere). Video and voice notes play in mpv, a video in a child X
window of the Gio window (`mpv --wid`) over its own message, which follows the row as the
list scrolls and hides while the row is not wholly shown (a thread's video plays in a dock
over the timeline); a voice note's bar is in its own message, and opening another room
stops what plays; the bar's fullscreen button puts it over the whole window, Esc or the
button again leaves. [keys.player] (play/pause, from the start once
ended; skip by [display.media.audio] skip; slower, faster, the set speed; stop) reach it
over its IPC socket while it plays, ahead of the panes' keys as on the desktop. Unread badges follow kithd's stream; the open room
gets a private read receipt while the window has focus. The composer takes Enter as a
newline and [keys.insert] send (Ctrl/Alt+Enter) or Send to send, and Attach sends a file
from the portal's file chooser.

Messages draw kith's formatting (bold, italic, code in monospace on a background,
underline, strikethrough, quotes, headings), selectable, and
links, theirs and bare URLs, which open in the browser (web and mail links only). A reply
names what it answers, and clicking that goes to it (read back when not loaded); one not loaded is read from kithd
by itself, as a thread's root is. Reactions show as pills that
follow kithd's stream, and who is typing shows over the composer. A thread's summary opens
it beside the timeline, where a reply goes into the thread; a thread draft answering or
correcting a message (written in the TUI or the desktop) keeps that, shown over the thread's
composer with a ✕ to drop it. Clicking an image shows it over
the window (Esc or a click closes it), a right-click copies a message, and the room list
reorders as messages arrive. Under each room the list has a row for each thread with unread
replies, as `[display.threads]` caps them (a "+N more" row lists the rest), and for the
thread open, which keeps its row once read; with `in_room_list = "all"` every thread kithd
knows in the room, each room asking once and again when opened. A thread read here sends
its own receipt.
Opening a thread's row opens it beside its room, and `z a` or the room's ▾ folds its
threads away, kept in the device file as the TUI and the desktop keep them. A poll shows
each answer's tally and share, yours marked; clicking an answer votes it (several are
ticked, then voted), a vote of one answer can be taken back, and Who voted lists who chose
each answer as far as the network names them.

The device's `[keys]` drive the window, as they drive the desktop (`keys.go` ports its
keymap: sequences such as `g g`, counts such as `12j`, and typing wins). The rail, the
room list and the timeline each have a cursor that `[keys.nav]` moves; Tab or
Ctrl+Shift+1..4 move between panes, Ctrl+K opens Go to, Ctrl+O and Ctrl+I back and
forward, each `[[keys.jump]]` chord to its room or rail row, and `?` lists the keys bound
now. Enter or a click on a row there changes its keys, by the TUI settings' rules (`internal/keybind`):
comma-separated, empty for the default, `-` for none, a clash refused with its reason. It lists
neither the choosers' keys nor the spelling and completion ones. The title counts unread, and so does a tray icon (a StatusNotifierItem, as Electron's tray: a disc, red while unread, the count in its tooltip, a click raising the window). On the selected message: reply, edit (your own), delete (asks first), react (a
picker that searches emoji by name, your most used first), copy its text or link, open
a link (with several, a chooser asks which, as the desktop's does; opening hands it to
kithd, so a chat link opens in the window kithd picks and a web one in the browser), save,
view, play, open or start its thread, show its history (`H`, or a click on its "(edited)": every version with what changed,
and who deleted it), vote in its poll (`P` puts the keys on the poll's
answers: `j`/`k`, Enter, Esc), and jump by mention, attachment,
day, or to what a reply answers. `m` / `M` / Ctrl+M mark a room read or unread from the
list (on a thread's row, `m` marks the thread), and `m` on a rail row marks the row read
(asks first). `a` on a room names it for you (`[[display.name]]`, which the list and header
now show), `S` files it into spaces and tags (space ticks, Enter files), and `a` on a
message makes its sender one of your people ("same person as", in a card: one of your
people or a new one named, their own color, and their picture: each account's own, one
account's for all, or a picture of your own, kept by kithd). The toolbar's People lists the phonebook's cards (narrowed as typed:
words, or a `role:attorney` field term); a row, `I` on a message or `I` on a DM opens the
person's card: a field's row writes it in place (commas make a list, nothing clears it; a
card another writer changed meanwhile is read again and kept when that field was theirs),
Add a field, Everything they said, and Your conversation. Ctrl+V in a composer asks the clipboard (xclip, or wl-paste
under Wayland) first: copied files or an image are offered to send here (y sends), text
pastes as before. Files dropped on the composer are offered the same way.
kithd checks a composer's spelling after a pause, marked under the words (`[spell]`
underline and rare_underline; none on the word being typed); `[keys.spell] open_insert`
walks the marks (a number takes a suggestion, `a` adds, `i` ignores, `s` skips). The word
being typed is completed from what has been said: one clearly leading is drawn after the
caret, and Right or Tab takes it. No autocorrect, check before send, model or phrase
completion yet. The
composer completes `:name` into emoji and `@name` into a mention (people as kithd offers them: Matrix,
LinkedIn and Instagram rooms), and turns a typed `:name:` into its emoji; the popup's keys
are `[keys.completion]`'s. `/` at the start offers the commands the window does: `/me`,
`/plain`, `/upload`, `/at` and `/in` (queued in kithd to send later), `/search`,
`/scheduled` (the queue, this room's or every room's, with Cancel and Try again), `/poll`,
`/topic`, `/shortcut` (a `[[keys.jump]]` written to the device file, to the room or, Tab in its prompt, the rail's selected space or tag, as the TUI's) and `/replacement`;
then the commands folder's that run in the room (`commands.go`), which the window runs
itself as the TUI does, argument and all, their output going where their `[[command]]`
says; its `keys` run it in the open room, outside a text field. The TUI's others say so, `//` sends one slash, and any other slash word is a message.
The Poll button opens the desktop's form for one. Emoji opens the reaction picker to put an
emoji at the caret; Later opens a form sending the words at a clock time or after a delay
(read as `/at` and `/in` are; Queued here lists the room's queue); and while `[composer]
markdown` is on, a bar over the composer puts bold, italic, code or a link around what is
selected (`composerbar.go`). A room's unsent text, reply and edit are kithd's draft,
and the open thread's composer holds that thread's own draft, set aside when the thread or
room is left and back on return (`drafts.go`, the desktop's `drafts.ts` in less), which any
number of windows and kith-mcp write: written over the version last read after a pause in typing, and read at start, when
the window gets the focus back, and whenever kithd says drafts changed (`CHANGE_DRAFTS`).
Words another window or the assistant added come back in the write's answer and go after
the window's own, typed meanwhile or not, and the window says so; a read older than one of
its own writes is not taken (`drafts_test.go` walks every interleaving of two windows and
kith-mcp).

kithd can hand it links (`kith --open`, a link opened from any window): daemon.Remote holds
its link stream under a client id kept for the run, and the window says which room it has
open (Present) as that changes and when it gets the focus, so a link goes to it when it
has the link's chat open or was used last. A link it is handed opens the chat it names
among the profile's rooms (where several accounts are in it, the network's default
among them, else the account asked for, as the TUI's), at the message it names once
loaded, and raises the window (X11; Wayland has no raise without xdg-activation).

A banner under the toolbar says how the window reaches kithd, as the desktop's does
(`banner.go`): connecting, not reachable (trying again, or stopped once the streams have
ended), kithd waiting and why, answers from kith-proxy's store and as of when, and the
bridges serving the accounts when that is not just the one joined. It is read from kithd's
status at start, on each loss and return, and when an account changes.

Invitations are listed above the rooms, each with who sent it by the name the room shows
them, and Accept (joins, then reads the rooms again) and Decline (leaves), as the desktop's
(`invites.go`). The list is read whole at start and on each return of kithd, and replaced by
each list the stream sends; a read answered after a newer list is dropped.

When another of your sessions asks to verify this one, a card over the window shows the
request (Accept, Decline), then the emoji to compare (They match, They don't match), and what
it came to, as the desktop's (`verify.go`, its verify.ts). kithd takes one answer to each
step, so a step answered in another window waits here and says so; losing kithd ends the one
shown. Starting a verification from here comes with Settings.

A message or attached file kithd did not take stays above the room's composer with why, and
Send again or Dismiss (`unsent.go`), as the desktop's: each send carries a transaction ID of
its own, and Send again goes under the same one, so it goes out once.

With `[display] send_typing` on, typing in a composer tells the open room, renewed every
10 s (each notice holding 15 s) and stopped when its words are emptied or the room is left, as
the desktop's (`typing.go`). Words a draft brings back, from another window or on opening a
room or thread, are not typing.

Go to (`goto.go`: Ctrl+K, the toolbar's icon, the phone's magnifier) is a card over the
window that finds rooms, places and people, in the scope named at its field's end:
everywhere (people by the phonebook and the names kithd knows, a `role:attorney` field term
too), the place shown (its rooms and who wrote in them) or the open room (its members). Ctrl+S
or a click on the scope moves it on; Up and Down move through what is listed, and Enter or a
click goes there: for a person, to your conversation with them, else to their card.

Search is the desktop's (`search.go`): words with `from:`, `since:` and `until:`, Enter to
search, in the scope named at the field's end, which Ctrl+S or a click moves on: everywhere,
the place shown or the open room (Ctrl+F and `/`), hits in the room list's place, a hit
opening its room at its message, read back when older than those loaded (a link's message
too): from the cache 2000 at a time (`MessagesAround`), as the desktop does, then from the
network once the cache is read out.

With several `[[profile]]`s and none named by `-profile` or remembered by the device, the
window first asks which to run in, as the desktop does; after, Settings' Profile section
opens the same list (`profiles.go`). A move writes the drafts in the profile they were
typed in and waits for them (a draft that cannot be written keeps the window where it is),
moves kithd's streams over (`SwitchProfile`), remembers the profile as the device's
`profile_in_use`, and starts the window over in it; the link to kithd, the tray and failed
sends carry over.

A config change, however made (Settings in another window, the TUI, by hand), is drawn
without a restart, as the desktop does: the device file is read again with it, and the
theme, the device's keys, `[display]`, `[composer]` and spelling and completion settings,
the unread counts, the profiles listed and the rooms are taken as the two files now say. An
edit of the device file alone shows with the next config change, as on the desktop. The
toolbar's Settings opens this device's settings (device.toml) in the panes' place, as the
desktop's page: read receipts and read rules, the unread line, Markdown, SMS and typing,
emoji (skin tone, set, your own shortcodes, the reaction palette and its ranking),
spelling (with Find dictionaries for what I write) and completion; each change is written
at once, over the file as the page read it (another writer's change to the same setting
meanwhile is kept, and the page says so). Its Theme sets the mode, faces, each mode's
colors, each account's and each picked person's, every device's (the bridge's config,
through kithd) or, with "only this device", this device's, written the same way. "System"
mode follows the desktop portal's color scheme, as it changes. This window's text size,
its zoom (ctrl+= / ctrl+- / ctrl+0), the room list's width, whether the spaces are
drawn as their icons only (the name shown with the mouse over one) and which of the two
columns show (the toolbar's ▥ menu; a hidden room list comes back while a place is picked
from or a search's hits are listed) are kept by the window alone, in kith-gio/scale.json in the user's config folder; it has no menu bar to hide. Every device's settings are the
bridge's config.toml as kithd lists them (ConfigSettings), grouped as the TUI groups them,
each set at once over the file as the page read it (SetConfigSetting) with the same rule
for another writer's change, read again on every config change, and marked where the
mesh's bridges disagree. A theme file named as the mode is drawn as the system's mode, not
its colors. Its Accounts sign a network account in again or set a new one up, as the TUI's
`:login`: kithd's networks, then the network's steps (fields, secrets drawn as dots, a code,
a QR code with the other way it offers), a new account written into the bridge's config
through kithd onto another writer's change, the login canceled in kithd when it is here or
after 15 minutes. It signs an account out from its own space, asking first whether its rooms
and their history go too. Its Devices list the devices paired with kithd, each unpaired after
asking; Pair a device shows the kith://pair line and its QR code, then the device that
answered with the six digits both show, to confirm or refuse; Join a bridge reads a pasted
line, asks with the bridge it names, and joins as `kith join` does, showing the digits to
compare. Its Import a chat brings a phone's chat export (WhatsApp's) into a chat's
history, as the TUI's `:import`: the file chosen and read by kithd in this machine's zone, a
chat it offers or any other found by name, each name taken as a member or as written, then
what is older than the chat's oldest message imported.

## Build and run

```sh
# NixOS
nix-shell -p pkg-config wayland libxkbcommon xorg.libX11 xorg.libXcursor xorg.libXfixes \
  xorg.libxcb libGL vulkan-headers
# Arch
sudo pacman -S --needed go pkgconf wayland libxkbcommon-x11 libx11 libxcursor libxfixes \
  mesa vulkan-headers mpv noto-fonts-emoji

make build-gio && ./kith-gio       # the gio tag and cgo; kithd must be running
./kith-gio -measure                # timings and memory, then exit
./kith-gio -profile work           # another [[profile]]
./kith-gio -room ROOM -play EVENT  # play an attachment at once
make gio-check                     # its tests and lint, with the gio tag
```

## Measured 2026-11-11

Xvfb 1280×800, Mesa llvmpipe (software GL) for both, same kithd, 307 rooms.

|                          | Gio                           | Electron desktop (packaged)           |
| ------------------------ | ----------------------------- | ------------------------------------- |
| processes                | 1                             | 7 (main, 2 zygotes, GPU, utility, renderer, kith-relay) |
| PSS                      | 156 MB                        | 320 MB                                |
| RSS (summed)             | 183 MB                        | 661 MB                                |
| Go runtime               | ~50 MB (heap in use 24–41 MB) | —                                     |
| first frame              | 85–125 ms                     | under 1 s (window up by the 1 s shot) |
| rooms listed             | 110–140 ms                    | under 1 s after the profile is picked |
| first room drawn         | 300–700 ms (kithd's Timeline call) | — (opens no room)                |

Most of the Gio process beyond the Go runtime is Mesa's llvmpipe; on a GPU it would be less.
With the rail, faces and theme added the Gio numbers barely moved: RSS 188 MB, Go runtime
54 MB, first frame ~90 ms, rooms ~220 ms.

## Found

- **Emoji are tofu by default.** go-text's `sans-serif` fallback names no emoji family, so
  the theme's face is `"sans-serif, emoji"`. Bitmap emoji (Noto Color Emoji) then draw, but
  each is followed by a gap several characters wide (its advance is mis-scaled).
- **Video in place works on X11** with a child window and `mpv --wid`, positioned from the
  layout. Gio does not give a widget's window position, so the row's box is found as the
  text spans are, from the list's offset and the heights of the rows drawn above it. A
  window cannot be clipped by the list, so the picture hides while its box is not wholly
  inside the timeline. mpv takes no keys (`--input-vo-keyboard=no`), or those pressed over
  the picture would never reach the window.
  On Windows it is a child window too (`player_windows.go`), on a thread of its own, and
  mpv's IPC is a named pipe.
  **Wayland has no `--wid`**: in place there needs a subsurface, or libmpv's render API
  drawing into a texture Gio can show, which Gio does not expose.
- **Gio's rich text could not select, and dropped color emoji.** `gioui.org/x/richtext`
  sits on `x/styledtext`, which shapes each styled run apart and keeps no glyph positions,
  so there is nothing to hit-test; it also paints only glyph outlines, so bitmap emoji
  vanish, and a run has no background, underline or strikethrough. No issue or plan for
  this was found upstream. `seltext/` is styledtext's layout (Unlicense OR MIT) keeping
  each grapheme cluster's bytes and box: drag to select (across lines and styles),
  Ctrl+C / Ctrl+A, clickable links, backgrounds, underline, strikethrough, bitmap emoji.
  Every message draws with it; written so it could go upstream to gio-x. A drag from one
  message's text into another's selects across them (`span.go`): Gio gives a drag only
  to what was under the press, so the timeline takes it and finds the text under the
  pointer by where each was drawn; Ctrl+C copies it all, a line between messages. Only in
  the main timeline, and a drag past its edge does not scroll it. Right-to-left text
  selects by cluster boxes, not yet visually.
- **Slack shortcodes** are converted here for now; kithd's Slack adapter is to do it for
  every client, after which `shortcodes()` goes.
- **Gio does not report the desktop's color scheme**, so the window asks the desktop portal
  (`org.freedesktop.appearance` `color-scheme`) over D-Bus; with no portal "system" mode is dark.
- **Gio gives a key to the first reader in the frame whose filter matches**, not to the most
  specific filter, so the window-wide key reader runs last: anything earlier (an editor's
  arrows and Backspace, the picker's Esc) keeps its own keys.
- **Not done here:** the thread composer has no reply or edit, so a thread's draft written
  elsewhere answering a message loses that when typed in here.
