// Package tui is kith's presentation layer: a Bubble Tea program that talks to
// the world only through api.Backend. The frame is a spaces rail, the room list for
// the selected rail group, and the timeline with its composer.
package tui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/logging"
	"github.com/EugeneShtoka/kith/internal/media"
	"github.com/EugeneShtoka/kith/internal/notify"
	"github.com/EugeneShtoka/kith/internal/setup"
	"github.com/EugeneShtoka/kith/internal/theme"
)

// timelinePageSize is how many events one scrollback fetch requests.
const timelinePageSize = 50

// cachedPageSize is how many messages one read further back into the cache returns.
const cachedPageSize = 2000

// maxTimelineMessages caps how far a full-history backfill of one room asks the network,
// a page of timelinePageSize per request. Pages read from the cache are local, so a
// backfill reads the cache to its start.
const maxTimelineMessages = 20000

// pane identifies which of the three panes currently has focus.
type pane int

const (
	paneRail pane = iota
	paneRooms
	paneTimeline
	paneCount
)

// group is a rail entry: a stable key ("home", "dms", … or a space's name), a
// possibly renamed label, and the rail row it draws (domain.RailRow).
type group struct {
	key   string
	label string
	// icon is drawn before the label (a tag's icon, a space's); "" for none.
	icon string
	// space is the space a space's row is, "" for any other; with key it names the row whose
	// rooms admits reads.
	space domain.SpaceID
	// sepAfter draws a divider row beneath this group (a separator token in the rail order).
	sepAfter bool
	// sticky keeps the open room listed until you move off it; countInLabel appends the room
	// count; hidesEmpty is a tag's hide_when_empty.
	sticky, countInLabel, hidesEmpty bool
	// drafts lists the places drafted in instead of the rooms (domain.RailRow.Drafts).
	drafts bool
	// network is the one network all its rooms are on, "" otherwise; set by rebuiltRail only while
	// the rail colors by network.
	network domain.Protocol
	// home is the network whose own space this is (an account's, a bridge's), "" for a space
	// you made and for a tag.
	home domain.Protocol
	// owner is the account an account's space is, by its rooms' owner; "" for any other row.
	owner domain.RoomOwner
}

// admits reports whether a room belongs, judged by the view passed in (the Model's current
// one): the group's row holds it in the rail served.
func (g group) admits(v unreadView, r domain.Room) bool {
	return v.railHolds(railRowRef{key: g.key, space: g.space}, r.ID)
}

// groupsOf is the rows the rail draws as groups. All, Unread, Archived and the rest are
// config-defined tags; a rail with nothing to show has one All row.
func groupsOf(rows []domain.RailRow) []group {
	groups := make([]group, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		groups = append(groups, group{
			key: r.Key, label: r.Label, icon: r.Icon, space: r.Space, sepAfter: r.SepAfter,
			sticky: r.Sticky, countInLabel: r.CountInLabel, hidesEmpty: r.HideWhenEmpty, home: r.Home, owner: r.Owner,
			drafts: r.Drafts,
		})
	}
	return groups
}

// fallbackGroupKey is the rail key of the single row a rail with no spaces and no tags gets.
const fallbackGroupKey = domain.RailFallbackKey

// rebuiltRail draws the rail served, keeping the cursor on the same row by its key and
// space. A row that hides while empty and emptied under the cursor stays drawn, empty,
// until the cursor leaves it, so reading its last room moves neither the cursor nor the
// room list; any other row gone hands the cursor to the row now in its place.
func (m Model) rebuiltRail() Model {
	was, had := m.rail.at()
	m.rail.groups = m.railFromState()
	at := slices.IndexFunc(m.rail.groups, was.sameRow)
	if at < 0 && had && len(m.rail.groups) > 0 && (was.hidesEmpty || slices.ContainsFunc(m.rail.cfg.HideWhenEmpty, was.namedBy)) {
		at = min(m.rail.cursor, len(m.rail.groups))
		m.rail.groups = slices.Insert(m.rail.groups, at, was)
	}
	if at < 0 {
		at = m.rail.cursor
	}
	m.rail.cursor = clampIndex(at, len(m.rail.groups))
	return m
}

// sameRow reports whether two groups draw one rail row: the same key, and the same space
// for a space's (two spaces can share a name).
func (g group) sameRow(other group) bool { return g.key == other.key && g.space == other.space }

// railFromState is the rail served as groups, each with its one network when the rail
// colors by it. Every rebuild goes through it so none drops the colors.
func (m Model) railFromState() []group {
	groups := groupsOf(m.rail.served.rail.Rows)
	if m.rail.cfg.NetworkColors {
		groups = m.withNetworks(groups)
	}
	return groups
}

// startupPrefs is the settings New starts with, before a config is applied.
func startupPrefs(display config.Display, device config.DeviceDisplay, unreadLocal bool) prefsState {
	clock, _ := setup.Clock(display) // validated at startup; the zero Clock is the default
	names, _ := setup.NameRules(display)
	return prefsState{
		clock:       clock,
		display:     display,
		names:       names,
		device:      device,
		identities:  buildIdentities(display.Identities),
		openInsert:  device.OpenInInsertMode(),
		unreadLocal: unreadLocal,
		// A working default even with no config.
		external: externalCommands{open: config.DeviceClipboard{}.OpenCommandOrDefault()},
	}
}

// tagGroupKey is a tag's rail key: `tag:<name>`, as the rail order names it.
func tagGroupKey(name string) string { return domain.TagEntry(name) }

// isTagGroup reports whether a rail key is a tag's.
func isTagGroup(key string) bool {
	_, ok := domain.TagOf(key)
	return ok
}

// isSpaceGroup reports whether a rail key is a space's: neither a tag nor the
// fallback row. A space's key is its name.
func isSpaceGroup(key string) bool { return key != fallbackGroupKey && !isTagGroup(key) }

// groupsNamed is the keys of the groups a home entry names, in rail order.
func groupsNamed(groups []group, entry string) []string {
	var keys []string
	for _, g := range groups {
		if g.namedBy(entry) {
			keys = append(keys, g.key)
		}
	}
	return keys
}

// namedBy reports whether a home entry names the group: space:<its name>, tag:<its name>, or
// place: with its label or name.
func (g group) namedBy(entry string) bool { return domain.NamesHome(entry, g.key, g.label) }

// scrollback is a pane's position in a conversation's history.
type scrollback struct {
	// token is where the next page starts; empty asks for the newest messages.
	token string
	// atStart says the first message is loaded, so there is nothing left to ask for.
	atStart bool
	// loading is set while a page is in flight, so a second pgup does not ask twice.
	loading bool
}

// roomScrollback is the room pane's, which has two states a thread does not.
type roomScrollback struct {
	scrollback
	// ready says a live fetch returned a real pagination token (a cached preview has none).
	ready bool
	// backfilling is set while a full-history pull walks older pages to the room start.
	backfilling bool
	// cached says the network has no older page, so older pages are read from the cache
	// below the oldest loaded message: it may hold more than the network serves (a
	// cache-only network serves none).
	cached bool
	// held are the frames that stayed out of the rows (admits), latest per message, put
	// back over each page that lands (replayHeld).
	held []domain.Message
	// floor is the oldest message a room page brought, nil until one lands: the room
	// shows nothing older (roomStretch), so a thread's root or replies fetched from further
	// back show only in the thread.
	floor *domain.Message
}

// overlayTarget is what an open overlay aims at, captured by ID on open: the room list
// re-sorts as messages arrive, so reading the cursor at accept time could hit another row.
type overlayTarget struct {
	// person is the phonebook card the person picker is open on (phonebook.go).
	person personState
	// creating is the room being created by the new-room prompt.
	creating domain.NewRoom
	// offers are the chats the other networks' accounts said they can make, as :new
	// offered them.
	offers []domain.ChatOffer
	// fileInto is the room a space being created from the space picker is to hold.
	fileInto domain.RoomID
	// member is the room an open invite or unban prompt aims at.
	member domain.RoomID
	// binding is the place an open jump-binding prompt is for.
	binding domain.JumpTarget
	// bindings are the places the shortcut prompt's tab cycles binding among.
	bindings []domain.JumpTarget
	// space is the room an open space picker was opened for.
	space domain.RoomID
	// The targets of the three rename prompts.
	renamingRoom   domain.RoomID
	renamingGroup  string
	renamingThread domain.EventID
	// ruleScopes are the scopes offered for a notification rule, rule the one chosen.
	ruleScopes []ruleTarget
	rule       ruleTarget
	// vote is the message whose poll an open vote picker is for.
	vote domain.Message
}

// timelineState is the open room's loaded timeline and the reader's state in it. A room change
// resets it.
type timelineState struct {
	// messages is the loaded timeline; assigned only by setMessages.
	messages []domain.Message
	// rev counts changes to messages (bumped by setMessages); it invalidates the derived cache.
	rev uint64
	// reactions is the reactions by target event, changed through putReaction and dropReaction,
	// which tell the row cache.
	reactions map[domain.EventID][]domain.Reaction
	// starred is which messages you bookmarked.
	starred map[domain.EventID]bool
	// revealed are the messages whose spoilers and kept deleted words are uncovered. Not persisted.
	revealed map[domain.EventID]bool
	// members is the room's ranked mention candidates.
	members []domain.Member
	// membersRev moves whenever members is replaced (the timeline cache's key).
	membersRev uint64
	// opened is what was true of the room when it was opened. See openedRoom.
	opened openedRoom
	// hist is where the room pane sits in the conversation's history.
	hist roomScrollback
	// scroll is how many rows of the newest messages are hidden below the viewport; 0 follows live.
	scroll int
	// selected is the focused message in normal mode (empty = the newest).
	selected domain.EventID
	// layout is the open room's side (direction.go).
	layout roomLayout
}

// prefsState is the settings resolved from the config on each apply (applySettings): read
// everywhere, written nowhere else.
type prefsState struct {
	// display is the bridge's [display], device this device's.
	display config.Display
	device  config.DeviceDisplay
	// names is display's name rules, built once (setup.NameRules).
	names domain.NameRules
	// identities maps each merged MXID to its resolved person, from display.Identities.
	identities map[string]resolvedIdentity
	// roomAliases maps a room ID to its configured display name.
	roomAliases map[domain.RoomID]string
	// threadAliases maps a thread root to its given name (a thread's default label is a snippet).
	threadAliases map[domain.EventID]string
	// tracked is the tracked-word rules. See trackedIn.
	tracked []domain.TrackedRule
	// unreadLocal counts unread messages (the daemon's count) rather than notifying ones.
	// See domain.Unread.Count.
	unreadLocal bool
	// phonebookDir is the phonebook's folder ([phonebook] dir, resolved).
	phonebookDir string
	// clock is how times and dates are written ([display] time_format and date formats).
	clock domain.Clock
	// codes is what counts as a verification code and where to look. See codes.go.
	codes codeSettings
	// external is the [clipboard] commands for copying and opening links. See externalCommands.
	external externalCommands
	// openInsert is display.open_in_insert_mode.
	openInsert bool
}

// configState is the config file a session edits: its path, the whole file (so a save keeps
// what the app does not edit), the writer ordering saves, and a live-reload count.
type configState struct {
	// path is where settings are written back; empty is not saved.
	path string
	// writer keeps saves to path in order; shared by every copy of the Model.
	writer *configWriter
	base   config.Config
	// device is this device's settings; deviceFile writes them, nil not at all.
	device     config.Device
	deviceFile *deviceWriter
	// rev counts live config reloads, which also invalidate derived answers.
	rev uint64
	// applied counts changes applied, so one kithd was still checking can tell whether it would
	// land over a newer one (applySettings).
	applied uint64
	// conflicts are the keys the mesh's bridges wrote concurrently with different values,
	// as last asked when the settings opened.
	conflicts map[string]bool
}

// Model is the root Bubble Tea model driving the three-pane frame.
type Model struct {
	// motion is the count typed before a motion and the one it took. See motionCount.
	motion motionCount

	backend api.Backend
	ctx     context.Context //nolint:containedctx // the model owns the app-lifetime context for backend calls
	// log is the client's log file (never the terminal); safe to use from a tea.Cmd.
	log   *slog.Logger
	theme theme.Theme
	// namedThreads records threads already asked to be named, so a request is never armed twice.
	namedThreads map[domain.EventID]bool

	width, height int
	ready         bool // a WindowSizeMsg has arrived, so we know the frame size
	focus         pane

	// rail is the space rail. See railState.
	rail railState

	// rooms is the joined rooms, invitations, their union and the space hierarchy. See inventory.go.
	rooms inventory
	// link is the daemon streams' state; it only drives the badge. See linkState.
	link linkState
	// openRoom is the ID of the room whose timeline is shown; tracked by ID so reindexing cannot move it.
	openRoom domain.RoomID

	// drafts are the unsent compositions of places other than the open one: rooms, and their threads. See draft.go.
	drafts map[place]draft

	// quotes are reply targets that are not among the loaded messages. See quotes.go.
	quotes quoteState

	// edits is each text field's undo/redo history; the editor is rebuilt from the stored text on
	// every key. See editHistory.
	edits [fieldHelpFilter + 1]editHistory

	// jumps is back/forward over rooms (session state). See jumplist.go.
	jumps jumplist

	// unread is each room's unread state, seeded from cache and updated live. Mutated in place.
	unread map[domain.RoomID]domain.Unread
	// lastMessage is each room's last message time, for activity ordering; a room with nothing
	// cached is absent, not zero.
	lastMessage map[domain.RoomID]time.Time
	// loadArmed counts room selections, so a load armed for a room the cursor left is dropped.
	loadArmed int
	// running is the user command in flight, blocking a second one. See runcmd.go.
	running string
	// live is what other people are doing right now (typing, reading); never persisted.
	live liveActivity
	// sentTyping is the typing notice we last sent. See typingNotice.
	sentTyping typingNotice

	// glyphs is the emoji vocabulary and its ranking. See emojiState.
	glyphs emojiState
	// pics is the attachment display state. See mediaState.
	pics mediaState
	// player is the loaded voice note. See player.go.
	player playerState

	// thread is the conversation the timeline pane is showing, if any. See threadState.
	thread threadState
	// timeline is the open room's loaded messages and the reader's place in them.
	timeline timelineState
	// completion is the open completion popup.
	completion completionState

	// derived caches the full-history passes the layout needs; a pointer so it survives Update's
	// value copy (derived.go). Update writes it and View only reads it, for the Model it was primed
	// for (frame). The Bubble Tea fork calls View between Updates on their goroutine
	// (TestRenderRunsOnTheUpdateGoroutine); cmdreach_test.go checks no tea.Cmd reaches it.
	derived *derivedCache
	// frames and frame say whether the shared cache is final for this Model (see frameClock); View
	// reads it only then.
	frames *frameClock
	frame  uint64
	// receipts is the read-receipt policy and what has been sent. See receiptState.
	receipts receiptState

	// compose is the composer's text, caret and send context. See composeState.
	compose composeState
	// st is the status line's left slot, written only via say/doing/clearStatus so events expire.
	st statusState

	// selves is every ID the daemon says is this person, on every network (see isMe).
	selves []string
	// dir is the daemon's directory (directory.go): who people are, on every network.
	dir directoryState
	// named is kithd's name for each person asked for by ID (named.go).
	named map[string]string
	// renames counts kithd's word that people are named differently, so a read of the
	// invitations from before the last word is named again (handleInvitesRenamed).
	renames int
	// markedShownIn is the room showing the people muted tags hide (markedpeople.go),
	// "" for none; leaving it clears it.
	markedShownIn domain.RoomID
	// cards is the phonebook's cards as last read, and members read for show_field (cards.go).
	cards cardsState
	// roomAccounts is each network account the room list has had rooms from (see
	// selvesAfterRooms); nil before the first list.
	roomAccounts []string
	// accounts is every connected account as the daemon last said; pickingAccount is
	// the call waiting on the account picker (accountpick.go).
	accounts       []domain.Account
	pickingAccount accountThen
	// downAccounts is which accounts have stopped, for the rail (accountsdown.go).
	downAccounts accountsDown
	// notifications is the notification rules, delivery switch and do-not-disturb state. See dnd.go.
	notifications notifyState

	// pendingSave is the attachment waiting on the folder chooser. See attach.go.
	pendingSave pendingSave

	// verify holds the in-progress device-verification overlay, if any.
	verify verifyState
	// login is the :login sign-in under way. See login.go.
	login loginState
	// imports is an :import under way (imports.go).
	imports importState

	// entering is a just-created room to open as soon as a refresh lists it.
	entering domain.RoomID
	// dmCandidates is who this account could start a DM with, refreshed when the switcher opens.
	dmCandidates []domain.Member
	// sweepArmed says a status sweep is already scheduled.
	sweepArmed bool
	// aimedAt is what the open overlay is aimed at. See overlayTarget.
	aimedAt overlayTarget
	// voters is who chose what in the poll the vote picker is open on (polls.go).
	voters votersState
	// schedules queues messages for later; nil without a daemon, where the commands refuse.
	schedules Schedules
	// secrets is the keyring commands' secrets are kept in; nil without one, where a
	// command with secrets refuses (cmdtemplate.go).
	secrets Secrets
	// commandSecrets is which declared secrets the keyring was last found to hold, by ref.
	commandSecrets map[string]bool
	// picker is the open chooser overlay; choosing what its answer is for. See pickerWalk.
	picker   picker
	choosing pickerWalk
	// pager is a script's output, held while its reader is up.
	pager pagerState
	// script is the user command waiting on the context it declared. See script.go.
	script pendingScript
	// conf is the config file this session edits. See configState.
	conf configState
	// profiles is the [[profile]] this window runs in, presence what it last told the
	// daemon it is doing. See profileState and presenceState.
	profiles profileState
	presence presenceState
	// prefs is what the config says, resolved when it is applied. See prefsState.
	prefs prefsState
	// offers is the one-time download offers. See oneTimeOffers.
	offers oneTimeOffers
	// rescanSince is how far back the open rescan judged, for applying it.
	rescanSince time.Time
	// spell is the composer's spelling state. See spell.go.
	spell spellState
	// assist is the word completion in progress. See assist.go.
	assist assistState
	// draftSync debounces draft writes. See draftSaver.
	draftSync draftSaver
	// phrases is the open room's trigram index, rebuilt when messages change. See assist.go.
	phrases phraseIndex
	// model is the optional language-model suggestion state; the zero value is off. See assist.go.
	model modelState
	// history is the open message-history view. See history.go.
	history historyState
	// said is the open view of everything one person said. See said.go.
	said saidState
	// saidPeople is everyone who has written anywhere, read when `:from ` is typed.
	saidPeople []domain.Member
	// tagPeople is the room list showing a tag's people. See tagpeople.go.
	tagPeople tagPeopleState
	// followAt is a link this client was started to follow (`kith --open`), held until rooms load.
	followAt string
	// plainSend makes the next send skip Markdown (`/plain`); cleared by it.
	plainSend bool
	// walk is the open spelling-correction walk. See spellwalk.go.
	walk spellWalk

	// confirm is a destructive action awaiting a yes, prompt the one-line prompt, search the results pane.
	confirm confirmState
	prompt  promptState
	search  searchState
	// rows is the room list's thread rows. See roomrows.go.
	rows threadRows
	// frameRows is the room list built once per View, set on View's own Model copy so no Update
	// sees it (checked by asModel in tests).
	frameRows    []roomRow
	hasFrameRows bool

	// jump is a message to select once the timeline contains it. See jumpTarget.
	jump jumpTarget

	// chord is the key sequence in progress; set only where keys are commands, and ended by any key
	// that cannot continue it.
	chord []string
	// keys resolves a keypress to an action per mode; the `?` overlay is generated from it.
	keys keymap
	// reader is the read-and-dismiss overlay (help, why, …). See reader.go.
	reader readerState
}

