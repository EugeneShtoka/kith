# kith-mcp: your Matrix account for AI assistants

`kith-mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) server. It gives an MCP-capable assistant, such as Claude Code or Claude Desktop, tools to read your Matrix history and one tool to write, under rules you set in your config.

It is the third client of the daemon, alongside the TUI. It connects to the same unix socket `kithd` already serves and asks the same questions the TUI asks. That has three consequences:

- **Answers come from the local cache**, so they are instant, and kith-mcp never contacts the homeserver itself.
- **Encrypted rooms arrive decrypted**, because the daemon holds the crypto store. For that reason they are **excluded unless you explicitly allow them**.
- **kith-mcp holds no keys and no Matrix code.** Sending goes through the daemon, so a send that fails lands in the daemon's retry queue like any other.

Nothing starts until an assistant launches the binary. The session lasts as long as the assistant keeps it open.

## Before you start

- `kith-mcp` is built and installed alongside the other two binaries (`make build`, `make install`).
- **The daemon must be running.** Start it with the systemd user unit, or open `kith` once, which starts it for you. kith-mcp does not start the daemon itself.
- Write the `[agent.read]` and `[agent.write]` tables of your config first (see [Scope](#scope-where-the-assistant-may-read-and-write)). **By default nothing is shared**: with `[agent.read] rooms` empty, the assistant can read no room and write nowhere. Every tool says so, naming `[agent.read] rooms`.

```text
kith-mcp [--config PATH] [--version]
```

| Flag | Meaning |
| --- | --- |
| `--config` | The config file (default: the XDG config directory) |
| `--version` | Print version information and exit |

The server speaks MCP over **stdio**: one JSON-RPC message per line on stdin and stdout, with diagnostics on stderr.

## Registering it with an assistant

Use the absolute path to the binary. An assistant started from a desktop session may not have `~/.local/bin` on its `PATH`.

### Claude Code

```sh
claude mcp add mx -- ~/.local/bin/kith-mcp
```

### Claude Desktop

Add the server to `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "mx": {
      "command": "/home/alice/.local/bin/kith-mcp"
    }
  }
}
```

### Any other stdio MCP client

Most clients take the same three fields:

```json
{
  "name": "mx",
  "command": "/home/alice/.local/bin/kith-mcp",
  "args": [],
  "transport": "stdio"
}
```

When a session starts, the server sends the assistant instructions: reading comes from a local cache that may be incomplete, a room it cannot see was excluded on purpose, it may write only where `[agent.write]` allows, and whether `send_message` sends or drafts is decided by your configuration, not by the assistant.

## Tools

Nine tools: eight read, one writes. A room argument accepts a room ID or the room's name as the client shows it. Exact matches win. A partial name that matches several rooms is an error that lists the candidates, so the tool never guesses. Every room and person in an answer carries both an ID and a display name.

### Reading

| Tool | Parameters | Returns |
| --- | --- | --- |
| `list_rooms` | `query` (optional, name contains), `limit` (default 40, max 200) | Rooms with unread counts, rooms that have unread messages first; `writable: true` on rooms `send_message` may write to |
| `find_rooms_with` | `people` (required, list of names or Matrix IDs), `limit` (default 10, max 50) | Rooms that **all** the named people are in |
| `find_people` | `query` (required), `limit` (default 10, max 50) | People whose display name or Matrix ID contains the query, from the rooms in scope; with `[agent.read] people = true`, each with their [phonebook](phonebook.md) card's `fields`, and `key:value` terms in the query (`role:attorney`) find people by those fields. Without it, field terms find nobody and the answer says the phonebook is not shared |
| `read_room` | `room` (required), `limit` (default 40, max 200), `sender` (optional Matrix ID), `thread` (optional: a thread's root, or any message in it) | The latest messages, oldest first; with `thread`, only that thread |
| `search_messages` | `query` (required), `room`, `sender`, `since` (RFC 3339), `limit` (default 20, max 100) | Full-text hits across the cache |
| `read_around` | `room` (required), `event` (required, an event ID), `before` (default 5, max 50), `after` (default 10, max 50) | The conversation around one message |
| `get_attachment` | `room` (required), `event` (required, an event ID) | The message's file: a PNG, JPEG, GIF or WebP picture as the image itself; any other file saved under kith's cache folder (`agent-files-<instance>`) and returned as its `path`. Files over 20 MB are refused |
| `unread_summary` | `limit` (default 20, max 100) | Rooms with unread messages, and how many |

Each message carries `event_id`, `sender`, `sender_name`, `sent` (RFC 3339) and `body`, plus `mine: true` on your own messages, `thread` (the root's event ID) on a message in a thread, and `reply_to` on a reply, and `attachment` (`kind`, `name`, `mime`, `size_bytes`) on a message with a file, which `get_attachment` fetches. Each message, and each search hit, also carries `link`, which opens it: with `[agent] links = "native"` (the default) its network's own link where the network has one (`https://matrix.to/#/…` for Matrix, `https://t.me/<username>/…` for a public Telegram channel or supergroup, which anyone opens, and `https://t.me/c/…` for a private one, which its members open; `https://<workspace>.slack.com/archives/…` for Slack, or `https://app.slack.com/client/<team>/…` until the account has connected, when kithd learns the workspace's address and keeps it beside the login), and kith's own (`kith:…`, which `kith --open` follows) everywhere else; with `links = "kith"`, kith's own on every message. A deleted message has the body `(deleted)` and no attachment. People are named as you know them, as kithd names them for every client: `sender_name`, and every person a mention in `body` names, is your alias for them, the name of a chat you named after them, a name you saved for them on any account, their display name now, or the name they chose, always whole (a space's first-name rule is for the screen, not for the assistant).