// verifyState is the device-verification overlay; stage is the request prompt or SAS comparison.
type verifyState struct {
	active bool
	txnID  string
	stage  domain.VerificationKind
	// ours marks a verification this session requested: nothing to accept, only cancel.
	ours bool
	// person marks one with another person rather than this account's own sessions.
	person   bool
	from     string
	device   string
	emojis   []domain.SASEmoji
	decimals []int
	waiting  bool // an accept/confirm is in flight, awaiting the next step
}

// motionCount is the digits typed before a motion (count) and what the motion took (repeat,
// `12j`), kept apart so an abandoned count cannot multiply a later key.
type motionCount struct {
	count  int
	repeat int
}

type openedRoom struct {
	// wasUnread is the open room if it was unread when opened, keeping it in the unread band while read.
	wasUnread domain.RoomID
	// unreadFrom is the last read message at open time, a snapshot so the unread line does not walk
	// down as receipts move.
	unreadFrom domain.EventID
}

type oneTimeOffers struct {
	// dictionaries is the spelling-dictionary offer. See dictionaries.go.
	dictionaries dictionaryOffer
	// model is the local completion model offer. See completionmodel.go.
	model modelOffer
	// backupWarned is the backups folders kithd's warning was shown for this run. See
	// backupwarning.go.
	backupWarned map[string]bool
}

// resolvedIdentity is a merged person: group key, alias (empty = none) and optional pinned color.
type resolvedIdentity struct {
	key    string
	alias  string
	color  color.Color
	pinned bool
}

// New returns a Model wired to backend, using ctx for all backend calls.
func New(ctx context.Context, backend api.Backend, display config.Display, device config.DeviceDisplay) Model {
	// unread is shared with the rail's Unread filter, so it is never reassigned.
	unread := make(map[domain.RoomID]domain.Unread)
	mediaMode := startupMediaMode(device)
	reactScope := device.Reactions.Scope
	if reactScope == "" {
		reactScope = "room"
	}
	static, tone, tier := startupEmoji(device)
	// Validated at startup; an error here means a config built in code.
	source, _ := setup.UnreadSource(display.Unread)
	unreadLocal := source != config.UnreadNotifications
	// Naming and media are set by applyNaming/applyMedia below, as for every settings change.
	m := Model{
		backend:      backend,
		log:          logging.Discard(),
		ctx:          ctx,
		theme:        theme.New(theme.Default()),
		prefs:        startupPrefs(display, device, unreadLocal),
		unread:       unread,
		live:         newLiveActivity(),
		rows:         newThreadRows(),
		timeline:     timelineState{reactions: map[domain.EventID][]domain.Reaction{}},
		namedThreads: map[domain.EventID]bool{},
		glyphs: emojiState{
			skin:    tone,
			set:     newEmojiSet(tier, device.Emoji.Extra),
			orders:  map[domain.RoomID]emojiOrder{},
			scope:   reactScope,
			static:  static,
			palette: static,
		},
		pics: mediaState{
			mode:         mediaMode,
			graphics:     resolveGraphics(mediaMode),
			blocks:       resolveBlocks(device.Media.Detail),
			imageRows:    map[domain.EventID][]string{},
			imageLoading: map[domain.EventID]bool{},
		},
		keys:     newKeymap(config.DefaultKeys()),
		focus:    paneRail,
		derived:  newDerivedCache(),
		frames:   &frameClock{},
		receipts: receiptState{policy: readSettingsFrom(device)},
		// Tags arrive with the config (WithConfigFile): until then, the fallback row.
		rail: railState{cfg: display.Rail},
		st:   statusState{standing: "loading rooms…"},
		conf: configState{device: config.Device{Display: device, Keys: config.DefaultKeys()}},
	}
	m = m.applyNaming(display, device)
	return m.applyMedia(device.Media)
}

// startupEmoji resolves the react palette (toned), skin tone and emoji tier. Validated at
// startup, so errors fall back to defaults.
func startupEmoji(display config.DeviceDisplay) (static []string, tone string, tier string) {
	static = cappedStatic(display.Reactions.Static)
	tone, _ = setup.SkinTone(display.SkinTone)
	tier, _ = setup.EmojiTier(display.Emoji.Set)
	return toneEach(static, tone), tone, tier
}

// startupMediaMode resolves how attachments are drawn; an invalid mode (only from a config built
// in code) draws placeholders.
func startupMediaMode(device config.DeviceDisplay) string {
	mode, err := setup.MediaMode(device.Media.Mode)
	if err != nil {
		return mediaPlaceholder
	}
	return mode
}

// buildIdentities indexes each identity by its MXIDs. The alias (else the first MXID) is the
// shared color key; a valid color pins it.
func buildIdentities(ids []config.Identity) map[string]resolvedIdentity {
	out := make(map[string]resolvedIdentity)
	for i, id := range ids {
		ri := resolvedIdentity{key: setup.SenderKey(i, id), alias: id.Alias}
		if c, ok := theme.ParseColor(id.Color); ok {
			ri.color, ri.pinned = c, true
		}
		for _, mxid := range id.IDs {
			out[mxid] = ri
		}
	}
	return out
}

// buildRoomAliases indexes room display names by room ID (targets that are one).
func buildRoomAliases(names []config.DisplayName) map[domain.RoomID]string {
	out := make(map[domain.RoomID]string, len(names))
	for _, entry := range names {
		if entry.Name == "" || !domain.IsRoomID(entry.Target) {
			continue
		}
		out[domain.RoomID(entry.Target)] = entry.Name
	}
	return out
}

// buildThreadAliases indexes thread names by root event, skipping half-written entries.
func buildThreadAliases(names []config.DisplayName) map[domain.EventID]string {
	out := make(map[domain.EventID]string, len(names))
	for _, entry := range names {
		root, ok := strings.CutPrefix(entry.Target, config.NameTargetThread)
		if !ok || entry.Name == "" || root == "" {
			continue
		}
		out[domain.EventID(root)] = entry.Name
	}
	return out
}

// roomName is a room's label isolated for a sentence (see isolate); undrawn uses (folder names,
// config matches, sort keys) take roomLabel.
func (m Model) roomName(room domain.Room) string {
	return isolate(m.roomLabel(room))
}

// roomLabel is a room's logical-order label: alias, else name, first-named per its own space's
// rule when named after its members.
func (m Model) roomLabel(room domain.Room) string {
	return m.labeled(room, m.nameRuleIn(room.ID, m.ownSpace(room.ID), ""))
}

// roomLabelHere is roomLabel for a room-list row, using the viewed space's rule so a column is
// uniform. See firstNameOnlyHere.
func (m Model) roomLabelHere(room domain.Room) string {
	return m.labeled(room, m.nameRuleIn(room.ID, m.listedSpace(room.ID), ""))
}

// labeled applies an alias, else rule-based shortening of a room named after its members.
func (m Model) labeled(room domain.Room, rule nameRule) string {
	if alias, ok := m.prefs.roomAliases[room.ID]; ok {
		return alias
	}
	name := m.byNumber(room.DisplayName())
	if short, ok := rule.within(name, room.Members); ok {
		return short
	}
	return name
}

// shortenByMembers first-names each member within the name, only if the name is entirely member
// names plus list punctuation. Longest members match first so overlapping names are not
// partially replaced.
func shortenByMembers(name string, members []string) (string, bool) {
	ordered := append([]string(nil), members...)
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })

	shortened, residue, matched := name, name, false
	for _, mem := range ordered {
		if mem == "" || !strings.Contains(residue, mem) {
			continue
		}
		matched = true
		shortened = strings.Replace(shortened, mem, firstName(mem), 1)
		residue = strings.Replace(residue, mem, "", 1)
	}
	if !matched || peopleNameResidue(residue) != "" {
		return name, false
	}
	return shortened, true
}

// peopleNameResidue is what remains after removing member names and list punctuation (",",
// "and", "N others"); non-empty means the name is a title.
func peopleNameResidue(s string) string {
	fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
	kept := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		if fields[i] == "and" {
			continue
		}
		// Drop a trailing "N others"/"N other" count from FormatHeroes.
		if isAllDigits(fields[i]) && i+1 < len(fields) &&
			(fields[i+1] == "others" || fields[i+1] == "other") {
			i++
			continue
		}
		kept = append(kept, fields[i])
	}
	return strings.Join(kept, " ")
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Init renders from the cache, starts background refreshes and the sync streams.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadRoomsCmd(), m.refreshRoomsCmd(),
		m.loadSpacesCmd(), m.refreshSpacesCmd(),
		m.loadUnreadCmd(), m.loadInvitesCmd(), m.loadRailCmd(),
		m.startSyncCmd(), m.listenCmd(), m.listenVerifyCmd(), m.listenUnreadCmd(),
		m.listenReactionsCmd(), m.listenInvitesCmd(), m.listenActivityCmd(),
		m.listenFollowCmd(), m.listenChangesCmd(), m.listenConfigCmd(),
		m.loadDraftsCmd(),
		m.loadVerdictsCmd(), m.loadAccountStatesCmd(), m.loadBackupWarningCmd(), m.loadHeldCmd(),
		m.readDNDCmd(), m.pollTickCmd(), m.refusalsCmd(),
		m.listenAttachedCmd(),
		m.lastMessagesCmd(),
		m.loadSelvesCmd(),
		m.loadAccountsCmd(),
		m.checkCommandSecretsCmd(),
	)
}

// Update routes a message to its handler, then runs the steps every state change needs.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.route(msg)
	next = next.notedArrival()
	cmds := []tea.Cmd{cmd}
	// Each arm* step compares state once per message instead of hooking every place the composer
	// text or status changes. tea.Batch drops nil commands.
	for _, arm := range []func(Model) (Model, tea.Cmd){
		Model.armStatusSweep, Model.armSpellCheck, Model.armCompletion, Model.armModelAsk,
	} {
		var c tea.Cmd
		next, c = arm(next)
		cmds = append(cmds, c)
	}
	next = next.armPhrases()
	var c tea.Cmd
	next, c = next.armDraftSave()
	cmds = append(cmds, c)
	next, c = next.loadQuotes()
	cmds = append(cmds, c)
	next, c = next.setAsideDeleted()
	cmds = append(cmds, c)
	next, c = next.armPresence(msg)
	cmds = append(cmds, c)
	if next.pics.graphics != graphicsNone {
		next, c = next.loadInlineImages()
		cmds = append(cmds, c)
	}
	// Settle the timeline caches here, not in View (rendering only reads), after every step that can
	// change what they read.
	next = next.primeTimeline()
	// Last: the cache is now final for exactly this Model (see View).
	if next.frames != nil {
		next.frame = next.frames.stamp()
	}
	return next, tea.Batch(cmds...)
}

// route dispatches to the mode-specific handlers.
func (m Model) route(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.handleResize(msg)
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case tea.MouseWheelMsg:
		return m.handleMouseWheel(msg)
	case tea.PasteMsg:
		// A bracketed paste arrives as one message.
		return m.handlePaste(msg.Content)
	case tea.ClipboardMsg:
		// The terminal's answer to ctrl+v's clipboard request.
		return m.handlePaste(msg.Content)
	default:
		return m.handleDataMsg(msg)
	}
}

// notedArrival records the open room in the jumplist whenever the timeline has focus, covering
// every way of opening a room. Idempotent.
func (m Model) notedArrival() Model {
	if m.focus != paneTimeline || m.openRoom == "" {
		return m
	}
	m.jumps = m.jumps.arrived(m.openRoom)
	return m
}

// handleDataMsg routes backend and command results to their handlers.
func (m Model) handleDataMsg(msg tea.Msg) (Model, tea.Cmd) {
	if mdl, cmd, handled := m.handleRoomListMsg(msg); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.handleAppMsg(msg); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.handlePeopleViewsMsg(msg); handled {
		return mdl, cmd
	}
	return m.handleContentMsg(msg)
}