Search matches terms, not meaning. The tool description tells the assistant to retry with the words someone would actually have typed, in their own language, and to use `read_around` on a hit to see the full exchange.

### Writing: `send_message`

| Parameter | Meaning |
| --- | --- |
| `room` | The room's ID or name |
| `text` | The message, exactly as it should appear; nothing is added to it. Every dash longer than a hyphen (—, ―, – or ‒) is written as a hyphen (-), whether the message is sent or drafted. `@` and a member's name, as kithd names them or as their network does (`@Dana Levi`), mentions that person, the longest name winning, and their network notifies them as it would for a mention typed in kith |
| `thread` | Optional: write into this thread, named by its root or any message in it |
| `reply_to` | Optional: the event ID of the message this answers. A reply to a message in a thread goes into that thread |
| `at` | Optional: send it at this time instead of now, RFC 3339 with its offset (`2026-10-12T09:00:00+03:00`). The daemon's send-later queue sends it, and the client lists it under `:scheduled` until then |
| `urgent` | Optional: send it even outside the room's [working hours](#working-hours-when-it-may-send). The assistant is told to pass it only when you said the message is urgent or must go now |
| `edit` | Optional: the event ID of one of your own messages that `text` replaces. Takes only `room` and `text` |
| `file` | Optional: the absolute path of a file on the machine kith-mcp runs on, to send; `text`, if given, is its caption. Not with `thread`, `reply_to` or `edit` |

A `thread` or `reply_to` must be a message of that room's cached history, or nothing is written: an event of any other room is not found, whatever room it is in. **A drafted thread reply stays in its thread.** Each thread has a draft of its own, apart from the room's: the assistant's words go into the draft of the thread they are aimed at, or the room's for none, and you find them when you open that thread. An empty draft takes their reply target. A draft that already answers a message keeps it: words answering another message are refused and recorded, and your draft is untouched.

**A later send (`at`) goes only to a room the assistant may send to.** A room it would only draft into refuses it, recorded: a draft is reviewed before it goes, a scheduled message is not. It is recorded as `scheduled`, and rests the room for the cooldown around when it goes out. One inside a cooldown moves to when the room has rested, and one to a room already holding `queue_limit` waiting messages is refused.

**The assistant may write only where `[agent.write]` allows**, and that is never wider than what `[agent.read]` allows. The tool's description, as the assistant receives it, spells out your write scope and send list, so it knows where it may write before it tries. A room it may read but not write is refused with an error naming `[agent.write]`. A room outside `[agent.read]` is answered as if it did not exist. Either way nothing is sent or drafted, and the refusal is recorded in the [ledger](#the-audit-trail-kith---agent-log) with the rule that refused it.