// handleAppMsg handles outcomes of actions done for the user: settings written, links opened,
// the sync loop ending.
func (m Model) handleAppMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	if mdl, cmd, handled := m.handleComposeMsg(msg); handled {
		return mdl, cmd, true
	}
	switch msg := msg.(type) {
	case spaceFiledMsg:
		return answered(m.handleSpaceFiled(msg))
	case memberChangedMsg:
		return answered(m.handleMemberChanged(msg))
	case roomCreatedMsg, chatOffersMsg:
		return answered(m.handleCreating(msg))
	case configCheckedMsg, configSavedMsg, configNewsMsg, deviceSavedMsg, configConflictsMsg:
		return answered(m.handleConfigNews(msg))
	case loginMsg, loginNetworksMsg, insteadFailedMsg, importNetworksMsg, importPreviewMsg, importedMsg,
		exportChosenMsg, exportReadMsg, exportSendersMsg, chatImportedMsg:
		return answered(m.handleAccounts(msg))
	case dndMsg:
		return answered(m.handleDND(msg))
	case markedReadMsg:
		return answered(m.handleMarkedRead(msg))
	case markedUnreadMsg:
		return answered(m.handleMarkedUnread(msg))
	case archivedMsg:
		return answered(m.handleArchived(msg))
	case roomThreadsMsg:
		return answered(m.handleRoomThreads(msg))
	case threadNamedMsg:
		return answered(m.handleThreadNamed(msg))
	case threadPageMsg:
		return answered(m.handleThreadPage(msg))
	case openedMsg:
		return m.sayFailure("could not open the link: ", msg.err), nil, true
	case focusedMsg:
		// The link opened; only raising the browser failed.
		return m.sayFailure("opened it, but could not go to the browser: ", msg.err), nil, true
	case attachedMsg:
		return answered(m.handleAttached(msg))
	case syncEndedMsg:
		return answered(m.handleSyncEnded(msg))
	default:
		if mdl, cmd, handled := m.handleAttachmentMsg(msg); handled {
			return mdl, cmd, true
		}
		return m.handleHousekeepingMsg(msg)
	}
}

// sayFailure reports err after prefix, and does nothing for a nil err.
func (m Model) sayFailure(prefix string, err error) Model {
	if err == nil {
		return m
	}
	m.logErr(slog.LevelWarn, strings.TrimSuffix(strings.TrimSpace(prefix), ":"), err)
	return m.say(prefix + err.Error())
}

// handleComposeMsg handles results about writing: external editor, colors, commands, schedules, spelling.
func (m Model) handleComposeMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case externalEditMsg:
		return answered(m.handleExternalEdit(msg))
	case readTimerMsg:
		return answered(m.handleReadTimer(msg))
	case senderSlotsMsg:
		return answered(m.handleSenderSlots(msg))
	case userCommandsMsg:
		return answered(m.handleUserCommands(msg))
	case secretsKeptMsg:
		return answered(m.handleSecretsKept(msg))
	case commandSecretsMsg:
		return answered(m.handleCommandSecrets(msg))
	case scheduledMsg:
		return answered(m.handleScheduled(msg))
	case scheduleDoneMsg:
		return answered(m.handleScheduleDone(msg))
	case queuedUnsentMsg:
		return answered(m.handleQueuedUnsent(msg))
	case spellTickMsg:
		return answered(m.handleSpellTick(msg))
	case spellCheckedMsg:
		return answered(m.handleSpellChecked(msg))
	case spellLearnedMsg:
		return answered(m.handleSpellLearned(msg))
	case spellBeforeSendMsg:
		return answered(m.handleSpellBeforeSend(msg))
	default:
		if next, cmd, ok := m.handleMatrixFeatureMsg(msg); ok {
			return next, cmd, true
		}
		return m.handleAssistMsg(msg)
	}
}

// handleMatrixFeatureMsg handles messages from the Matrix-specific features
// (ignore list, raw event source, public rooms, knocking, poll creation). Kept
// out of handleComposeMsg so each stays under the per-function statement budget.
func (m Model) handleMatrixFeatureMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case ignoredLoadedMsg:
		return answered(m.handleIgnoredLoaded(msg))
	case ignoredChangedMsg:
		return answered(m.handleIgnoredChanged(msg))
	case sourceLoadedMsg:
		return answered(m.handleSourceLoaded(msg))
	case publicRoomsLoadedMsg:
		return answered(m.handlePublicRoomsLoaded(msg))
	case publicRoomJoinedMsg:
		return answered(m.handlePublicRoomJoined(msg))
	case knockedMsg:
		return answered(m.handleKnocked(msg))
	case pollCreatedMsg:
		return answered(m.handlePollCreated(msg))
	case blockedChangedMsg:
		return answered(m.handleBlockedChanged(msg))
	default:
		return m, nil, false
	}
}

// handleAssistMsg handles writing aids and drafts: completion, the language model, filter moves and drafts.
func (m Model) handleAssistMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case assistTickMsg:
		return answered(m.handleAssistTick(msg))
	case assistDoneMsg:
		return answered(m.handleAssistDone(msg))
	case draftTickMsg:
		return answered(m.handleDraftTick(msg))
	case draftSavedMsg:
		return answered(m.handleDraftSaved(msg))
	case verdictsLoadedMsg:
		return answered(m.handleVerdictsLoaded(msg))
	case personVerdictsLoadedMsg:
		return answered(m.handlePersonVerdictsLoaded(msg))
	case rescannedMsg:
		return answered(m.handleRescanned(msg))
	case verdictsWrittenMsg:
		return answered(m.handleVerdictsWritten(msg))
	case draftsLoadedMsg:
		return answered(m.handleDraftsLoaded(msg))
	case playerControlMsg:
		return answered(m.handlePlayerControl(msg))
	case draftFileMsg:
		return answered(m.handleDraftFile(msg))
	case quitNowMsg:
		return answered(m, tea.Quit)
	case summaryMsg:
		return answered(m.handleSummary(msg))
	case todoMsg:
		return answered(m.handleTodo(msg))
	case modelPreviewMsg:
		return answered(m.handleModelPreview(msg))
	case modelTickMsg:
		return answered(m.handleModelTick(msg))
	case modelDoneMsg:
		return answered(m.handleModelDone(msg))
	default:
		return m, nil, false
	}
}

// handleAttachmentMsg handles file results: chosen, sent, saved, viewed, played.
func (m Model) handleAttachmentMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case fileChosenMsg:
		return answered(m.handleFileChosen(msg))
	case folderChosenMsg:
		return answered(m.handleFolderChosen(msg))
	case iconPictureChosenMsg, iconPictureSavedMsg:
		return answered(m.handleIconPicture(msg))
	case attachSentMsg:
		return answered(m.handleAttachSent(msg))
	case exportedMsg:
		return answered(m.handleExported(msg))
	case downloadedMsg:
		return answered(m.handleDownloaded(msg))
	case mediaViewedMsg:
		return answered(m.handleMediaViewed(msg))
	case handedOffMsg:
		return answered(m.handleHandedOff(msg))
	case audioReadyMsg:
		return answered(m.handleAudioReady(msg))
	default:
		return m, nil, false
	}
}

// handleHousekeepingMsg handles the client's own timers and records, and raising its
// window.
func (m Model) handleHousekeepingMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case raisedMsg:
		// The link was followed; only bringing this window forward failed.
		return m.sayFailure("followed the link, but could not raise this window: ", msg.err), nil, true
	case statusTickMsg:
		return answered(m.handleStatusTick())
	case refusalsMsg:
		return answered(m.handleRefusals(msg))
	case emojiScoresMsg:
		return answered(m.handleEmojiScores(msg))
	case pollTickMsg:
		return answered(m.handlePollTick())
	case accountStatesMsg:
		return answered(m.handleAccountStates(msg))
	case backupWarningMsg:
		return answered(m.handleBackupWarning(msg))
	case heldMsg:
		m.link.heldSince = msg.since
		return answered(m, nil)
	case playerTickMsg:
		// Forces the repaint that moves the playback bar.
		return answered(m.handlePlayerTick())
	case playerCloseMsg:
		// One-shot at the end of a note.
		return answered(m.handlePlayerClose(msg))
	case profileSwitchedMsg:
		return answered(m.handleProfileSwitched(msg))
	default:
		return m, nil, false
	}
}

// handleRoomListMsg handles messages that reshape the room list and the rail.
func (m Model) handleRoomListMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case activityMsg:
		return answered(m.handleActivity(msg))
	case railMsg:
		return answered(m.handleRail(msg))
	case roomsMsg:
		return answered(m.handleRoomsThenOffer(msg))
	case verifyStartedMsg:
		return answered(m.handleVerifyStarted(msg))
	case dictionaryOfferMsg:
		return answered(m.handleDictionaryOffer(msg))
	case modelOfferMsg:
		return answered(m.handleModelOffer(msg))
	case modelInstalledMsg:
		return answered(m.handleModelInstalled(msg))
	case frequenciesInstalledMsg:
		return answered(m.handleFrequenciesInstalled(msg))
	case dictionariesInstalledMsg:
		return answered(m.handleDictionariesInstalled(msg))
	case spacesMsg:
		return answered(m.handleSpaces(msg))
	case unreadMsg:
		return answered(m.handleUnread(msg))
	case unreadUpdateMsg:
		return answered(m.handleUnreadUpdate(msg))
	case invitesMsg, inviteUpdateMsg, invitesRenamedMsg:
		return answered(m.handleInvitesMsg(msg))
	case searchResultsMsg:
		return answered(m.handleSearchResults(msg))
	case membersMsg:
		return answered(m.handleMembers(msg))
	case joinedMsg:
		return answered(m.handleJoined(msg))
	case leftMsg, spaceLeftMsg, signedOutMsg:
		return answered(m.handleLeaving(msg))
	default:
		return m, nil, false
	}
}

// handleRoomsThenOffer handles the room list and, on the first one, starts the one-time offers.
// A list asked before the last profile switch landed is not its rooms.
func (m Model) handleRoomsThenOffer(msg roomsMsg) (Model, tea.Cmd) {
	if msg.switches != m.profiles.switches {
		return m, nil
	}
	was, name := m.openRoom, m.namedRoom(m.openRoom)
	next, cmd := m.handleRooms(msg)
	if msg.err == nil {
		next = next.profileListRead(was, name, true, false)
	}
	next, offer := next.maybeOfferDictionaries()
	next, selves := next.selvesAfterRooms(msg.rooms)
	next, fields := next.refreshFieldMembers()
	next, cards := next.loadCards(false, "")
	return next, tea.Batch(cmd, offer, selves, next.directoryCmd(), fields, cards)
}

// handleSideMsg handles account-wide loads, verification, and reactions and images on shown
// messages.
func (m Model) handleSideMsg(msg tea.Msg) (Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case directCandidatesMsg:
		return answered(m.handleDirectCandidates(msg))
	case directoryMsg:
		return answered(m.handleDirectory(msg))
	case namedMsg:
		return answered(m.handleNamed(msg))
	case selvesMsg:
		return answered(m.handleSelves(msg))
	case personCardMsg:
		return answered(m.handlePersonCard(msg))
	case personKeysMsg:
		return answered(m.handlePersonKeys(msg))
	case personWrittenMsg:
		return answered(m.handlePersonWritten(msg))
	case roomPersonMsg:
		return answered(m.handleRoomPerson(msg))
	case pollVotersMsg:
		return answered(m.handlePollVoters(msg))
	case cardsMsg:
		return answered(m.handleCards(msg))
	case fieldMembersMsg:
		return answered(m.handleFieldMembers(msg))
	case cardRoomsMsg:
		return answered(m.handleCardRooms(msg))
	case searchSendersMsg:
		return answered(m.handleSearchSenders(msg))
	case lastMessagesMsg:
		return answered(m.handleLastMessages(msg))
	case verifyMsg:
		return answered(m.handleVerify(msg))
	case verifyFailedMsg:
		return answered(m.handleVerifyFailed(msg))
	case cachedReactionsMsg:
		return answered(m.handleCachedReactions(msg))
	case reactionUpdateMsg:
		return answered(m.handleReactionUpdate(msg))
	case imageLoadedMsg:
		return answered(m.handleImageLoaded(msg))
	}
	return m, nil, false
}

// handleContentMsg handles messages about the open room's contents, plus verification.
func (m Model) handleContentMsg(msg tea.Msg) (Model, tea.Cmd) {
	if mdl, cmd, handled := m.handleStarMsg(msg); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.handleSideMsg(msg); handled {
		return mdl, cmd
	}
	switch msg := msg.(type) {
	case incomingMsg:
		return m.handleIncoming(msg)
	case timelineMsg:
		return m.handleTimeline(msg)
	case cachedTimelineMsg:
		return m.handleCachedTimeline(msg)
	case votedMsg:
		return m.handleVoted(msg)
	case fetchedQuoteMsg:
		return m.handleFetchedQuote(msg)
	case fetchedEventMsg:
		return m.handleFetchedEvent(msg)
	case followMsg, followedMsg, linkResolvedMsg, accountsPickedMsg, accountListMsg:
		return m.handleLinking(msg)
	case changedMsg:
		return m.handleChanged(msg)
	case historyMsg:
		return m.handleHistory(msg)
	case commandRanMsg:
		return m.handleCommandRan(msg)
	case roomLoadMsg:
		return m.handleRoomLoad(msg)
	case redactedMsg:
		return m.handleRedacted(msg)
	case editedMsg:
		return m.handleEdited(msg)
	case sentMsg:
		return m.handleSent(msg)
	case reactionSentMsg:
		return m.handleReactionSent(msg)
	case receiptSentMsg:
		return m.handleReceiptSent(msg)
	default:
		return m, nil
	}
}

// firstKey handles keys checked before anything can capture one: interrupt quits from any mode,
// and paste requests the terminal's clipboard (for terminals that pass the key through).
func (m Model) firstKey(key tea.KeyPressMsg) (tea.Cmd, bool) {
	switch m.keys.lookup(key.String(), scopeGlobal) {
	case actInterrupt:
		return tea.Quit, true
	case actPaste:
		return tea.ReadClipboard, true
	}
	return nil, false
}

func (m Model) handleKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	if cmd, handled := m.firstKey(key); handled {
		return m, cmd
	}
	if mdl, cmd, captured := m.handleCapturedKey(key); captured {
		return mdl, cmd
	}
	// The completion popup is asked before global bindings so it can shadow them (ctrl+n).
	if m.completion.active {
		if mdl, cmd, handled := m.handleCompletionKey(key); handled {
			return mdl, cmd
		}
	}
	// The correction walk owns the keyboard while up.
	if m.walk.active {
		return m.handleSpellWalkKey(key)
	}
	// An open chooser owns the keyboard.
	if m.picker.active() {
		if mdl, cmd, handled := m.handlePickerKey(key); handled {
			return mdl, cmd
		}
		return m, nil
	}
	// Chords and counts only where keys are commands, never while typing.
	press := key.String()
	if !m.typing() {
		var waiting bool
		m, press, waiting = m.advanceChord(press)
		if waiting {
			return m, nil
		}
		// A count, checked after chords so a sequence bound to a digit wins.
		if n, ok := countDigit(press, m.motion.count); ok {
			m.motion.count = n
			return m.say(strconv.Itoa(n)), nil
		}
		m.motion.repeat, m.motion.count = m.motion.count, 0
	}
	if mdl, cmd, handled := m.globalKey(key); handled {
		return mdl, cmd
	}
	// Place and script bindings come after the action scopes, so they cannot shadow built-ins.
	if mdl, cmd, handled := m.jumpKey(press); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.tagKey(press); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.scriptKey(press); handled {
		return mdl, cmd
	}
	switch m.focus {
	case paneRail:
		return m.handleRailKey(press)
	case paneRooms:
		return m.handleRoomsKey(press)
	case paneTimeline:
		return m.handleTimelineKey(key, press)
	default:
		return m, nil
	}
}

// globalKey handles bindings live in every mode, typing included (so none produce text).
func (m Model) globalKey(key tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	switch m.keys.lookup(key.String(), scopeGlobal) {
	case actFocusNext:
		return m.moveFocus(1)
	case actFocusPrev:
		return m.moveFocus(-1)
	case actFocusRail:
		return m.focusOn(paneRail, false)
	case actFocusRooms:
		return m.focusOn(paneRooms, false)
	case actFocusTimeline:
		return m.focusOn(paneTimeline, false)
	case actFocusComposer:
		return m.focusOn(paneTimeline, true)
	case actToggleDND:
		return answered(m.toggleDND())
	case actToggleMute:
		return answered(m.toggleMute())
	case actJumpTo:
		return answered(m.openJump())
	case actJumpBack:
		return answered(m.jumpBack())
	case actJumpForward:
		return answered(m.jumpForward())
	case actRedraw:
		return m, repaint(), true
	}
	return m, nil, false
}

// handleCapturedKey gives the key to whatever owns the keyboard (overlay, pending question,
// open prompt); captured is false when nothing does.
func (m Model) handleCapturedKey(key tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	switch {
	// Any key closes the explanation.
	case m.reader.showing(readerWhy):
		return answered(m.handleWhyKey(key))
	// The help overlay captures everything while it's up, as does verification.
	case m.reader.showing(readerAsk), m.reader.showing(readerSummary),
		m.reader.showing(readerTodo), m.reader.showing(readerTopic),
		m.reader.showing(readerScript), m.reader.showing(readerSource),
		m.reader.showing(readerHelp):
		return answered(m.handleHelpKey(key))
	case m.verify.active:
		return answered(m.handleVerifyKey(key))
	// A pending confirmation captures the keyboard so it is not answered by accident later.
	case m.confirm.active():
		return answered(m.handleConfirmKey(key))
	case m.prompt.active():
		return answered(m.handlePromptKey(key))
	// While the daemon signs in, the pane is the sign-in's; the cancel key cancels it, and
	// submit takes the other way a QR code offers.
	case m.login.stage == loginWorking:
		return answered(m.handleLoginKey(key))
	}
	return m, nil, false
}

// moveFocus moves focus one pane left or right, stopping at the ends and reporting false there
// so tab falls through to the composer's completion.
func (m Model) moveFocus(delta int) (Model, tea.Cmd, bool) {
	next := m.focus + pane(delta)
	if next < 0 || next >= paneCount {
		return m, nil, false
	}
	m.focus = next
	m.compose = m.compose.left()
	return m, nil, true
}

// focusOn moves focus straight to a pane, as the pane keys ask; write puts the open room's
// composer in insert mode, as the insert key does, and does nothing with no room open. Every
// pane is always on screen, so none needs showing first.
func (m Model) focusOn(p pane, write bool) (Model, tea.Cmd, bool) {
	if write && m.openRoom == "" {
		return m, nil, true
	}
	m.focus = p
	m.compose = m.compose.left()
	m.compose.insertMode = write
	return m, nil, true
}

// handleHelpKey scrolls the reader overlays; help, quit and back close them. Keys resolve as
// sequences too ("gg"). In help, search narrows the list (handleHelpFilterKey), and back clears
// a filter before closing.
func (m Model) handleHelpKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	help := m.reader.showing(readerHelp)
	if help && m.reader.filtering {
		return m.handleHelpFilterKey(key)
	}
	m, seq, waiting := m.advanceChordIn(key.String(), scopeCommand, scopeNav)
	if waiting {
		return m, nil
	}
	switch act := m.keys.lookup(seq, scopeCommand, scopeNav); act {
	case actBack:
		if help && m.reader.filter != "" {
			m = m.store(fieldHelpFilter, newEditor(""))
			return m, nil
		}
		m.reader = m.reader.closed()
	case actHelp, actQuit:
		m.reader = m.reader.closed()
	case actSearchRoom, actSearchAll:
		if help {
			m.reader.filtering = true
		}
	default:
		// The overlay is a plain scrolled list; its end is past everything in it.
		if delta, ok := navDelta(act, m.take(), m.helpRows(), len(m.readerContent())); ok {
			m = m.scrollHelp(m.reader.scroll + delta)
		}
	}
	return m, nil
}

// handleHelpFilterKey types the help filter: text narrows as typed, submit keeps it and returns
// keys to scrolling, cancel drops it.
func (m Model) handleHelpFilterKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	if text := key.Text; text != "" {
		return m.store(fieldHelpFilter, m.editorFor(fieldHelpFilter).insert(text)), nil
	}
	switch m.keys.lookup(key.String(), scopePrompt) {
	case actSubmit:
		m.reader.filtering = false
		return m, nil
	case actCancel:
		m = m.store(fieldHelpFilter, newEditor(""))
		m.reader.filtering = false
		return m, nil
	}
	if ed, ok := m.editorFor(fieldHelpFilter).editTail(key, m.keys); ok {
		return m.store(fieldHelpFilter, ed), nil
	}
	return m, nil
}

// scrollHelp clamps the open reader's scroll to its own content length.
func (m Model) scrollHelp(want int) Model {
	m.reader = m.reader.scrolledTo(want, len(m.readerContent())-m.helpRows())
	return m
}

// commandAction handles actions that mean the same in every pane; handled is false for
// pane-specific ones.
func (m Model) commandAction(act action) (Model, tea.Cmd, bool) {
	// Player keys first: the bar is on screen from every pane.
	if mdl, cmd, handled := m.playerAction(act); handled {
		return mdl, cmd, true
	}
	switch act {
	case actQuit:
		// Flush the open room's colors (no room boundary follows quit), then pending drafts.
		mdl, cmd := m.quitAfterDrafts(m.flushSenderSlots())
		return mdl, cmd, true
	case actHelp:
		m.reader = m.reader.opening(readerHelp)
		return m, nil, true
	case actSettings:
		return answered(m.openSettings())
	case actProfile:
		return answered(m.openProfiles())
	case actCommand:
		return answered(m.openCommandLine())
	case actSearchRoom:
		return answered(m.openSearch(false))
	case actSearchAll:
		return answered(m.openSearch(true))
	case actMentions:
		return answered(m.openMentions())
	case actFiles:
		return answered(m.openFiles(false))
	}
	return m, nil, false
}

// handleRailKey moves between rail groups; the rail is leftmost, so there is no back.
func (m Model) handleRailKey(press string) (Model, tea.Cmd) {
	act := m.keys.lookup(press, m.withPlayerScope(scopeRail, scopeNav, scopeCommand)...)
	if mdl, cmd, handled := m.commandAction(act); handled {
		return mdl, cmd
	}
	switch act {
	case actName:
		return m.renameGroup()
	case actNotifyRule:
		return m.openRuleForGroup()
	case actMarkRead:
		return m.askMarkGroupRead()
	case actLeave:
		return m.askLeaveGroup()
	case actEditPlace:
		if page, ok := m.openPlaceUnderCursor(); ok {
			return page, nil
		}
		return m.say("only a space or a tag has a settings page"), nil
	case actUp:
		if next, moved := m.rail.moved(-m.take()); moved {
			m.rail = next
			return m.selectGroup()
		}
	case actDown:
		if next, moved := m.rail.moved(m.take()); moved {
			m.rail = next
			return m.selectGroup()
		}
	case actSelectOldest, actScrollOldest, actSelectNewest, actScrollNewest:
		return m.railEnd(act)
	case actOpen:
		m.focus = paneRooms
	}
	return m, nil
}

// roomStandingAction handles room-list keys that change how a room stands: unread state,
// spaces, archive, pin and sort order.
func (m Model) roomStandingAction(act action) (Model, tea.Cmd, bool) {
	switch act {
	case actToggleUnreadFirst:
		return answered(m.toggleSortKey(domain.SortUnread))
	case actToggleMentionsFirst:
		return answered(m.toggleSortKey(domain.SortMentions))
	case actToggleDraftsFirst:
		return answered(m.toggleSortKey(domain.SortDrafts))
	case actSortRecent:
		// Name as the tie-break, like the default chain.
		return answered(m.setRoomOrder(domain.SortRecent, domain.SortName))
	case actSortAlpha:
		return answered(m.setRoomOrder(domain.SortName))
	case actMarkRead:
		// A thread row gets a thread receipt.
		if row, ok := m.selectedRow(); ok && row.isThread() {
			return answered(m.markThreadRowRead(row))
		}
		return answered(m.markRoomRead())
	case actMarkAllRead:
		return answered(m.markRoomAndThreadsRead())
	case actMarkUnread:
		return answered(m.toggleRoomUnread())
	case actSpaces:
		return answered(m.openSpacePicker())
	case actInvite:
		return answered(m.openInvite())
	case actToggleArchived:
		return answered(m.toggleArchived())
	case actPerson:
		return answered(m.personOfRoom())
	}
	return m, nil, false
}

// roomThreadAction handles room-list keys about threads: naming a thread row, listing the room's threads.
func (m Model) roomThreadAction(act action) (Model, tea.Cmd, bool) {
	// Only the naming keys need the cursor's row; building it for every key was too slow in a large
	// room list.
	thread := func() (domain.EventID, bool) {
		row, ok := m.selectedRow()
		return row.thread.Root, ok && row.isThread()
	}
	switch act {
	case actName:
		if root, onThread := thread(); onThread {
			return answered(m.renameThread(root))
		}
		return answered(m.renameRoom())
	case actRenameThread:
		// The chord names only threads; `a` names whichever row is selected.
		if root, onThread := thread(); onThread {
			return answered(m.renameThread(root))
		}
		return m, nil, true
	case actListThreads:
		return answered(m.listRoomThreads())
	case actFoldThreads:
		return answered(m.toggleThreadsFold())
	}
	return m, nil, false
}

// handleRoomsKey drives the room list; the rooms scope is consulted first so its keys win over
// navigation.
func (m Model) handleRoomsKey(press string) (Model, tea.Cmd) {
	if m.showingTagPeople() {
		return m.handleTagPeopleKey(press)
	}
	act := m.keys.lookup(press, m.withPlayerScope(scopeRooms, scopeNav, scopeCommand)...)
	if mdl, cmd, handled := m.commandAction(act); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.roomStandingAction(act); handled {
		return mdl, cmd
	}
	if mdl, cmd, handled := m.roomThreadAction(act); handled {
		return mdl, cmd
	}
	switch act {
	case actAccept:
		return m.acceptInvite()
	case actReject:
		return m.askReject()
	case actShowPeople:
		return m.openPeopleForRoom()
	case actTagPeople:
		return m.toggleTagPeople()
	case actSaid:
		return m.saidOfRoom()
	case actViewMedia:
		return m.viewMedia()
	case actNotifyRule:
		return m.openRuleForRoom()
	case actJoin:
		return m.openPrompt(promptJoin), nil
	case actLeave:
		return m.askLeave()
	case actUp:
		return m.stepRows(m.take(), -1)
	case actDown:
		return m.stepRows(m.take(), 1)
	case actSelectOldest, actScrollOldest, actSelectNewest, actScrollNewest:
		return m.rowEnd(act)
	case actOpen:
		return m.openSelectedRoom()
	case actBack:
		m.focus = paneRail
	}
	return m, nil
}

// rowEnd answers gg and G in the room list: with a count, that row (`12G`).
func (m Model) rowEnd(act action) (Model, tea.Cmd) {
	if n := m.take(); n > 1 {
		return m.gotoRow(n)
	}
	if act == actSelectNewest || act == actScrollNewest {
		return m.gotoLastRow()
	}
	return m.gotoRow(1)
}

// railEnd answers gg and G in the rail: the ends, or with a count that group.
func (m Model) railEnd(act action) (Model, tea.Cmd) {
	n := m.take()
	target := n
	switch {
	case n > 1:
	case act == actSelectNewest || act == actScrollNewest:
		target = len(m.rail.groups)
	default:
		target = 1
	}
	next, moved := m.rail.went(target)
	if !moved {
		return m, nil
	}
	m.rail = next
	return m.selectGroup()
}

// openSelectedRoom moves into the open room's timeline: focus, mode, read receipt and backfill.
func (m Model) openSelectedRoom() (Model, tea.Cmd) {
	// An invitation has no timeline; its decision pane is already shown.
	if room, ok := m.currentRoom(); ok && room.IsInvite() {
		return m, nil
	}
	// A thread row opens its thread; the overflow row lists the threads it counted.
	if row, ok := m.selectedRow(); ok && row.isThread() {
		return m.openSelectedThread(row.thread.Root)
	} else if ok && row.more > 0 {
		return m.expandThreads(), nil
	}
	m.focus = paneTimeline
	// display.open_in_insert_mode decides the starting mode.
	m.compose.insertMode, m.compose.reacting = m.prefs.openInsert, false
	// Enter issues the armed loads now; bumping loadArmed drops the pending timer.
	m.loadArmed++
	loadNow := m.loadRoomCmd(m.openRoom)

	// Opening reads the room, then backfills the full history in the background.
	var readCmd tea.Cmd
	m, readCmd = m.markRead()
	if !m.timeline.hist.atStart {
		m.timeline.hist.backfilling = true
		mdl, loadCmd := m.loadOlder()
		return mdl, tea.Batch(readCmd, loadCmd, loadNow)
	}
	return m, tea.Batch(readCmd, loadNow)
}

// handleTimelineKey dispatches by the timeline's mode.
func (m Model) handleTimelineKey(key tea.KeyPressMsg, press string) (Model, tea.Cmd) {
	switch {
	case m.history.active():
		return m.handleHistoryKey(key)
	case m.said.open:
		return m.handleSaidKey(press)
	case m.search.active:
		return m.handleSearchKey(key)
	case m.compose.reacting:
		return m.handleReactKey(key)
	case m.compose.insertMode:
		return m.handleInsertKey(key)
	default:
		return m.handleNormalKey(press)
	}
}

// handleNormalKey drives the timeline as a message browser. The timeline scope is consulted
// first so its reply binding wins over nav's open.
func (m Model) handleNormalKey(press string) (Model, tea.Cmd) {
	act := m.keys.lookup(press, m.withPlayerScope(scopeTimeline, scopeNav, scopeCommand)...)
	if mdl, cmd, handled := m.timelineAction(act); handled {
		return mdl, cmd
	}
	return m.timelineMotion(act)
}

// threadAction handles thread keys: open, start, list, rename, and back, which closes a thread
// before leaving the pane.
func (m Model) threadAction(act action) (Model, tea.Cmd, bool) {
	switch act {
	case actBack:
		// Back climbs out of the thread first.
		if !m.thread.open() {
			return m, nil, false
		}
		return answered(m.closeThread())
	case actOpenThread:
		return answered(m.openThread())
	case actStartThread:
		return answered(m.startThread())
	case actListThreads:
		return answered(m.listThreads())
	case actRenameThread:
		return answered(m.renameThreadInView())
	}
	return m, nil, false
}

// timelineAction acts on the conversation; handled is false for motion, which timelineMotion takes.
func (m Model) timelineAction(act action) (Model, tea.Cmd, bool) {
	if mdl, cmd, handled := m.messageAction(act); handled {
		return mdl, cmd, true
	}
	if mdl, cmd, handled := m.commandAction(act); handled {
		return mdl, cmd, true
	}
	if mdl, cmd, handled := m.threadAction(act); handled {
		return mdl, cmd, true
	}
	switch act {
	case actBack:
		m.focus = paneRooms
	case actInsert:
		m.compose.insertMode = true
	case actOpenEmoji:
		// From the message cursor the palette reacts.
		return answered(m.openReactionPalette())
	case actReply:
		return answered(m.startReply())
	case actGoReply:
		return answered(m.goToReplied())
	case actRedact:
		return answered(m.askRedact())
	case actEdit:
		return answered(m.askEdit())
	case actReact:
		if _, ok := m.selectedMessage(); ok {
			m.compose = m.compose.startReacting()
		}
	case actNextMention:
		return answered(m.jumpMatch(1, mentionMatch))
	case actPrevMention:
		return answered(m.jumpMatch(-1, mentionMatch))
	case actNextAttachment:
		return answered(m.jumpMatch(1, attachmentMatch))
	case actPrevAttachment:
		return answered(m.jumpMatch(-1, attachmentMatch))
	default:
		return m, nil, false
	}
	return m, nil, true
}