**The assistant cannot choose whether the message is sent or drafted.** Your `[agent.write] send` list decides, and the tool has no parameter to override it. The answer reports what happened:

| `action` | What happened |
| --- | --- |
| `sent` | Posted to the room. The answer carries the message's `event` ID and its `url`, the link `read_room` gives, when the network names the message as it goes out; Google Messages, and Slack for a file, name it only later, and then the answer has neither |
| `queued` | The homeserver refused it for now; the daemon is retrying it |
| `drafted` | Left in that room's composer for you to send, or not |
| `edited` | One of your messages was replaced |

The answer includes a `reason` whenever the result was not a plain send. The assistant is told to pass the outcome on to you rather than assume a message went out.

**An edit changes only your own messages.** `edit` names a message of that room's cached history that you sent (`mine` in what the read tools return); anyone else's, or one of another room, is refused and nothing is written. The write scope and `send` list decide as for a new message: a room that is sent to takes the edit at once, without waiting for the cooldown or working hours, since it adds no message; any other writable room gets it as an edit waiting in the composer of that message's timeline, as if you had started correcting it, but only when that composer is empty. Your draft is never replaced by one.

**A file is sent or scheduled, never drafted.** It goes as a message would: now, or at `at`, or, inside the room's cooldown or outside its working hours, when they allow, and a failed send goes to the retry queue. A scheduled file is uploaded to kithd when it is scheduled, kept beside the send-later queue until it goes out or you cancel it, and listed under `:scheduled` by its name and caption. A composer cannot hold a file, so a room drafted into refuses it, and so does a room whose queue is full; each refusal is recorded with the file's path. It goes as the client sends with `[display.media] anonymize` on, whatever that setting says: under a neutral name (`photo.jpg`, `document.pdf`), and a JPEG, PNG or WebP picture as a copy without where and when it was taken. A HEIC picture, whose metadata kith cannot remove, is refused. The file can be any file kith-mcp can read, as the words of a message can be anything the assistant can read; your write scope is what bounds where either goes.

**Nothing can delete.** kith-mcp can add to a conversation and correct your own messages, but it cannot remove anything that was already said.

## Scope: where the assistant may read and write