// messageAction acts on the selected message.
func (m Model) messageAction(act action) (Model, tea.Cmd, bool) {
	switch act {
	case actName:
		return answered(m.openIdentityForSender())
	case actPerson:
		return answered(m.personOfSender())
	case actSaid:
		return answered(m.saidOfSender())
	case actNotifyRule:
		return answered(m.openRuleForSender())
	case actCopyText:
		return answered(m.copyMessageText())
	case actCopyURL, actOpenURL, actOpenURLFocus, actCopyCode:
		// Each takes a thing out of the message; see context.go.
		return answered(m.takeContext(act))
	case actTopic:
		return answered(m.openTopic())
	case actStar:
		return answered(m.toggleStar())
	case actSource:
		return answered(m.openEventSource())
	case actHistory:
		return answered(m.openHistory())
	case actVote:
		return answered(m.openVote())
	case actDownload:
		return answered(m.download())
	case actViewMedia:
		return answered(m.viewMedia())
	case actPlay:
		return answered(m.play())
	case actSaveAs:
		return answered(m.saveAs())
	default:
		return m, nil, false
	}
}

// timelineMotion moves the message cursor (in messages) and the viewport (in visual rows).
func (m Model) timelineMotion(act action) (Model, tea.Cmd) {
	// Paging moves the view; the cursor follows it on screen.
	if rows, ok := m.pageScroll(act); ok {
		return m.followScroll(m.scrollBy(rows))
	}
	switch act {
	case actDown:
		return m.moveSelection(m.take())
	case actUp:
		return m.moveSelection(-m.take())
	case actSelectOldest:
		return m.selectEnd(-1)
	case actSelectNewest:
		return m.selectEnd(1)
	case actExternalEdit:
		return m.openExternalEditor()
	case actReveal:
		return m.toggleReveal()
	case actShowMarked:
		return m.toggleMarkedShown()
	case actSpellWalk:
		return m.openSpellWalk()
	case actPrevDay:
		return m.jumpDay(m.take(), -1)
	case actNextDay:
		return m.jumpDay(m.take(), 1)
	case actScrollOldest:
		return m.jumpToStart()
	case actScrollNewest:
		return m.selectEnd(1)
	}
	return m, nil
}

// pageScroll is how far a paging action moves the view, in rows toward the oldest (the opposite
// sign to navDelta, since scroll counts up from the newest row). ok is false for non-paging
// actions.
func (m Model) pageScroll(act action) (int, bool) {
	switch act {
	case actPageUp, actPageDown, actHalfPageUp, actHalfPageDown:
		rows, _ := navDelta(act, 1, m.msgAreaRows(), 0)
		return -rows, true
	}
	return 0, false
}

// jumpToStart goes to the oldest message and keeps loading history to the real start (gg only
// reaches the oldest loaded).
func (m Model) jumpToStart() (Model, tea.Cmd) {
	m, selected := m.selectEnd(-1)
	m, backfill := m.backfillToStart()
	return m, tea.Batch(selected, backfill)
}

// handleInsertKey composes a message: text types at the caret, editing keys edit, send posts,
// cancel returns to the message cursor. Paging still works.
func (m Model) handleInsertKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	// Swap arrows first so every layer sees "forward" the same way in RTL text. See swapArrows.
	key = swapArrows(key, m.compose.input, m.editorFor(fieldComposer).at)
	if text := key.Text; text != "" {
		// Text always types, so no keymap can make a letter unreachable.
		m = m.store(fieldComposer, m.editorFor(fieldComposer).insert(text))
		return m.composerTyped(text)
	}
	switch m.keys.lookup(key.String(), scopeInsert) {
	case actCancel:
		m = m.cancelEdit() // and gives back whatever the composer held before it
		m.compose.insertMode = false
		m.compose.replyTo = "" // leaving insert cancels a pending reply
		m.compose.drafted = nil
		// Tell the room we stopped typing.
		var stop tea.Cmd
		m, stop = m.closeCompletion().stopTyping()
		return m, stop
	case actSend:
		return m.submit()
	case actNewline:
		// Enter never arrives as key.Text, so a newline is an action.
		m = m.store(fieldComposer, m.editorFor(fieldComposer).insert("\n"))
		return m.composerTyped("\n")
	case actAttach:
		return m.openAttach()
	case actExternalEdit:
		return m.openExternalEditor()
	case actCut:
		return m.cutDraft()
	case actOpenEmoji:
		// Mid-sentence the palette inserts.
		return m.openEmojiPalette()
	case actSpellWalk:
		return m.openSpellWalk()
	case actModelPreview:
		return m.openModelPreview()
	}
	return m.insertEditKey(key)
}

// insertEditKey handles non-command composer keys: completion, row motions, the line editor,
// then scrolling.
func (m Model) insertEditKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	// Completion keys first; they fall through when there is no suggestion.
	if mdl, cmd, ok := m.assistKey(key); ok {
		return mdl, cmd
	}
	// Rows are the composer's own motion: no other field wraps.
	switch m.keys.lookup(key.String(), scopeEdit) {
	case actEditRowUp:
		return m.moveComposerRow(-1)
	case actEditRowDown:
		return m.moveComposerRow(1)
	}
	// After the action lookup, so a binding there wins (ctrl+e means emoji.open here).
	if ed, ok := m.editorFor(fieldComposer).edit(key, m.keys); ok {
		m = m.store(fieldComposer, ed)
		return m.composerTyped("")
	}
	return m.scrollKey(key.String())
}

// scrollKey applies only bulk-scroll bindings, so text-entry modes can page the timeline without
// the nav scope claiming their keys.
func (m Model) scrollKey(key string) (Model, tea.Cmd) {
	act := m.keys.lookup(key, scopeNav)
	if rows, ok := m.pageScroll(act); ok {
		return m.scrollBy(rows)
	}
	switch act {
	case actScrollOldest:
		return m.scrollToStart()
	case actScrollNewest:
		m.timeline.scroll = 0
	}
	return m, nil
}

// handleReactKey drives the emoji prompt: a digit sends a palette pick, text builds a
// :shortcode: or emoji, send posts it, cancel closes.
func (m Model) handleReactKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	// A pick key reacts only while nothing is typed, so a :shortcode: can contain a digit.
	if m.compose.reactInput == "" {
		if n, ok := pickOf(m.keys.lookup(key.String(), scopeReact)); ok && n < len(m.glyphs.palette) {
			return m.sendReaction(m.glyphs.palette[n])
		}
	}
	if text := key.Text; text != "" {
		m = m.store(fieldReact, m.editorFor(fieldReact).insert(text))
		return m.reactionTyped(text)
	}
	switch m.keys.lookup(key.String(), scopeReact) {
	case actCancel:
		m.compose = m.compose.doneReacting()
		return m.closeCompletion(), nil
	case actSend:
		// A typed :shortcode: gets the configured tone; a pasted emoji is sent as-is.
		key, ok := m.resolveReaction(m.compose.reactInput)
		if !ok {
			// Keep the prompt open so the input can be corrected.
			return m.say(key), nil
		}
		return m.sendReaction(m.tone(key))
	}
	if ed, ok := m.editorFor(fieldReact).edit(key, m.keys); ok {
		m = m.store(fieldReact, ed)
		return m.reactionTyped("")
	}
	return m, nil
}

// sendReaction reacts to the selected message and closes the prompt; empty just closes.
func (m Model) sendReaction(reaction string) (Model, tea.Cmd) {
	msg, ok := m.selectedMessage()
	m.compose = m.compose.doneReacting()
	m = m.closeCompletion()
	if !ok || strings.TrimSpace(reaction) == "" {
		return m, nil
	}
	if m.refusesTones(m.roomProtocol()) {
		reaction = withoutTone(reaction) // the tone would only get it refused
	}
	m.glyphs.toned = tonedReaction{}
	if withoutTone(reaction) != reaction {
		m.glyphs.toned = tonedReaction{room: msg.RoomID, target: msg.ID, key: reaction}
	}
	m = m.say("reacting…")
	return m, m.sendReactionCmd(msg.RoomID, msg.ID, reaction)
}

// keepSelectionVisible moves the message cursor into the viewport after the view moved on its
// own, so the next arrow does not drag the view back.
func (m Model) keepSelectionVisible() Model {
	rows := m.msgAreaRows()
	from, to, ok := m.selectionRows()
	if !ok {
		return m
	}
	switch {
	case to <= m.timeline.scroll:
		// Below the bottom edge: take the newest message still on screen.
		if msg, found := m.messageAtRow(m.timeline.scroll); found {
			m.timeline.selected = msg.ID
		}
	case from >= m.timeline.scroll+rows:
		// Above the top edge: take the oldest message still on screen.
		if msg, found := m.messageAtRow(m.timeline.scroll + rows - 1); found {
			m.timeline.selected = msg.ID
		}
	}
	return m
}

// followScroll applies a view-only move, then brings the cursor into view.
func (m Model) followScroll(moved Model, cmd tea.Cmd) (Model, tea.Cmd) {
	return moved.keepSelectionVisible(), cmd
}

// scrollToStart pins the view to the oldest loaded row and backfills to the room start.
func (m Model) scrollToStart() (Model, tea.Cmd) {
	m.timeline.scroll = m.maxScroll()
	return m.backfillToStart()
}

// backfillToStart keeps loading history to the start. A thread pages one page at a time:
// backfilling is the room's mechanism and would pull the room's whole history.
func (m Model) backfillToStart() (Model, tea.Cmd) {
	if m.atStartHere() {
		return m, nil
	}
	if !m.thread.open() {
		m.timeline.hist.backfilling = true
	}
	return m.loadOlder()
}

// atStartHere reports whether the shown conversation (thread if open, else room) has no more
// history.
func (m Model) atStartHere() bool {
	if m.thread.open() {
		return m.thread.atStart
	}
	return m.timeline.hist.atStart
}

// resetSelection returns the timeline to normal mode with the newest message selected. The reply
// target belongs to the draft (stashDraft), not the cursor.
func (m Model) resetSelection() Model {
	m.compose = m.compose.left().doneReacting()
	m.timeline.selected = ""
	// A thread belongs to its room.
	m.thread = threadState{}
	return m
}

// selectedIndex is the selected message's position in what the pane shows, defaulting to the
// newest; -1 for an empty timeline.
func (m Model) selectedIndex() int {
	return indexIn(m.shownMessages(), m.timeline.selected)
}

// indexIn is selectedIndex over a message list already in hand.
func indexIn(msgs []domain.Message, selected domain.EventID) int {
	if len(msgs) == 0 {
		return -1
	}
	if selected != "" {
		for i := range msgs {
			if msgs[i].ID == selected {
				return i
			}
		}
	}
	return len(msgs) - 1
}

// selectedMessage returns the selected message; ok is false for an empty timeline.
func (m Model) selectedMessage() (domain.Message, bool) {
	msgs := m.shownMessages()
	if i := indexIn(msgs, m.timeline.selected); i >= 0 {
		return msgs[i], true
	}
	return domain.Message{}, false
}

// selectedID is the effective selected message ID (explicit, else the newest).
func (m Model) selectedID() domain.EventID {
	if msg, ok := m.selectedMessage(); ok {
		return msg.ID
	}
	return ""
}

// moveSelection moves the message cursor by delta (positive = newer), keeping it in view; moving
// past the oldest loaded message loads more.
func (m Model) moveSelection(delta int) (Model, tea.Cmd) {
	msgs := m.shownMessages()
	idx := indexIn(msgs, m.timeline.selected)
	if idx < 0 {
		return m, nil
	}
	target := idx + delta
	if target < 0 {
		m.timeline.selected = msgs[0].ID
		m = m.scrollToSelection()
		if !m.atStartHere() {
			return m.loadOlder()
		}
		return m, nil
	}
	if target >= len(msgs) {
		target = len(msgs) - 1
	}
	m.timeline.selected = msgs[target].ID
	m = m.scrollToSelection()
	return m, nil
}

// timelineMatch is a kind of message the cursor can step between (mentions, attachments).
type timelineMatch struct {
	// plural names the thing in "no mentions in this room".
	plural string
	is     func(domain.Message) bool
}

var (
	mentionMatch    = timelineMatch{"mentions", func(msg domain.Message) bool { return msg.Mentioned }}
	attachmentMatch = timelineMatch{"attachments", func(msg domain.Message) bool { return msg.Media != nil }}
)

// jumpMatch moves to the nearest match in dir (dir>0 = newer), wrapping like vim's wrapscan and
// saying so. With nothing selected the cursor is the newest message, so "next" relies on the
// wrap.
func (m Model) jumpMatch(dir int, match timelineMatch) (Model, tea.Cmd) {
	msgs := m.shownMessages()
	start := indexIn(msgs, m.timeline.selected)
	if start < 0 {
		return m, nil
	}
	n := len(msgs)
	// n steps, so a lone match under the cursor is found (as a wrap).
	for step := 1; step <= n; step++ {
		i := ((start+dir*step)%n + n) % n
		if !match.is(msgs[i]) {
			continue
		}
		m.timeline.selected = msgs[i].ID
		m = m.scrollToSelection()
		if wrappedPast(start, i, dir) {
			m = m.say(wrapNote(dir))
		}
		return m, nil
	}
	return m.say("no " + match.plural + " in " + m.spanName()), nil
}

// wrappedPast reports whether landing on to from at, going dir, went past an end.
func wrappedPast(from, to, dir int) bool {
	if dir > 0 {
		return to <= from
	}
	return to >= from
}

// wrapNote says which end was passed; newest is the bottom of the pane.
func wrapNote(dir int) string {
	if dir > 0 {
		return "hit the newest — continuing from the oldest"
	}
	return "hit the oldest — continuing from the newest"
}

// spanName names what the motions searched: the open thread or the room.
func (m Model) spanName() string {
	if m.thread.open() {
		return "this thread"
	}
	return "this room"
}

// selectEnd selects the oldest (dir<0) or newest (dir>0) loaded message.
func (m Model) selectEnd(dir int) (Model, tea.Cmd) {
	msgs := m.shownMessages()
	if len(msgs) == 0 {
		return m, nil
	}
	if dir < 0 {
		m.timeline.selected = msgs[0].ID
		// dayAtTop rather than scrollToSelection, so the first date separator is visible too.
		return m.dayAtTop(), nil
	}
	m.timeline.selected = msgs[len(msgs)-1].ID
	m = m.scrollToSelection()
	return m, nil
}

// handleSenderSlots adopts the open room's cached colors; a late answer for another room is
// dropped.
func (m Model) handleSenderSlots(msg senderSlotsMsg) (Model, tea.Cmd) {
	m.logErr(slog.LevelDebug, "load sender colors", msg.err, "room", msg.roomID)
	if msg.err != nil || m.derived == nil || msg.roomID != m.openRoom {
		return m, nil
	}
	m.derived.adoptSlots(msg.roomID, msg.slots)
	return m, nil
}

// flushSenderSlots writes back colors assigned since the last flush, at room boundaries
// (leaving, quitting) rather than every Update. A never-left room's colors are lost on kill and
// re-derived.
func (m Model) flushSenderSlots() tea.Cmd {
	if m.derived == nil {
		return nil
	}
	roomID, slots := m.derived.takeUnsaved()
	if roomID == "" || len(slots) == 0 {
		return nil
	}
	return m.saveSenderSlotsCmd(roomID, slots)
}

// setMessages is the only way messages are replaced; it bumps timeline.rev, invalidating the
// derived cache.
func (m Model) setMessages(msgs []domain.Message) Model {
	m.timeline.messages = msgs
	m.timeline.rev++
	return m
}

// scrollToSelection nudges scroll so the selected message is in view.
func (m Model) scrollToSelection() Model {
	rows := m.msgAreaRows()
	// Measured up from the newest message, like scroll.
	from, to, ok := m.selectionRows()
	if !ok {
		return m
	}
	switch {
	case to > m.timeline.scroll+rows:
		// Above the top edge: bring its last row onto the top of the viewport.
		m.timeline.scroll = to - rows
	case from < m.timeline.scroll:
		// Below the bottom edge: rest the viewport on it.
		m.timeline.scroll = from
	}
	if m.timeline.scroll < 0 {
		m.timeline.scroll = 0
	}
	if mx := m.maxScroll(); m.timeline.scroll > mx {
		m.timeline.scroll = mx
	}
	return m
}

// scrollBy moves the viewport by delta visual rows (positive = older), clamped to the loaded
// range; scrolling past the top loads older history.
func (m Model) scrollBy(delta int) (Model, tea.Cmd) {
	target := m.timeline.scroll + delta
	if target < 0 {
		m.timeline.scroll = 0
		return m, nil
	}
	rows := m.msgAreaRows()
	// Only lay out as far as the target needs, so paging costs the same at any depth.
	limit, exhausted := m.scrollLimit(target, rows)
	if target >= limit {
		m.timeline.scroll = limit
		// Only the true top loads more; an unexhausted tail already holds older messages.
		if delta > 0 && exhausted {
			return m.loadOlder()
		}
		return m, nil
	}
	m.timeline.scroll = target
	return m, nil
}

// maxScroll is the furthest-back offset that still fills the viewport: exact when the layout
// reached the oldest loaded message, else a lower bound no smaller than the current scroll.
func (m Model) maxScroll() int {
	rows := m.msgAreaRows()
	// A page of headroom past the current position.
	limit, _ := m.scrollLimit(m.timeline.scroll+rows+1, rows)
	return limit
}

// selectGroup responds to a rail move: open the group's first room, or clear the timeline for an
// empty group.
func (m Model) selectGroup() (Model, tea.Cmd) {
	// Stash before clearing openRoom: the ID is how the draft's room is known.
	m = m.stashDraft(m.here())
	m.openRoom = "" // drop any Unread-group pin carried over from the previous group
	fr := m.filteredRooms()
	if len(fr) == 0 {
		return m.clearRoom()
	}
	return m.selectRoom(fr[0])
}

// leavingFor settles what must be read before the open room changes: the unread band, the
// unread-line snapshot, and the outgoing draft.
func (m Model) leavingFor(room domain.Room) Model {
	m.timeline.opened.wasUnread = ""
	if m.unreadView().tallies(room) {
		m.timeline.opened.wasUnread = room.ID
	}
	m.timeline.opened.unreadFrom = m.unread[room.ID].ReadEvent
	// Stars belong to the room; the new set arrives via starredInCmd.
	m.timeline.starred = nil
	// Hidden people show only until you leave the room.
	m.markedShownIn = ""
	return m.stashDraft(m.here())
}

// selectRoom makes room the open room and arms its loads.
func (m Model) selectRoom(room domain.Room) (Model, tea.Cmd) {
	leaving := m.openRoom != room.ID
	// The thread open here closes with the timeline: its draft is put aside as the room's
	// would be.
	inThread := !leaving && m.thread.open()
	if leaving {
		m = m.leavingFor(room)
	} else if inThread {
		m = m.stashDraft(m.here())
	}
	saveColors := m.flushSenderSlots()
	m.openRoom = room.ID
	m = m.emptiedTimeline()
	m.glyphs.palette = m.glyphs.static // fall back to static until the ranked palette lands
	// Leaving a room drops the thread-row cursor unless the move landed on one of the new room's
	// thread rows.
	if leaving && m.rows.cursor != "" && !hasThreadCursorIn(m.unread[room.ID], m.rows.cursor) {
		m.rows.cursor = ""
	}
	if leaving {
		m.rows = m.rows.left()
	}
	// An invitation has no readable history (fetching it would 403).
	if room.IsInvite() {
		m = m.clearStatus()
		if leaving {
			return m.restoreDraft(m.here()), tea.Batch(saveColors, repaint())
		}
		return m, saveColors
	}
	m.timeline.hist.loading = true
	m = m.doing("loading history…")
	// Whether resting on a room reads it is the read policy's call.
	m, focusRead := m.armFocusRead()
	m.timeline.members = nil
	m.timeline.membersRev++
	// Restore this room's draft; rebuild the rail since the Drafts set changed.
	if leaving || inThread {
		m = m.restoreDraft(m.here()).rebuiltRail()
	}
	// Loads are armed, not issued: they fire once the cursor rests (roomLoadDelay), so scrolling past
	// rooms costs no round trips.
	m.loadArmed++
	cmds := []tea.Cmd{saveColors, focusRead, m.armRoomLoad(room.ID)}
	// Repaint on a room change so mis-measured cells do not survive; not on re-selecting the open
	// room, which happens on every re-sort.
	if leaving {
		cmds = append(cmds, repaint())
	}
	return m, tea.Batch(cmds...)
}

// roomLoadDelay is how long the cursor must rest on a room before its loads are issued.
const roomLoadDelay = 120 * time.Millisecond

// armRoomLoad loads once the cursor settles; a later move bumps loadArmed and drops this timer.
func (m Model) armRoomLoad(roomID domain.RoomID) tea.Cmd {
	armed := m.loadArmed
	return tea.Tick(roomLoadDelay, func(time.Time) tea.Msg {
		return roomLoadMsg{roomID: roomID, armed: armed}
	})
}

// handleRoomLoad issues a settled room's loads, or drops a stale timer.
func (m Model) handleRoomLoad(msg roomLoadMsg) (Model, tea.Cmd) {
	if msg.armed != m.loadArmed || msg.roomID != m.openRoom {
		return m, nil
	}
	return m, m.loadRoomCmd(msg.roomID)
}

// loadRoomCmd is everything a room needs once settled on; opening a room calls it directly.
func (m Model) loadRoomCmd(roomID domain.RoomID) tea.Cmd {
	cmds := []tea.Cmd{
		m.cachedTimelineCmd(roomID), m.cachedReactionsCmd(roomID),
		m.membersCmd(roomID), m.refreshMembersCmd(roomID),
		m.loadTimelineCmd(roomID, ""),
		// Cached sender colors, so hues are stable across opens.
		m.senderSlotsCmd(roomID),
		m.starredInCmd(roomID),
	}
	// The emoji ranking, once per session, so the palette does not re-sort under the cursor.
	if _, ranked := m.glyphs.orders[roomID]; !ranked {
		cmds = append(cmds, m.emojiScoresCmd(roomID, domain.EmojiReaction), m.emojiScoresCmd(roomID, domain.EmojiComposed))
	}
	if m.prefs.device.Threads.Mode() == config.ThreadsAll {
		cmds = append(cmds, m.roomThreadsCmd(roomID))
	}
	return tea.Batch(append(cmds, m.listThreadsCmd())...)
}

// clearRoom closes the open room, blanking the timeline. The status line is cleared only if a
// room was open: otherwise it may be about the account (a network logged out).
func (m Model) clearRoom() (Model, tea.Cmd) {
	wasOpen := m.openRoom != ""
	// The draft goes with the room, wherever the room went.
	m = m.stashDraft(m.here())
	saveColors := m.flushSenderSlots()
	m.openRoom = ""
	m = m.emptiedTimeline()
	m.rows.cursor = ""
	if wasOpen {
		m = m.clearStatus()
	}
	return m, saveColors
}

// emptiedTimeline resets everything the timeline holds for the open room.
func (m Model) emptiedTimeline() Model {
	m = m.setMessages(nil).dropImages().resetSelection()
	m.timeline.reactions = map[domain.EventID][]domain.Reaction{}
	m.timeline.hist = roomScrollback{}
	m.timeline.scroll = 0
	m.receipts.marked, m.receipts.sending = "", ""
	return m
}

func (m Model) submit() (Model, tea.Cmd) {
	body := strings.TrimSpace(m.compose.input)
	room, ok := m.currentRoom()
	if !ok {
		return m, nil
	}
	// An edit first: its text was already received, so a leading slash is not a command, and
	// emptying it is reported (see submitEdit).
	if m.compose.isEditing() {
		return m.submitEdit(room, body)
	}
	if body == "" {
		return m, nil
	}
	// Slash commands (e.g. `/upload`) are not messages.
	if handled, mdl, cmd := m.composerCommand(body, room); handled {
		return mdl, cmd
	}
	// [spell] check_before_send may open the walk instead; after commands, so paths are not
	// checked.
	if mdl, cmd, held := m.spellGate(); held {
		return mdl, cmd
	}
	// `//text` escapes a command: one slash is eaten (Element's convention).
	if strings.HasPrefix(body, "//") {
		body = body[1:]
	}
	return m.sendComposed(room, body, false)
}

// sendComposed sends the composer's text, as text or as an emote (`/me`), and clears it.
func (m Model) sendComposed(room domain.Room, body string, emote bool) (Model, tea.Cmd) {
	// An upgraded room refuses sends; say where to go and keep the draft.
	if room.Replacement != "" {
		return m.say("this room was replaced — /replacement goes to the room that continues it"), nil
	}
	if room.ReadOnly {
		return m.say(readOnlyNote), nil
	}
	if m.asksSMS(room) {
		m.confirm = confirmState{action: pendingSendSMS, room: room, body: body, emote: emote}
		return m, nil
	}
	return m.sendComposedNow(room, body, emote)
}

// sendComposedNow is sendComposed with nothing left to ask.
func (m Model) sendComposedNow(room domain.Room, body string, emote bool) (Model, tea.Cmd) {
	// An open thread receives the message; otherwise the room does.
	draft := domain.Draft{
		Body: body, Mentions: m.compose.drafted, ReplyTo: m.compose.replyTo, ThreadRoot: m.thread.root, Emote: emote,
		// Markup-or-not travels with the draft, so a queued or scheduled send renders as written.
		Plain: m.plainSend || !m.conf.device.Composer.MarkdownEnabled(),
		// One TxnID per message: retries reuse it so the homeserver dedupes (see domain.Draft.TxnID).
		TxnID: newTxnID(),
	}
	m.compose = m.compose.cleared()
	m.plainSend = false // one message, not a mode
	// The message ends the typing notice.
	m, stop := m.stopTyping()
	m = m.say("sending…")
	return m, tea.Batch(m.sendCmd(room.ID, draft), stop)
}

// markRead sends a receipt for the newest shown message, deduped by receipts.marked so it can be
// called on open, on history and per live message; it ignores unread counts, which can lag. The
// room receipt covers the main timeline only; an open thread gets a thread receipt, and a thread
// with no reply gets none.
func (m Model) markRead() (Model, tea.Cmd) {
	room, ok := m.currentRoom()
	if !ok {
		return m, nil
	}
	private := !m.readPolicy().Send
	if m.thread.open() {
		last := newestIn(m.timeline.messages, m.thread.root)
		if !m.receipts.due(last) {
			return m, nil
		}
		m.receipts.sending = last
		return m, m.markThreadReadCmd(room.ID, m.thread.root, last, private)
	}
	last := newestIn(m.timeline.messages, "")
	if !m.receipts.due(last) {
		return m, nil
	}
	m.receipts.sending = last
	return m, m.markReadCmd(room.ID, last, private)
}

// due reports whether event still needs a receipt: neither landed nor in flight.
func (r receiptState) due(event domain.EventID) bool {
	return event != "" && event != r.marked && event != r.sending
}

// handleReceiptSent records a landed receipt, or reports a failure and leaves the event unmarked
// for retry. A receipt for a room since left changes nothing but is still reported.
func (m Model) handleReceiptSent(msg receiptSentMsg) (Model, tea.Cmd) {
	room, open := m.currentRoom()
	current := open && room.ID == msg.roomID && msg.event == m.receipts.sending
	if current {
		m.receipts.sending = ""
	}
	if msg.err != nil {
		return m.sayErr("read receipt failed", msg.err), nil
	}
	if current {
		m.receipts.marked = msg.event
	}
	return m, nil
}

// newestIn is the newest loaded message in one thread, or in the main timeline when root is empty.
func newestIn(msgs []domain.Message, root domain.EventID) domain.EventID {
	for i := range slices.Backward(msgs) {
		if msgs[i].ThreadRoot == root && msgs[i].ID != "" {
			return msgs[i].ID
		}
	}
	return ""
}

// loadOlder requests the next-older page unless one is in flight, the start is reached, or no
// pagination token has arrived.
func (m Model) loadOlder() (Model, tea.Cmd) {
	// A thread pages itself rather than pulling the room's history.
	if m.thread.open() {
		return m.loadOlderInThread()
	}
	return m.loadOlderInRoom()
}

// loadOlderInRoom is loadOlder for the room's history, even while a thread is open.
func (m Model) loadOlderInRoom() (Model, tea.Cmd) {
	room, ok := m.currentRoom()
	if m.timeline.hist.loading || m.timeline.hist.atStart || !m.timeline.hist.ready || !ok {
		return m, nil
	}
	m.timeline.hist.loading = true
	m = m.doing("loading older…")
	return m, m.olderPageCmd(room.ID)
}

// olderPageCmd asks for the page before what is loaded: the network's while it has one,
// then the cache's.
func (m Model) olderPageCmd(roomID domain.RoomID) tea.Cmd {
	if !m.timeline.hist.cached {
		return m.loadTimelineCmd(roomID, m.timeline.hist.token)
	}
	var oldest domain.EventID
	if rows := m.roomStretch(); len(rows) > 0 {
		oldest = rows[0].ID
	}
	return m.cachedOlderCmd(roomID, oldest)
}

// handleRooms applies a room list from cache or refresh, keeping the open room if it still
// exists; a cold start or vanished room selects the group's first. A refresh error is ignored
// once a list is shown.
func (m Model) handleRooms(msg roomsMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		if len(m.rooms.joined) == 0 {
			m = m.sayErr("error", msg.err)
		}
		return m, nil
	}
	// The cursor before the change, so a removed room hands selection to a neighbor.
	was := m.roomCursor()
	// A chat a link opened stays while open; once listed, the listing's copy replaces it.
	keep := m.openRoom
	if a := m.profiles.arrival; a.due && !a.rooms && keep == a.room {
		keep = "" // one opened in the profile the window switched from is not this one's
	}
	m.rooms = m.rooms.withJoined(msg.rooms).keepingFresh(keep)
	// The rooms' facts follow the rooms; the rail follows when kithd serves it.
	m = m.refreshPlaces().rebuiltRail()
	if mdl, cmd, entered := m.enterPending(); entered {
		return mdl, cmd
	}
	// Before the cold-start selection, so a client started for a link lands there.
	if mdl, cmd, followed := m.followPendingLink(); followed {
		return mdl, cmd
	}
	// The open room merged into another (a WhatsApp chat known by the person's LID,
	// now by their number): the window goes on there.
	if into, merged := m.rooms.mergedInto(m.openRoom); merged {
		return m.selectRoom(into)
	}
	// With a room open, the cursor rule decides (see keepCursorNearby).
	if m.openRoom != "" {
		return m.keepCursorNearby(was)
	}
	// Cold start: land on the top of the list.
	fr := m.filteredRooms()
	if len(fr) == 0 {
		return m.clearRoom()
	}
	return m.selectRoom(fr[0])
}

// handleSpaces applies a space list; spaces are additive, so an error keeps the current rail.
func (m Model) handleSpaces(msg spacesMsg) (Model, tea.Cmd) {
	m.logErr(slog.LevelWarn, "load spaces", msg.err)
	if msg.err != nil {
		return m, nil
	}
	// A room removed from a space arrives this way, so it needs the cursor rule too.
	was := m.roomCursor()
	m.rooms = m.rooms.withSpaces(msg.spaces)
	// Archived-space coverage depends on the hierarchy.
	return m.refreshPlaces().rebuiltRail().keepCursorNearby(was)
}

// handleUnread seeds unread state from the cache; errors are ignored (the stream repopulates it).
func (m Model) handleUnread(msg unreadMsg) (Model, tea.Cmd) {
	m.logErr(slog.LevelWarn, "load cached unread", msg.err)
	if msg.err != nil {
		return m, nil
	}
	unread := maps.Clone(m.unread)
	if unread == nil {
		unread = make(map[domain.RoomID]domain.Unread, len(msg.list))
	}
	for _, u := range msg.list {
		unread[u.RoomID] = u
	}
	m.unread = unread
	return m, nil
}

// handleUnreadUpdate applies one streamed unread state (full, not a delta) and keeps listening.
func (m Model) handleUnreadUpdate(msg unreadUpdateMsg) (Model, tea.Cmd) {
	m.unread = withEntry(m.unread, msg.u.RoomID, msg.u)
	return m, m.listenUnreadCmd()
}