kith-mcp runs in the first [profile](configuration.md#profiles): a room outside it is
not listed or searched, whatever the scope below allows.

```toml
[agent.read]
rooms     = []      # what it may read; EMPTY SHARES NOTHING
except    = []      # subtracted from what rooms names
encrypted = false   # whether encrypted rooms may be read at all

[agent.write]
rooms     = []      # where it may write at all (a draft or a send); empty = everywhere it may read
except    = []      # deny list, used only when rooms is empty
encrypted = false   # whether it may write into encrypted rooms it can read
send      = []      # of those, rooms that are sent to rather than drafted into
cooldown  = "1m"    # rest after a message goes out to a room
queue_limit = 10    # how many messages may wait to go out to one room

[[agent.write.hours]] # when it may send; outside them a send waits (any number of these)
match = ""            # one place entry; empty = every room
when  = "09:00-18:00" # a daily window
days  = []            # "mon".."sun"; empty = every day
```

Reading and writing are separate tables because the useful policy is usually lopsided: an assistant that reads your whole account to tell you what you missed, and writes only in your own notes room.

**Each scope is narrowed by the one before it.** The assistant may write only in a room it may read, because it could not see the conversation otherwise. `send` applies only to rooms it may write to.

| Question | Answered by |
| --- | --- |
| May it read this room? | `[agent.read]` |
| May it write here at all? | `[agent.read]`, then `[agent.write]` `rooms`/`except`/`encrypted` |
| Sent or drafted? | `[agent.write] send`, then `cooldown` |
| Sent now or later? | `cooldown`, then `[[agent.write.hours]]` unless `urgent` |

The two tables read their lists differently. **Reading is least privilege**; writing reads its lists the way `[assist]` does, inside what reading allows:

| `rooms` | `except` | `[agent.read]` | `[agent.write]` |
| --- | --- | --- | --- |
| non-empty | any | Those rooms, minus `except` | Only those rooms |
| empty | set | Nothing | Every readable room except those |
| empty | empty | Nothing | Every readable room |

**An empty `[agent.read] rooms` shares nothing.** A fresh install exposes no room to an assistant until you list one. Every read tool then refuses with a message naming `[agent.read] rooms`, `list_rooms` returns no rooms with a `note` saying why, and the session instructions and `send_message` description say it up front. To share everything, list both kinds of room: `rooms = ["dm", "group"]`.

With `encrypted = false`, **no encrypted room is in scope, whatever the lists say.** A room whose encryption status cannot be determined is treated as encrypted.

In the same spirit, when the daemon cannot say which spaces a room is in, or which tags your filters moved it into, a scope with `space:`, `tag:`, `place:` or `protocol:` entries admits no room. The tool reports that and asks the assistant to try again; it does not guess "in no space", which would slip past an `except = ["space:…"]`. A `send` list naming spaces or networks drafts instead of sending. Scopes that name rooms only (`dm`, `group`, `room:`, IDs) are unaffected. The daemon's own model tasks follow the same rule when its cache is off.

**Empty `[agent.write]` lists mean every room the assistant may read.** Least privilege already applies one table up, so by default that is nowhere; list a room for reading and the assistant may draft in it without you saying so twice. Everything outside `send` is a draft that you still have to send yourself. To read without writing anywhere, exclude both kinds of room: `[agent.write] except = ["dm", "group"]`.

**`[agent.write] encrypted` is its own switch.** Nothing in the list vocabulary names "encrypted", so without it you could not say "read my encrypted rooms, but never write in them". Turning on `[agent.read] encrypted` lets the assistant read encrypted rooms; it can write in them only once you turn on `[agent.write] encrypted` too.

Entries use the same vocabulary as every other room list in the config:

| Entry | Matches |
| --- | --- |
| `matrix:4f1c9e2a7b3d5c60/!abc:example.org` | One room, by ID |
| `room:Standup` | One room, by its displayed name (or ID) |
| `space:Work` | Every room in that space |
| `tag:Pinned` | Every room that tag holds, those a filter moved into it included |
| `place:Work` | Every room in a rail row shown as Work: a space, a tag, renamed or not |
| `protocol:WhatsApp` | Every room bridged from that network (`Matrix` for native rooms) |
| `dm` | Every direct message |
| `group` | Every room that is not a direct message |

Two of these are decided by other people:

- **What is in a space** is up to that space's admins. Anyone who can edit "Work" can add a room of yours to it, and `rooms = ["space:Work"]` then shares that room.
- **A name** is a room's own, or, for a DM, the other person's display name, which they can change to anything. A name two rooms share is refused when the assistant asks for it (it must say which, by ID). But `send = ["room:Notes"]` names every room called Notes.

For what matters most, prefer room IDs, and spaces only you administer.

```toml
[agent.read]
rooms  = ["dm", "group"]   # every room…
except = ["dm"]            # …except private conversations
```

```toml
[agent.read]
rooms     = ["space:Work"] # one space and nothing else
encrypted = true           # including its encrypted rooms

[agent.write]
encrypted = true           # and may draft in them too
```

```toml
[agent.write]
rooms = ["room:Notes"]     # read as widely as [agent.read] says, write only in Notes
send  = ["room:Notes"]     # and post there without review
```

**The assistant knows rooms are withheld, never which or what is in them.** `list_rooms`, `find_rooms_with`, `search_messages` and `unread_summary` return `rooms_outside_scope`: how many of your rooms `[agent.read]` leaves out. That number depends only on your config, never on what the assistant asked, so it cannot be used to test whether a word, a name or a person appears in a withheld room. Queries never run against withheld rooms, not even to be counted. Naming a withheld room gets the same answer as naming one that does not exist, and a withheld room is never offered as a candidate for an ambiguous name. The answer does say that rooms outside `[agent.read]` are invisible, so the assistant can tell you it may be looking in the wrong place.

### Warnings about dead write entries

An `[agent.write]` `rooms` or `send` entry that `[agent.read]` rules out can never take effect, because the assistant can never write where it cannot read. That is almost always a mistake, typically a room listed in `send` but not shared for reading, so the binaries **warn at startup** without refusing to start:

- **From the spelling alone**, when no room list is needed: `[agent.read] rooms` is empty; the entry is also in `[agent.read] except`; reading lists only room IDs and not this one; reading lists only other networks; `dm` while reading lists only `group`, or the reverse. Anything this cannot decide, such as a room ID while reading lists a space, stays silent.
- **Against your rooms**, when they are known: every room the entry matches that is outside `[agent.read]`, or encrypted while `[agent.read] encrypted = false`, is counted and a few are named. A room ID that is in a space `[agent.read]` lists is readable and does not warn.

`kith-mcp` and `kith` print the warnings on stderr at startup (`kith` before it takes the screen). `kithd` writes them to its log, checked against the rooms already in its cache.

```text
kith: warning: agent: [agent.write] send names "matrix:4f1c9e2a7b3d5c60/!abc:example.org", but 1 of the 1 rooms it matches are outside [agent.read], so an assistant can never write there (for example: Family)
```

**People are scoped too.** `find_people`, and the names `find_rooms_with` resolves, come only from people who have posted in a room the read scope allows. Someone seen only in an excluded room is not found, and is never listed as a candidate for an ambiguous name. Names are scoped the same way: a person is matched and shown under the name they use in the allowed rooms, never under a nickname from an excluded one. Who talks in a room is part of what the room is.

`[agent.read]` and `[agent.write]` are separate from `[assist]`, which scopes kith's own [language-model features](assist.md). They use the same vocabulary but are independent lists.

### What the scope protects, and what it does not

The scope is enforced by `kith-mcp`, on what it answers through its tools. It is **a policy for an assistant that uses the tools, not a sandbox.** The daemon's socket serves the whole account to any process running as your user, as the TUI needs it to. An assistant that can also run shell commands as you, such as a coding agent with a terminal, can reach that socket, or your config file, without going through `kith-mcp`.

If an assistant must never see some rooms whatever it does, do not give it a shell as your user: run it in a sandbox or as another user. The scope then holds, because the socket (`0600`) and your config file are unreachable from there. The app writes the config `0600`; a file you created yourself keeps your umask's mode, usually `0644`, and every binary warns while other users can read or write it, until you run `chmod 600` on it.

## Write policy

### `send`: which rooms are posted to

```toml
[agent.write]
send = ["room:Notes", "space:Work"]   # post there, draft everywhere else
# send = []                           # or: draft everywhere (the default)
```

Of the rooms the assistant may write to, a room that `send` names is **sent to**. Every other one gets a **draft**:

- The draft appears in that room's composer, marked with the assistant's name and the time, for example `✎ drafted by claude-code 2m ago`.
- The room joins the rail's **Drafts** group, so a message drafted while the client was closed is visible the next time you look.
- **If you already had a draft in that room, the assistant's text is appended after a blank line.** Your words come first and are never replaced. Every draft write, the client's and the assistant's, is made only over the version its writer read, so neither can drop the other's words:
  - If you have nothing unsaved in that room, the client takes the assistant's addition on its next poll, whether the room is open or not.
  - If you are typing there, your typing stays, and your next pause saves it with the assistant's addition after it; the composer shows the addition and says `the assistant added to this draft`.
  - If you send or clear the draft just as the assistant adds to it, the addition stays behind as the room's draft.
  - If the addition arrives while you are correcting a message, it waits in the draft the composer returns to when the edit ends (sent or canceled).
- If the composer is in the middle of an edit, nothing is written and the assistant is told to try again later.
- A draft already longer than 8,000 characters is not appended to.

**`send` cannot override either scope.** A room that `[agent.read]` or `[agent.write]` excludes, including an encrypted room while the relevant `encrypted = false`, is neither sent to nor drafted into, however `send` names it.

### `cooldown`: stopping a runaway

Around each message that goes out to a room, sent or scheduled, that room rests for `cooldown`. A message inside a rest is **scheduled for the first time clear of every rest**, so messages sent in a burst go out a cooldown apart, in order. The working hours still apply to that time, unless the time was asked for (`at`). The answer comes back at once: `scheduled`, with `at` (when it goes out) and a `reason` naming the cooldown. `"0"` turns the cooldown off.

`queue_limit` (10 by default) is how many messages may wait to go out to one room. A message that would wait past it is **drafted instead**, or refused if it carries an `at`, and the answer says why. A loop sends its next message within milliseconds, so it fills the queue, and from then on what it writes lands in the composer. `0` lets no message wait, so nothing is scheduled. A message that can go now is never held back by a full queue.

### Working hours: when it may send

```toml
[[agent.write.hours]]
when = "09:00-18:00"
days = ["sun", "mon", "tue", "wed", "thu"]

[[agent.write.hours]]
match = "space:Family"
when  = "08:00-22:00"
```

A send to a room outside its working hours is **scheduled for when they next open**, and the answer says so: `scheduled`, with a `reason` naming the working hours and the time it goes out. A later send (`at`) keeps the time asked for even outside them: you chose it. The answer then notes that it falls outside the working hours, and the assistant is asked to tell you, in case you did not mean it. The cooldown still moves it. Drafts are not held back: a person still presses send.

- The **narrowest entry naming the room** is its hours (a room over its space, a space over an entry with no `match`), the first of equals. A room that no entry names may be sent to any time, so an entry with no `match` is the default for every room.
- `when` is a daily window on this machine's clock; an end before the start runs past midnight, and those small hours belong to the day the window opened on. `days` are the days it opens on (`mon` to `sun`), every day when empty.
- **`urgent`** sends it now whatever the hours. The assistant is told to pass it only when you said it is urgent. It does not skip the cooldown or the `send` list.
- When the daemon cannot say which spaces or tags a room is in and an entry names one, the message is drafted, as a `send` list naming one does: guessing could pick a wider entry's hours.

### Failed sends

If the homeserver refuses a send, the message goes into the daemon's retry queue with its original transaction ID, the same way it does in the client, so a retry cannot create a duplicate. If the queue cannot take it either, the message becomes a draft.

## The audit trail: `kith --agent-log`

Every write is recorded: sent, queued or drafted, with the room, the assistant's name, the text, and the reason for anything other than a plain send. So is every **refused** write, a `send_message` call for a room outside `[agent.read]` or `[agent.write]`, with the rule that refused it. A refusal never counts toward the cooldown. The ledger is a JSON Lines file per config, at `$XDG_STATE_HOME/kith/agent-sends-<instance>.jsonl` (under `~/.local/state` by default).

```sh
kith --agent-log
```

```text
2026-09-24T10:02:11+03:00  sent     Notes  [claude-code 2.1.0]  Remember to renew the domain
2026-09-24T10:02:40+03:00  scheduled  Notes  [claude-code 2.1.0]  And the certificate
  ↳ a message went out to this room at 2026-09-24T10:02:11+03:00 and [agent.write] cooldown is 1m, so this one waits for the room to rest; it goes out at 2026-09-24T10:03:11+03:00; the daemon sends it, and the client lists it under :scheduled until then
2026-09-24T10:03:05+03:00  refused  Board  [claude-code 2.1.0]  Summary of today
  ↳ this room is outside what [agent.write] allows: its rooms/except lists do not admit it

3 entries in /home/alice/.local/state/kith/agent-sends-….jsonl
```

The log is printed oldest first, one entry per line, so `grep` and `tail` work on it. Reading it needs no daemon and no network.

**If the ledger cannot be written, kith-mcp refuses to write at all**, because a send that cannot be recorded cannot be counted toward the cooldown either. Reading tools are unaffected.

## Related

- [Writing messages](composer.md): drafts and the Drafts group
- [Assist](assist.md): kith's own language-model features and their `[assist]` scope
- [Encryption](encryption.md): why the daemon can hand over decrypted history
- [Configuration](configuration.md): accounts and where the config lives