// handleCachedReactions merges the open room's cached reactions.
func (m Model) handleCachedReactions(msg cachedReactionsMsg) (Model, tea.Cmd) {
	m.logErr(slog.LevelWarn, "load cached reactions", msg.err)
	if msg.err != nil {
		return m, nil
	}
	room, ok := m.currentRoom()
	if !ok || msg.roomID != room.ID {
		return m, nil
	}
	return m.withReactions(msg.reactions...), nil
}

// handleReactionUpdate applies a streamed reaction change for the open room and keeps listening.
func (m Model) handleReactionUpdate(msg reactionUpdateMsg) (Model, tea.Cmd) {
	if room, ok := m.currentRoom(); ok && msg.u.Reaction.RoomID == room.ID {
		if msg.u.Removed {
			m = m.withoutReaction(msg.u.Reaction.Target, msg.u.Reaction.ID)
		} else {
			m = m.withReactions(msg.u.Reaction)
		}
	}
	cmds := []tea.Cmd{m.listenReactionsCmd()}
	// Our own reaction removed in a bridged room means the bridge refused it; the daemon recorded
	// that, so re-read the refusals.
	if msg.u.Removed && m.isMe(msg.u.Reaction.Sender) && m.roomProtocol().IsBridged() {
		cmds = append(cmds, m.refusalsCmd())
	}
	return m, tea.Batch(cmds...)
}

// withReactions adds reactions to the open room's index, deduped by event ID. The index is copied
// once per batch, and each target's list is a new slice.
func (m Model) withReactions(rs ...domain.Reaction) Model {
	var index map[domain.EventID][]domain.Reaction
	for _, r := range rs {
		list := m.timeline.reactions[r.Target]
		if index != nil {
			list = index[r.Target]
		}
		if slices.ContainsFunc(list, func(x domain.Reaction) bool { return x.ID == r.ID }) {
			continue
		}
		if index == nil {
			index = maps.Clone(m.timeline.reactions)
			if index == nil {
				index = map[domain.EventID][]domain.Reaction{}
			}
		}
		index[r.Target] = append(slices.Clip(list), r)
	}
	if index != nil {
		m.timeline.reactions = index
		m.rowInputsChanged()
	}
	return m
}

// withoutReaction is m with a reaction (an un-react) gone from the open room's index.
func (m Model) withoutReaction(target, id domain.EventID) Model {
	list := m.timeline.reactions[target]
	for i, x := range list {
		if x.ID == id {
			m.timeline.reactions = withEntry(m.timeline.reactions, target, append(list[:i:i], list[i+1:]...))
			m.rowInputsChanged()
			return m
		}
	}
	return m
}

// cappedStatic is the configured static palette (capped), else the defaults.
func cappedStatic(configured []string) []string {
	s := configured
	if len(s) == 0 {
		s = defaultReactions
	}
	if len(s) > paletteSize {
		s = s[:paletteSize]
	}
	return s
}

// spaceRoomsFor is the rooms of a room's own space (first by space_priority), the middle tier of
// the emoji ranking.
func (m Model) spaceRoomsFor(roomID domain.RoomID) []domain.RoomID {
	names := m.homesOf(roomID)
	if len(names) == 0 {
		return nil
	}
	if tag, ok := domain.TagOf(names[0]); ok {
		var rooms []domain.RoomID
		for id := range m.rail.roomFacts {
			if slices.Contains(m.rail.roomFacts[id].Tags, tag) {
				rooms = append(rooms, id)
			}
		}
		slices.Sort(rooms)
		return rooms
	}
	for i := range m.rooms.spaces {
		if m.rooms.spaces[i].DisplayName() == names[0] {
			return m.rooms.spaces[i].Children
		}
	}
	return nil
}

// WithKeys replaces the keymap with one built from config; issues are reported, never fatal.
func (m Model) WithKeys(keys config.Keys) Model {
	m.keys = newKeymap(keys)
	if n := len(m.keys.issues); n > 0 {
		m = m.say(fmt.Sprintf("%d keybinding issue(s) — press %s for details", n, m.helpKey()))
	}
	return m
}

// WithDevice applies this device's settings, read from path at start (New took their
// [display]): its keys, commands, clipboard and [tui.theme]. Changes are saved to path;
// empty is not saved.
func (m Model) WithDevice(path string, dev config.Device) Model {
	m.conf.device = dev
	m.theme = theme.New(paletteOf(dev.TUI.Theme))
	if path != "" {
		m.conf.deviceFile = &deviceWriter{path: path, base: dev}
	}
	m = m.WithKeys(dev.Keys)
	// Command bindings live in [[command]], not [keys], so bind them onto the keymap.
	m.keys = m.keys.withScripts(dev.UserCommands)
	m.prefs.external = externalsOf(dev.Clipboard)
	return m
}

// helpKey names a key that opens help, falling back to the config field name.
func (m Model) helpKey() string {
	if bound := m.keys.labels[scopeCommand][actHelp]; len(bound) > 0 {
		return bound[0]
	}
	return "the key bound to keys.help"
}

// WithConfigFile applies the config read from path at start, and its integrations. Changes are
// saved by the daemon (the file's one writer) on the revision read here; without a daemon they
// apply but are not saved.
func (m Model) WithConfigFile(path string, cfg config.Config) Model {
	m.conf.path = path
	m.conf.writer = &configWriter{}
	if store, ok := m.backend.(configStore); ok {
		m.conf.writer.store = store
		if data, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: the config file the user named
			m.conf.writer.rev = config.Revision(data)
		}
	}
	// main validates first; an error here means a config built in code, so fall back to defaults whole.
	derived, err := derive(config.Settings{Bridge: cfg, Device: m.conf.device}, m.profiles.current)
	if err != nil {
		m = m.sayErr("config", err)
		derived, _ = derive(config.Settings{}, "")
	}
	next := m.applyIntegrations(cfg, derived).warnDangling(derived.dangling, nil)
	// The rail is the spaces and the tags; New had no tags to build it from.
	return next.rebuiltRail()
}

// atRevision saves this window's config changes on rev, the revision a bridge elsewhere
// served its config at, when there is no file here (path "") to read one from.
func (m Model) atRevision(path, rev string) Model {
	if path == "" {
		m.conf.writer.rev = rev
	}
	return m
}

// handleConfigNews handles config news: kithd's verdict on a held-back change, its save, or the
// daemon's re-read.
func (m Model) handleConfigNews(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case configCheckedMsg:
		return m.handleConfigChecked(msg)
	case configSavedMsg:
		return m.handleConfigSaved(msg)
	case deviceSavedMsg:
		return m.handleDeviceSaved(msg)
	case configConflictsMsg:
		return m.handleConfigConflicts(msg)
	}
	news, _ := msg.(configNewsMsg)
	return m.handleConfigNewsMsg(news)
}

// handleConfigSaved reports a save the daemon refused. One made on a file that changed meanwhile
// is overtaken: the current file is read and applied instead. A successful save needs nothing.
func (m Model) handleConfigSaved(msg configSavedMsg) (Model, tea.Cmd) {
	switch {
	case msg.err == nil:
		return m, nil
	case errors.Is(msg.err, api.ErrConfigMoved):
		return m, m.readConfigCmd(true)
	}
	return m.sayErr("setting applied but not saved", msg.err), nil
}

// configNewsMsg is the configuration as the daemon has it now: changed elsewhere (listened for),
// or re-read after a save refused as made on an older file (overtaken).
type configNewsMsg struct {
	snap      config.Snapshot
	overtaken bool
	listened  bool
	err       error
}

// listenConfigCmd waits for the next configuration change; nil without a daemon.
func (m Model) listenConfigCmd() tea.Cmd {
	store := m.conf.writer.storeOf()
	if store == nil {
		return nil
	}
	return listen(m.ctx, store.ConfigChanges(), func(snap config.Snapshot) tea.Msg {
		return configNewsMsg{snap: snap, listened: true}
	})
}

// readConfigCmd reads the configuration from the daemon; overtaken marks a save refused for being
// made on an older file.
func (m Model) readConfigCmd(overtaken bool) tea.Cmd {
	store, ctx := m.conf.writer.storeOf(), m.ctx
	if store == nil {
		return nil
	}
	return func() tea.Msg {
		snap, err := store.GetConfig(ctx)
		return configNewsMsg{snap: snap, overtaken: overtaken, err: err}
	}
}

// handleConfigNewsMsg applies a configuration changed elsewhere (unless it echoes this window's
// own save), reporting which of this window's changes it overtook.
func (m Model) handleConfigNewsMsg(msg configNewsMsg) (Model, tea.Cmd) {
	var again tea.Cmd
	if msg.listened {
		again = m.listenConfigCmd()
	}
	if msg.err != nil {
		return m.sayErr("could not read the configuration", msg.err), again
	}
	news, dropped := m.conf.writer.adopt(msg.snap.Revision)
	if !news {
		return m, again
	}
	note := "the configuration changed elsewhere"
	if msg.overtaken || dropped {
		note += "; your last change was not saved — make it again"
	}
	next, cmd := m.adoptConfig(msg.snap.Config, note)
	return next, tea.Batch(cmd, again)
}

// WithRestart wires in restarting the daemon, for :login enabling a network; nil when
// unavailable.
func (m Model) WithRestart(restart func(context.Context) error) Model {
	m.link.restart = restart
	return m
}

// WithSchedules wires in the send-later queue.
func (m Model) WithSchedules(s Schedules) Model {
	m.schedules = s
	return m
}

// WithNotifications wires in the daemon's notification controls (do-not-disturb, config reload).
func (m Model) WithNotifications(n Notifications) Model {
	m.notifications.backend = n
	return m
}

// WithRules sets the notification rules to describe (the badge). Delivery is the daemon's.
func (m Model) WithRules(rules []notify.Rule, on bool) Model {
	m.notifications.rules = rules
	m.notifications.on = on
	return m
}

// WithLogger sets where failures are logged; the status line shows them briefly, the log keeps
// them. nil keeps the silent default.
func (m Model) WithLogger(log *slog.Logger) Model {
	if log != nil {
		m.log = log
	}
	return m
}

// WithCache gives the model a picture cache; without one it re-renders each time.
func (m Model) WithCache(cache *media.Cache) Model {
	m.pics.cache = cache
	return m
}

// dropImages forgets every picture drawn for the open room.
func (m Model) dropImages() Model {
	m.pics = m.pics.withNoImages()
	m.rowInputsChanged()
	return m
}

// homesOf is a room's spaces and tags (as tag:<name>), ordered by [display] priority; the first
// picks name rules, place rules and a download's folder. Tags are judged as the daemon judges
// places (domain.TagSet.Of).
func (m Model) homesOf(roomID domain.RoomID) []string {
	return domain.Homes(m.rooms.spaceNames(roomID), m.rail.roomFacts[roomID].Tags, m.rail.homes)
}

// spans reports whether a home holds every room (a tag like All): it equals everywhere, so no
// scope offers it and its rail row does not decide name rules.
func (m Model) spans(home string) bool { return m.rail.spanning[strings.ToLower(home)] }

// placeHomes is homesOf without homes spanning every room, for offering scopes and the rail row's
// say in name rules.
func (m Model) placeHomes(roomID domain.RoomID) []string {
	return slices.DeleteFunc(m.homesOf(roomID), m.spans)
}

// namesHome reports whether a home entry names home (a space's name, or tag:<name>) as
// the rail shows it.
func (m Model) namesHome(home string) func(entry string) bool {
	label := m.rail.homes.Label(home)
	return func(entry string) bool { return domain.NamesHome(entry, home, label) }
}

func (m Model) roomByID(id domain.RoomID) (domain.Room, bool) { return m.rooms.byID(id) }

// handleImageLoaded records a finished inline-image load (nil rows on failure).
func (m Model) handleImageLoaded(msg imageLoadedMsg) (Model, tea.Cmd) {
	// Not retried and not on the status line (nobody asked); the row keeps its label.
	m.logErr(slog.LevelWarn, "load inline image", msg.err, "event", msg.eventID)
	m.pics = m.pics.loaded(msg.eventID, msg.rows)
	m.rowInputsChanged()
	return m, nil
}

// handleResize records the new frame size.
func (m Model) handleResize(msg tea.WindowSizeMsg) (Model, tea.Cmd) {
	was := m.width
	m.width, m.height = msg.Width, msg.Height
	m.ready = true
	// A picture is rendered at a fixed cell width, so a width change drops renders to re-fit them.
	if was != 0 && was != m.width && m.pics.graphics != graphicsNone {
		return m.dropImages(), nil
	}
	return m, nil
}

// handleReactionSent reports a failed reaction, clearing the status on success.
func (m Model) handleReactionSent(msg reactionSentMsg) (Model, tea.Cmd) {
	if msg.err == nil {
		if msg.said != "" {
			return m.say(msg.said), nil
		}
		return m.clearStatus(), nil
	}
	// In a bridged room a refused reaction is learned and no longer offered (noteReactionFailure).
	if next, cmd := m.noteReactionFailure(msg); cmd != nil {
		return next, cmd
	}
	return m.sayErr("reaction failed", msg.err), nil
}

// maxInlineImages bounds how many inline images load at once.
const maxInlineImages = 60

// loadInlineImages issues capped, deduplicated background loads for unloaded images in the shown
// messages.
func (m Model) loadInlineImages() (Model, tea.Cmd) {
	if !m.showsPictures() {
		return m, nil
	}
	targetW, maxH := m.imageTargetWidth(), m.imageMaxHeight()
	var cmds []tea.Cmd
	// Only what is drawn: pictures in collapsed threads are not fetched.
	shown := m.shownMessages()
	for i := range shown {
		msg := shown[i]
		// A deleted message's picture is not drawn: its history shows it (history.go).
		if msg.ID == "" || !msg.Media.IsImage() || msg.Redacted {
			continue
		}
		if m.pics.settled(msg.ID) {
			continue
		}
		if m.pics.full(maxInlineImages) {
			break
		}
		// A room's media policy may forbid automatic fetches.
		policy := m.mediaPolicy(msg)
		if !policy.Auto {
			continue
		}
		m.pics = m.pics.loading(msg.ID)
		job := mediaJob{
			roomID: msg.RoomID, eventID: msg.ID,
			name: msg.Media.Name, mime: msg.Media.Mime,
			cache: policy.Cache,
		}
		cmds = append(cmds, m.loadImageCmd(job, targetW, maxH))
	}
	return m, tea.Batch(cmds...)
}

// imageTargetWidth is an inline picture's width in cells: the body column, or the configured cap if narrower.
func (m Model) imageTargetWidth() int {
	w := m.contentWidth() - m.bodyColumn(m.nameColWidth())
	if capped := m.prefs.device.Media.MaxWidth; capped > 0 && capped < w {
		w = capped
	}
	return max(w, minImageCells)
}

// imageMaxHeight is an inline picture's max rows: the configured value, else half the message area within bounds.
func (m Model) imageMaxHeight() int {
	if h := m.prefs.device.Media.MaxHeight; h > 0 {
		return h
	}
	return min(max(m.msgAreaRows()/2, minImageCells), maxAutoImageRows)
}

// handleCachedTimeline merges cached messages for the open room; the pagination token is left to
// the live fetch.
func (m Model) handleCachedTimeline(msg cachedTimelineMsg) (Model, tea.Cmd) {
	m.logErr(slog.LevelWarn, "load cached timeline", msg.err)
	if msg.err != nil {
		return m, nil
	}
	room, ok := m.currentRoom()
	if !ok || msg.roomID != room.ID {
		return m, nil
	}
	m = m.setMessages(domain.MergeMessages(m.timeline.messages, msg.messages)).lowerFloor(msg.messages).replayHeld()
	m, jump := m.resolveJump(false)
	m, opening := m.resolveThread(false)
	m, naming := m.nameOpenRoomThreads()
	return m, tea.Batch(jump, opening, naming)
}

// handleTimeline merges a fetched page for the open room (by timestamp, deduped), updates
// pagination and continues a backfill.
func (m Model) handleTimeline(msg timelineMsg) (Model, tea.Cmd) {
	room, ok := m.currentRoom()
	if !ok || msg.roomID != room.ID {
		return m, nil
	}
	m.timeline.hist.loading = false
	// A network that is off or not connected has no page to give: older messages come
	// from the cache, as after its last page.
	if !msg.fromCache && errors.Is(msg.err, api.ErrNetworkOff) {
		msg.page, msg.err = domain.TimelinePage{}, nil
	}
	if msg.err != nil {
		m = m.sayErr("history error", msg.err)
		return m, nil
	}
	floor := m.timeline.hist.floor
	m = m.setMessages(domain.MergeMessages(m.timeline.messages, msg.page.Messages)).lowerFloor(msg.page.Messages)
	m = m.withReactions(msg.page.Reactions...)
	m.timeline.hist.ready = true
	// The network's last page hands over to the cache; a cache page that reaches no
	// further back is the room's start.
	if msg.fromCache {
		m.timeline.hist.atStart = m.timeline.hist.floor == floor
	} else {
		m.timeline.hist.token = msg.page.Next
		m.timeline.hist.cached = m.timeline.hist.cached || msg.page.Next == ""
	}
	m = m.replayHeld()
	// During a backfill, keep pulling older pages until the start, asking the network
	// only up to the cap.
	if m.timeline.hist.backfilling && !m.timeline.hist.atStart &&
		(m.timeline.hist.cached || len(m.timeline.messages) < maxTimelineMessages) {
		m.timeline.hist.loading = true
		m = m.doing(fmt.Sprintf("loading full history… %d messages", len(m.timeline.messages)))
		return m, m.olderPageCmd(room.ID)
	}
	m.timeline.hist.backfilling = false
	m = m.doing(historyStatus(len(m.timeline.messages), m.timeline.hist.atStart))
	// The live page landed, so a still-missing jump target never will; resolveJump reports it.
	m, jump := m.resolveJump(true)
	m, opening := m.resolveThread(true)
	m, naming := m.nameOpenRoomThreads()
	// A room opened before its history landed marks read now (markRead dedupes).
	if m.focus == paneTimeline {
		next, cmd := m.markRead()
		return next, tea.Batch(jump, opening, cmd, naming)
	}
	return m, tea.Batch(jump, opening, naming)
}

// handleVerify applies one verification step and keeps listening. Steps for another
// transaction are ignored.
func (m Model) handleVerify(msg verifyMsg) (Model, tea.Cmd) {
	v := msg.v
	switch v.Kind {
	case domain.VerificationRequested:
		if m.verify.active && m.verify.ours && m.verify.txnID == v.TxnID {
			// Our own request echoed back; not a new one.
			break
		}
		m.verify = verifyState{active: true, txnID: v.TxnID, stage: v.Kind, from: v.From, device: v.Device, person: v.Person}
	case domain.VerificationSAS:
		if m.verify.active && m.verify.txnID == v.TxnID {
			m.verify.stage = v.Kind
			m.verify.emojis = v.Emojis
			m.verify.decimals = v.Decimals
			m.verify.waiting = false
		}
	case domain.VerificationDone:
		if m.verify.txnID == v.TxnID {
			done := "✓ device verified"
			if m.verify.person {
				done = "✓ verified each other"
			}
			m.verify = verifyState{}
			m = m.say(done)
		}
	case domain.VerificationCanceled:
		if m.verify.txnID == v.TxnID {
			m.verify = verifyState{}
			m = m.say("verification canceled: " + v.Reason)
		}
	case domain.VerificationRestored:
		// Arrives after Done dismissed the overlay; just report the import.
		m = m.say("✓ " + v.Reason)
	case domain.VerificationAccepted, domain.VerificationConfirmed:
		// Answered, here or in another window: wait for the next step, as after [y].
		if m.verify.active && m.verify.txnID == v.TxnID && m.verify.stage == answeredStage(v.Kind) {
			m.verify.waiting = true
		}
	}
	return m, m.listenVerifyCmd()
}

// answeredStage is the stage an answer step answers: an acceptance the request, a
// confirmation the SAS.
func answeredStage(answer domain.VerificationKind) domain.VerificationKind {
	if answer == domain.VerificationAccepted {
		return domain.VerificationRequested
	}
	return domain.VerificationSAS
}

// handleVerifyStarted raises the overlay for our own request, or says why it could not be made.
func (m Model) handleVerifyStarted(msg verifyStartedMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		if errors.Is(msg.err, api.ErrNoEncryption) {
			return m.say("verification needs encryption, which is not set up for this session"), nil
		}
		return m.sayErr("could not ask", msg.err), nil
	}
	m.verify = verifyState{
		active: true, ours: true, person: msg.person, txnID: msg.txnID, stage: domain.VerificationRequested,
	}
	return m, nil
}

// handleVerifyFailed clears waiting after an accept/confirm failed to reach the daemon. The
// overlay stays: the request is still open on the other device.
func (m Model) handleVerifyFailed(msg verifyFailedMsg) (Model, tea.Cmd) {
	m.verify.waiting = false
	return m.sayErr("verification failed", msg.err), nil
}

// handleVerifyKey drives the overlay: [y] accepts or confirms, [n]/esc cancels. Keys
// are ignored while an accept/confirm is in flight.
func (m Model) handleVerifyKey(key tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.verify.waiting {
		return m, nil
	}
	txnID := m.verify.txnID
	switch m.keys.lookup(key.String(), scopeVerify) {
	case actConfirm:
		switch m.verify.stage {
		case domain.VerificationDone, domain.VerificationCanceled, domain.VerificationRestored,
			domain.VerificationAccepted, domain.VerificationConfirmed:
			// Nothing left to confirm.
		case domain.VerificationRequested:
			if m.verify.ours {
				// Our own request: the other device decides.
				return m, nil
			}
			m.verify.waiting = true
			m = m.say("verifying… compare the emoji when they appear")
			return m, m.acceptVerifyCmd(txnID)
		case domain.VerificationSAS:
			m.verify.waiting = true
			m = m.say("confirming…")
			return m, m.confirmSASCmd(txnID)
		}
	case actCancel:
		m.verify = verifyState{}
		m = m.say("verification canceled")
		return m, m.cancelVerifyCmd(txnID)
	}
	return m, nil
}

func (m Model) handleIncoming(msg incomingMsg) (Model, tea.Cmd) {
	var cmds []tea.Cmd
	// Every room's messages arrive here, which keeps activity ordering current.
	m = m.noteActivity(msg.message).followQuote(msg.message)
	if room, ok := m.currentRoom(); ok && msg.message.RoomID == room.ID {
		scrolled := m.timeline.scroll > 0
		m = m.keepAnchored(func(m Model) Model { return m.applyFrame(msg.message) })
		if !scrolled && m.focus == paneTimeline {
			// Watching live at the bottom: keep it marked read.
			var readCmd tea.Cmd
			m, readCmd = m.markRead()
			cmds = append(cmds, readCmd)
		}
	}
	cmds = append(cmds, m.listenCmd())
	return m, tea.Batch(cmds...)
}

// applyFrame puts a frame into the open room's rows. Each is the message as the cache now
// holds it, so it replaces the row shown rather than folding onto it: a deleted edit takes
// its words back. A message not loaded joins only where admits says; otherwise it is held
// until a page reaches it.
func (m Model) applyFrame(frame domain.Message) Model {
	if indexOfMessage(m.timeline.messages, frame.ID) < 0 && !m.admits(frame) {
		m.timeline.hist.held = append(slices.DeleteFunc(slices.Clone(m.timeline.hist.held), func(held domain.Message) bool {
			return held.ID == frame.ID
		}), frame)
		return m
	}
	others := slices.DeleteFunc(slices.Clone(m.timeline.messages), func(shown domain.Message) bool {
		return shown.ID == frame.ID
	})
	return m.setMessages(domain.MergeMessages(others, []domain.Message{frame}))
}

// admits says whether a frame for a message not loaded joins the rows: at or after the
// oldest loaded row, or anywhere once the room's start is loaded. One older than every row
// stays out, since alone at the top it would hide the unloaded history between; with no
// row loaded, a frame waits for the first page, which may reach below it.
func (m Model) admits(frame domain.Message) bool {
	switch {
	case m.timeline.hist.atStart:
		return true
	case len(m.timeline.messages) == 0:
		return !m.timeline.hist.loading
	}
	return domain.CompareMessages(frame, m.timeline.messages[0]) >= 0
}

// lowerFloor moves the floor down to the oldest message of page, a room page that landed.
func (m Model) lowerFloor(page []domain.Message) Model {
	for i := range page {
		if floor := m.timeline.hist.floor; floor == nil || domain.CompareMessages(page[i], *floor) < 0 {
			oldest := page[i]
			m.timeline.hist.floor = &oldest
		}
	}
	return m
}

// roomStretch is the loaded messages the room shows: those from the floor on, or all once
// its start is loaded or before any page landed.
func (m Model) roomStretch() []domain.Message {
	msgs, floor := m.timeline.messages, m.timeline.hist.floor
	if floor == nil || m.timeline.hist.atStart {
		return msgs
	}
	i, _ := slices.BinarySearchFunc(msgs, *floor, domain.CompareMessages)
	return msgs[i:]
}

// inView says whether revealMessage shows id: in the room's stretch, or in the thread it
// opens, which keeps replies from before the floor.
func (m Model) inView(id domain.EventID) bool {
	if indexOfMessage(m.roomStretch(), id) >= 0 {
		return true
	}
	root := domain.ThreadRootOf(m.timeline.messages, id)
	return root != "" && root != id
}

// replayHeld puts the held frames back after a page landed: one it reached replaces the
// page's copy, which may have been read before the frame was sent; the rest stay held.
func (m Model) replayHeld() Model {
	held := m.timeline.hist.held
	m.timeline.hist.held = nil
	for i := range held {
		m = m.applyFrame(held[i])
	}
	return m
}

// handleSent reports a failed send; on success it marks the conversation read (replying implies
// reading, and while composing the focus-gated mark in handleIncoming does not fire).
func (m Model) handleSent(msg sentMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		// Logged here: the status line may only say "queued, retrying".
		m.logErr(slog.LevelWarn, "send failed", msg.err, "room", msg.roomID)
		return m.queueUnsent(msg)
	}
	m = m.clearStatus()
	return m.markRead()
}

// queueUnsent hands a refused message to the daemon's send queue (the `/at` queue, due now), so
// it is retried even after this client exits, until schedule_cutoff. See daemon.Scheduler.
func (m Model) queueUnsent(msg sentMsg) (Model, tea.Cmd) {
	// Edits and empty drafts are not queued: a late replacement is worse than a failed one.
	if msg.draft.Edits != "" || strings.TrimSpace(msg.draft.Body) == "" {
		return m.sayErr("send failed", msg.err), nil
	}
	now := time.Now()
	return m, m.queueUnsentCmd(sentMsg{roomID: msg.roomID, draft: msg.draft}, domain.ScheduledMessage{
		RoomID:     msg.roomID,
		Body:       msg.draft.Body,
		ThreadRoot: msg.draft.ThreadRoot,
		ReplyTo:    msg.draft.ReplyTo,
		Mentions:   msg.draft.Mentions,
		Emote:      msg.draft.Emote,
		// The same TxnID, so a send that actually went through is not delivered twice.
		TxnID:   msg.draft.TxnID,
		At:      now.UTC(),
		Written: now.UTC(),
	})
}

// handleQueuedUnsent reports a failed send as queued, or with no queue puts the words back as the
// room's draft.
func (m Model) handleQueuedUnsent(msg queuedUnsentMsg) (Model, tea.Cmd) {
	if msg.err == nil {
		return m.say("send failed — queued, retrying"), nil
	}
	m.logErr(slog.LevelWarn, "queue failed send", msg.err, "room", msg.roomID)
	m = m.putBackDraft(msg.roomID, msg.draft)
	return m.say("send failed and could not be queued — the words are back in " +
		m.namedRoom(msg.roomID) + "'s draft"), nil
}

// putBackDraft returns an unsendable message to the draft of its room or thread, prepended and
// separated by a blank line.
func (m Model) putBackDraft(roomID domain.RoomID, unsent domain.Draft) Model {
	at := place{room: roomID, thread: unsent.ThreadRoot}
	if at == m.here() {
		ed := m.editorFor(fieldComposer)
		body := unsent.Body
		if ed.text != "" {
			body += "\n\n" + ed.text
		}
		m = m.store(fieldComposer, newEditor(body))
		m.compose.drafted = append(unsent.Mentions, m.compose.drafted...)
		if m.compose.replyTo == "" {
			m.compose.replyTo = unsent.ReplyTo
		}
		return m
	}
	held := m.drafts[at]
	if held.input != "" {
		held.input = unsent.Body + "\n\n" + held.input
	} else {
		held.input = unsent.Body
		held.replyTo = unsent.ReplyTo
	}
	held.caret = len(held.input)
	held.drafted = append(unsent.Mentions, held.drafted...)
	drafts := maps.Clone(m.drafts)
	if drafts == nil {
		drafts = map[place]draft{}
	}
	drafts[at] = held
	m.drafts = drafts
	return m.rebuiltRail()
}

// namedRoom names a room for a sentence, falling back to its ID.
func (m Model) namedRoom(id domain.RoomID) string {
	if room, ok := m.rooms.byID(id); ok {
		return m.roomName(room)
	}
	return string(id)
}

// filteredRooms returns the selected group's rooms in configured order; the Unread group also
// keeps the open room listed until you move off it, and every group keeps an open room the
// rail served does not know yet (a chat a link opened).
func (m Model) filteredRooms() []domain.Room {
	g, ok := m.rail.at()
	if !ok {
		return nil
	}
	view := m.unreadView()
	_, served := view.served.room(m.openRoom)
	pinned := (g.sticky || !served) && m.openRoom != ""
	hideArchived := !m.archivedShownIn(g.key)
	out := make([]domain.Room, 0, len(m.rooms.all))
	// Indexed: domain.Room is large enough that a range copy trips gocritic.
	for i := range m.rooms.all {
		if pinned && m.rooms.all[i].ID == m.openRoom {
			out = append(out, m.rooms.all[i])
			continue
		}
		if g.admits(view, m.rooms.all[i]) && (!hideArchived || !m.isArchived(view, m.rooms.all[i])) {
			out = append(out, m.rooms.all[i])
		}
	}
	// Ordered per group, since spaces can be configured differently.
	return m.orderRooms(out, m.roomList(g.key))
}

// indexOfRoom returns the position of the room with id in rooms, or -1.
func indexOfRoom(rooms []domain.Room, id domain.RoomID) int {
	for i := range rooms {
		if rooms[i].ID == id {
			return i
		}
	}
	return -1
}

// indexOfGroup returns the position of the group with key, or 0 when it is gone.
func indexOfGroup(groups []group, key string) int {
	return max(slices.IndexFunc(groups, func(g group) bool { return g.key == key }), 0)
}

// currentRoom returns the open room, looked up by ID among the joined rooms.
func (m Model) currentRoom() (domain.Room, bool) {
	if m.openRoom == "" {
		return domain.Room{}, false
	}
	return m.rooms.byID(m.openRoom)
}

func historyStatus(count int, atStart bool) string {
	if atStart {
		return fmt.Sprintf("%d message(s) · start of room", count)
	}
	return fmt.Sprintf("%d message(s) · [pgup] older", count)
}

// handleSyncEnded records that the streams closed for good (Start returned). Unary calls still
// work, so the badge asks for a restart rather than the client looking healthy with nothing live.
func (m Model) handleSyncEnded(msg syncEndedMsg) (Model, tea.Cmd) {
	m.link.detached, m.link.ended = true, true
	m.logErr(slog.LevelError, "sync stopped", msg.err)
	return m.say(syncStatus(msg.err)), nil
}

func syncStatus(err error) string {
	if err != nil {
		return "sync stopped: " + err.Error()
	}
	return "sync stopped"
}

// answered spreads a (Model, tea.Cmd) pair into the routers' three-value form.
func answered(mdl Model, cmd tea.Cmd) (Model, tea.Cmd, bool) {
	return mdl, cmd, true
}
