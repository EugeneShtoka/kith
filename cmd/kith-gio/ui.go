//go:build gio

package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"maps"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"gioui.org/app"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	gtext "gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/filedialog"
	"github.com/EugeneShtoka/kith/internal/seltext"
	"github.com/EugeneShtoka/kith/internal/setup"
)

type (
	C = layout.Context
	D = layout.Dimensions
)

const (
	pageSize       = 50
	railWidth      = 170 // dp
	railIconsWidth = 60  // dp, the rail as icons alone
)

// ui is the whole window's state; mu guards it against the loaders and the sync stream.
type ui struct {
	w       *app.Window
	backend *daemon.Remote
	th      *material.Theme

	mu    sync.Mutex
	marks []string
	err   string

	rooms     []domain.Room
	roomBtns  []widget.Clickable
	foldBtns  []widget.Clickable           // each room's thread rows' fold, by room
	rowBtns   map[rowKey]*widget.Clickable // the thread and count rows
	roomList  widget.List
	placeBtns []widget.Clickable // the switcher's rail rows, by row
	filter    widget.Editor
	rail      rail
	known     map[domain.RoomID][]domain.Thread // ListThreads' last answer per room, each asked once (in_room_list = "all")
	unread    map[domain.RoomID]domain.Unread
	local     bool // badges count cached messages, not the server's notifications
	focused   bool
	focus     any // the widget to focus on the next frame
	current   domain.RoomID
	timeline  timeline
	composer  widget.Editor
	unsent    []*unsent   // sends that failed, each in its room
	typingOut typingOut   // what rooms were told of your typing
	kithd     kithdLink   // the link to kithd, as the banner says it
	invites   invitations // listed above the rooms
	roomReads int         // room list reads begun; only the newest is taken
	verify    verifying   // this session verified at another's request
	offers    offering    // the dictionaries, word counts and model offered once, and the backups warning

	pal          palette
	faces        map[face]*picture
	railShown    bool
	history      []domain.RoomID // rooms opened, for back and forward
	at           int             // where in history the open room is
	nav          struct{ rail, back, forward, goTo, search, scope, people, settings widget.Clickable }
	search       widget.Editor
	attachBtn    widget.Clickable
	sendBtn      widget.Clickable
	saves        map[domain.EventID]*save
	topHeight    int // the toolbar's and the banner's, where the panes start
	headerHeight int // the room header's, where the player's dock starts
	// inset is where the frame starts in the window: under a phone's status bar.
	inset image.Point

	last           map[domain.RoomID]time.Time // each room's newest message, the list's order
	typing         map[domain.RoomID][]string
	note           string // a short word on what was just done ("Copied"), shown a moment
	noteAt         time.Time
	viewing        *paint.ImageOp // the image shown over the window; nil for none
	threadComposer widget.Editor
	threadAim      aim // what the thread composer's message answers or replaces
	threadCancel   widget.Clickable
	closeThread    widget.Clickable

	view      uintptr // the Gio window's X11 ID; 0 on Wayland
	player    *player
	closeBtn  widget.Clickable // the dock's stop
	pauseBtn  widget.Clickable
	muteBtn   widget.Clickable
	speedBtn  widget.Clickable
	fullBtn   widget.Clickable // a video's fullscreen, and back
	videoTap  widget.Clickable // the video fullscreen, which hides its bar or shows it; on Android, in its row too, for the shell's controls
	volume    widget.Float     // the dock's slider, 0 to 1
	position  widget.Float     // the bar's ball: where the player is, 0 to 1
	leftWidth int              // the room list and its rule, where the room pane starts

	keymap   *keymap
	pane     pane
	typingIn any           // the field with the focus, nil for none
	roomAt   domain.RoomID // the room list's cursor
	threadAt rowKey        // and the row it is on within its room
	expanded domain.RoomID // the open room once its count of threads was entered: it lists them all
	blur     bool          // take the focus from the fields on the next frame
	confirm  *confirmation
	bulk     *bulk    // several rooms or places selected, nil when not
	undo     *undoBar // what the last action on them came to, while it can be undone
	aim      aim      // what the composer's message answers or replaces
	cancel   widget.Clickable
	selves   map[string]bool // every ID that is this person
	picking  *picker         // the reaction picker, nil when closed
	linking  *linkChoice     // the link chooser, nil when closed
	voting   *pollCursor     // the keys on a poll's buttons, nil when not

	offer          *completion                         // the composer's completion popup
	completionKeys map[string]string                   // [keys.completion]: each press's action
	dismissed      string                              // the word whose popup Esc closed
	mentions       map[*widget.Editor][]domain.Mention // people chosen into each composer's draft
	drafts         drafts                              // each room's draft as kithd stores it
	spells         map[*widget.Editor]*spelling        // each composer's marks, walk and completion
	spellKeys      map[string]string                   // [keys.spell]: the walk's presses
	ghostKeys      map[string]string                   // [keys.insert] complete, complete_all
	chooseKeys     map[string]string                   // [keys.insert] choose_N
	spellConf      config.DeviceSpell                  // the device's [spell]
	completeConf   config.DeviceComplete               // and [complete]

	presents    chan domain.RoomID   // the room to tell kithd is open (present)
	display     config.DeviceDisplay // the device's [display]: receipts, the unread line
	jumps       config.Jumps         // [[keys.jump]]: where each jump.<n> goes
	titled      int                  // the unread count the window's title shows
	frame       uint64               // frames laid out so far
	imageSlots  chan struct{}        // images read and decoded at once (loadImage)
	helping     *helpView            // the help overlay, nil when closed
	revisions   *historyView         // a message's history, nil when closed
	prompting   *prompt              // a name asked for, nil when not
	sameAs      *sameAs              // "same person as", nil when closed
	pasteText   *widget.Editor       // the field to paste the clipboard's text into next frame
	dropTag     int                  // the main composer's drop target; its address is the tag
	filing      *filingView          // the filing card, nil when closed
	people      *peopleList          // the People list, nil when closed
	settings    *settingsPage        // the settings page, in the panes' place; nil when closed
	accounts    accountsView         // the settings page's Accounts, and the login under way
	devices     devicesView          // the settings page's Devices, the pairing and the join under way
	imports     importView           // the settings page's chat import under way
	person      *personCard          // a person's card, over the list; nil when closed
	searching   *searchView          // a search's hits, listed in the room list's place; nil for none
	searchScope searchScope          // where the next search looks
	helpRows    []helpRow            // what it lists
	link        string               // a link kithd handed over before the rooms were read
	configPath  string               // the config file kith-gio was started with, for joining a bridge
	devicePath  string               // the device file, where folds are kept
	tray        *tray                // the tray icon, nil without a session bus
	scale       *scaleStore          // the window's zoom, text size and columns, nil as the defaults
	keyConf     config.Keys          // the device's [keys], as /shortcut last wrote them
	device      config.Device        // the device's settings: its [[command]] blocks, [commands]
	cmds        commandsAt           // the commands folder
	running     string               // the folder's command running, "" for none
	ran         *commandRan          // what one came to, to put where it goes next frame
	asking      *pollForm            // the poll form, nil when closed
	pollBtn     widget.Clickable
	emojiBtn    widget.Clickable
	laterBtn    widget.Clickable // the Send menu's Send later
	sendMenu    bool             // Send held: its menu shows over it
	sendShut    widget.Clickable // a tap anywhere else, closing the menu
	voiceBtn    widget.Clickable // the Send menu's Voice note
	voice       *voiceRec        // a voice note being recorded, nil when none
	voiceDrop   widget.Clickable // the recording's ✕
	later       *laterForm       // the Later form, nil when closed
	markdown    bool             // [composer] markdown: the formatting bar shows
	formats     formatBar
	narrow      bool  // laid out for a phone (phone.go), as of the last frame
	upright     bool  // a phone held upright, where videos and GIFs span the timeline (mediaSize)
	phone       phone // that layout's state
	profiles    profileMenu
	phrases     phraseCache // the open room's next-word index
}

// timeline is the open room's messages, oldest first, and how far back they reach.
type timeline struct {
	room         domain.RoomID
	msgs         []domain.Message
	state        map[domain.EventID]*msgState
	images       map[domain.EventID]*picture
	shown        []int                                // the main timeline's messages, as indexes of msgs, as last drawn
	reactions    map[domain.EventID][]domain.Reaction // by the message they annotate
	thread       domain.EventID                       // the thread open beside it; "" for none
	threadList   widget.List
	threadBtns   map[domain.EventID]*widget.Clickable
	next         string // the page before msgs; "" when the room's start is loaded
	loading      bool
	err          string                             // why the room's messages did not load; "" when they did
	marked       domain.EventID                     // the newest message a receipt was sent for
	threadMarked domain.EventID                     // and the open thread's newest reply
	threads      map[domain.EventID][]domain.Thread // by the message each hangs beneath
	quotes       map[domain.EventID]*domain.Message // messages outside msgs a reply or the thread names, as FetchEvent read them; nil while asked
	pictures     map[string]string                  // each sender's picture version
	slots        map[string]int                     // sender color slots, kithd's then this window's
	boxes        map[domain.EventID]image.Rectangle // each message's text in the list, as drawn last
	span         spanRun                            // a selection running across messages
	drawn        bool
	size         image.Point // the main timeline's, as last drawn
	list         widget.List
	sel          domain.EventID // the main timeline's cursor
	threadSel    domain.EventID // the open thread's
	jump         domain.EventID // a linked message to select once loaded
	cacheOut     bool           // the jump read the cache back to its start: older is the network's
	unreadFrom   domain.EventID // the read receipt's message as the room opened: "New" goes under it

	members      []domain.Member // who a mention may name, ranked by kithd
	membersAsked bool
}

// picture is an image message's pixels, once fetched.
type picture struct {
	op      paint.ImageOp
	ok      bool
	preview bool // op is kith-proxy's preview, the bridge out of reach
	err     error
	drawn   uint64 // the frame it was last drawn in, a placeholder or not
}

func newUI(w *app.Window, backend *daemon.Remote, local bool, pal palette, dev config.Device, devicePath string) *ui {
	u := &ui{
		w: w, backend: backend, th: material.NewTheme(), local: local, railShown: true,
		pane: paneComposer, selves: map[string]bool{},
		mentions: map[*widget.Editor][]domain.Mention{}, drafts: newDrafts(),
		unread: map[domain.RoomID]domain.Unread{}, faces: map[face]*picture{}, saves: map[domain.EventID]*save{},
		last: map[domain.RoomID]time.Time{}, typing: map[domain.RoomID][]string{},
		presents: make(chan domain.RoomID, 1), imageSlots: make(chan struct{}, max(1, runtime.NumCPU()/2)),
		rowBtns: map[rowKey]*widget.Clickable{}, devicePath: devicePath, spells: map[*widget.Editor]*spelling{},
	}
	u.kithd.start = time.Now()
	if len(dev.Bridges) > 0 {
		u.kithd.bridge = dev.Bridges[0].Name // the one attach dialed (setup.JoinedBridge)
	}
	u.th.Shaper = gtext.NewShaper(gtext.WithCollection(ownFonts()))
	u.th.Face = faces
	u.th.TextSize = 15
	u.useSettings(pal, dev)
	u.search.SingleLine, u.search.Submit = true, true
	u.roomList.Axis = layout.Vertical
	u.filter.SingleLine, u.filter.Submit = true, true
	return u
}

// useSettings draws with pal from now on, and takes the device's settings dev: its keys,
// [display], [composer], spelling and completion.
func (u *ui) useSettings(pal palette, dev config.Device) {
	keys := dev.Keys
	u.pal, u.device, u.keyConf, u.display = pal, dev, keys, dev.Display
	u.keymap, u.jumps, u.helpRows = newKeymap(keys, actions), keys.Jump, helpRows(keys)
	u.keymap.bindCommands(dev.UserCommands)
	u.markdown, u.spellConf, u.completeConf = dev.Composer.MarkdownEnabled(), dev.Spell, dev.Complete
	u.spellKeys = pressesOf(keys, spellPaths)
	u.ghostKeys = pressesOf(keys, []string{"insert.complete", "insert.complete_all"})
	u.chooseKeys = pressesOf(keys, choosePaths)
	u.completionKeys = pressesOf(keys, []string{"completion.next", "completion.prev", "completion.accept", "completion.dismiss"})
	u.th.Palette = material.Palette{Fg: pal.text, Bg: pal.background, ContrastBg: pal.accent, ContrastFg: pal.focusText}
}

// pressesOf is the action each press of keys' bindings for paths runs, by press.
func pressesOf(keys config.Keys, paths []string) map[string]string {
	presses := map[string]string{}
	for _, path := range paths {
		binding, _ := keys.Binding(path)
		for _, press := range config.SplitKeys(binding) {
			presses[press] = path
		}
	}
	return presses
}

func rgb(c uint32) color.NRGBA {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], c)
	return color.NRGBA{R: b[1], G: b[2], B: b[3], A: 0xff}
}

// faint is the text color at alpha a: hover and placeholder fills.
func (u *ui) faint(a uint8) color.NRGBA {
	c := u.th.Fg
	c.A = a
	return c
}

// fill paints the whole of gtx's constraints c, the pane's ground.
func fill(gtx C, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.Rect{Max: gtx.Constraints.Max}.Op())
}

func (u *ui) mark(what string) {
	u.marks = append(u.marks, fmt.Sprintf("%6.0fms  %s", float64(time.Since(started).Microseconds())/1000, what))
}

func (u *ui) fail(err error) {
	u.mu.Lock()
	u.err = err.Error()
	u.mu.Unlock()
	u.w.Invalidate()
}

// loadRooms lists the rooms and opens room (the most recent when ""), playing play in
// it when set.
func (u *ui) loadRooms(ctx context.Context, room domain.RoomID, play domain.EventID) {
	rooms, link, err := u.readRooms(ctx)
	if err != nil {
		u.fail(err)
		return
	}
	u.w.Invalidate()
	u.loadRail(ctx)
	u.loadDrafts(ctx)
	go u.readBackupWarning(ctx)
	if len(rooms) > 0 {
		go u.startOffers(ctx) // the cache has words to count
	}
	if link != "" {
		u.followLink(ctx, link)
		return
	}
	u.mu.Lock()
	narrow := u.narrow
	u.mu.Unlock()
	if room == "" && len(rooms) > 0 && !narrow {
		room = rooms[0].ID // a phone starts at the list: opening one would mark it read
	}
	if room == "" {
		return
	}
	u.open(ctx, room)
	if play != "" {
		u.playCached(ctx, room, play)
	}
}

// readRooms reads the rooms, newest first, with their last messages, your own accounts
// and the unread cache into the window. It answers the rooms, and the link the window
// was handed meanwhile. Reads overlap (a burst of changes), so one a later read
// overtook leaves the list to that one.
func (u *ui) readRooms(ctx context.Context) (rooms []domain.Room, link string, err error) {
	u.mu.Lock()
	read := u.beginRoomRead()
	u.mu.Unlock()
	rooms, err = u.backend.Rooms(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("rooms: %w", err)
	}
	last, err := u.backend.LastMessages(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("last messages: %w", err)
	}
	byRecent(rooms, last)
	selves, err := u.backend.Selves(ctx)
	if err != nil {
		log.Printf("selves: %v", err)
	}
	u.mu.Lock()
	maps.Copy(u.last, last)
	for _, id := range selves {
		u.selves[id] = true
	}
	u.mu.Unlock()
	unread, err := u.backend.CachedUnread(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("unread: %w", err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, n := range unread {
		u.unread[n.RoomID] = n
	}
	u.takeRooms(read, rooms)
	return rooms, u.link, nil
}

// beginRoomRead is the mark a read of the rooms starts at, under mu.
func (u *ui) beginRoomRead() int {
	u.roomReads++
	return u.roomReads
}

// takeRooms lists rooms, read from mark read, under mu: unless a later read began
// since, which then lists them.
func (u *ui) takeRooms(read int, rooms []domain.Room) {
	if read != u.roomReads {
		return // overtaken
	}
	if u.rooms == nil {
		u.mark(fmt.Sprintf("%d rooms loaded", len(rooms))) // the first time, for -measure
	}
	u.rooms = rooms
	u.roomBtns = make([]widget.Clickable, len(rooms))
	u.foldBtns = make([]widget.Clickable, len(rooms))
}

// rereadRooms reads the rooms again once kithd says they changed: one joined, left,
// created or renamed anywhere. A failure keeps the list as it was.
func (u *ui) rereadRooms(ctx context.Context) {
	rooms, _, err := u.readRooms(ctx)
	if err != nil {
		log.Printf("rooms changed: %v", err)
		return
	}
	if len(rooms) > 0 {
		u.startOffers(ctx) // a first account's rooms arrived
	}
}

// playCached plays the cached attachment play in room, as -play asks.
func (u *ui) playCached(ctx context.Context, room domain.RoomID, play domain.EventID) {
	cached, err := u.backend.CachedTimeline(ctx, room)
	if err != nil {
		u.fail(fmt.Errorf("cached timeline: %w", err))
		return
	}
	i := slices.IndexFunc(cached, func(m domain.Message) bool { return m.ID == play && m.Media != nil })
	if i < 0 {
		u.fail(fmt.Errorf("no cached attachment %s in %s", play, room))
		return
	}
	u.mu.Lock()
	u.play(ctx, cached[i])
	u.mu.Unlock()
	u.w.Invalidate()
}

// open shows a room: the cache at once, then the newest page from kithd, which also
// says where older history starts.
func (u *ui) open(ctx context.Context, room domain.RoomID) {
	u.mu.Lock()
	if u.at >= len(u.history) || u.history[u.at] != room {
		if len(u.history) > 0 {
			u.history = u.history[:u.at+1]
		}
		u.history = append(u.history, room)
		u.at = len(u.history) - 1
	}
	u.leaveThread() // it closes with the timeline: its draft is put aside
	if u.current != room {
		u.stopLocked() // what plays is the room's left
		u.switchDraft(u.current, room)
		u.present(room)
		u.expanded = "" // left: its threads are capped again
	}
	u.phone.roomShown = true
	if !u.narrow {
		u.focus = &u.composer // a phone's keyboard comes up only when you tap the field
	}
	u.timeline = timeline{
		room: room, loading: true, slots: map[string]int{}, threads: map[domain.EventID][]domain.Thread{},
		unreadFrom: u.unread[room].ReadEvent,
		pictures:   map[string]string{},
		state:      map[domain.EventID]*msgState{},
		reactions:  map[domain.EventID][]domain.Reaction{},
		threadBtns: map[domain.EventID]*widget.Clickable{},
		images:     map[domain.EventID]*picture{},
		list:       widget.List{List: layout.List{Axis: layout.Vertical, ScrollToEnd: true}},
	}
	u.mu.Unlock()
	go u.fill(ctx, room)
}

// fill reads a room just opened into the timeline: its senders' colors and pictures,
// the cache, then the newest page with its threads and reactions; then marks it read.
func (u *ui) fill(ctx context.Context, room domain.RoomID) {
	slots, err := u.backend.SenderSlots(ctx, room)
	if err != nil {
		log.Printf("sender slots: %v", err)
	}
	pictures, err := u.backend.SenderPictures(ctx, room)
	if err != nil {
		log.Printf("sender pictures: %v", err)
	}
	u.mu.Lock()
	if u.timeline.room == room {
		maps.Copy(u.timeline.slots, slots)
		maps.Copy(u.timeline.pictures, pictures)
	}
	u.mu.Unlock()
	cached, err := u.backend.CachedTimeline(ctx, room)
	if err != nil {
		log.Printf("cached timeline: %v", err)
	}
	u.merge(ctx, room, cached)
	page, ok := u.newestPage(ctx, room)
	if !ok {
		return // said in the room
	}
	u.merge(ctx, room, page.Messages)
	u.loadThreads(ctx, room)
	u.loadReactions(ctx, room)
	u.mu.Lock()
	if u.timeline.room == room {
		u.timeline.react(page.Reactions, false)
	}
	u.mu.Unlock()
	u.mu.Lock()
	if u.timeline.room == room {
		u.timeline.next, u.timeline.loading = page.Next, false
	}
	u.mu.Unlock()
	u.markRead(ctx)
	u.w.Invalidate()
}

// newestPage reads room's newest page; false when it did not load, the room saying why.
// Out of reach (kith-proxy holding no answer, or still starting held) is asked again
// while the room stays open: the proxy goes live within seconds of the bridge
// answering. The window stays usable meanwhile.
func (u *ui) newestPage(ctx context.Context, room domain.RoomID) (domain.TimelinePage, bool) {
	page, err := u.backend.Timeline(ctx, room, "", pageSize)
	for err != nil && u.loadFailed(room, fmt.Errorf("timeline: %w", err)) && connect.CodeOf(err) == connect.CodeUnavailable {
		select {
		case <-ctx.Done():
			return page, false
		case <-time.After(timelineRetry):
		}
		if !u.stillOpen(room) {
			return page, false
		}
		page, err = u.backend.Timeline(ctx, room, "", pageSize)
	}
	if err != nil {
		return page, false
	}
	u.mu.Lock()
	if u.timeline.room == room {
		u.timeline.err = ""
	}
	u.mu.Unlock()
	return page, true
}

// timelineRetry is how long a room whose messages are out of reach waits to ask again.
const timelineRetry = 5 * time.Second

// loadFailed says on room's timeline, when it is still the one open, why its messages
// did not load; false once another room is open.
func (u *ui) loadFailed(room domain.RoomID, err error) bool {
	log.Printf("%s: %v", room, err)
	u.mu.Lock()
	defer u.w.Invalidate()
	defer u.mu.Unlock()
	if u.timeline.room != room {
		return false
	}
	u.timeline.err = err.Error()
	return true
}

// stillOpen is whether room is the one open.
func (u *ui) stillOpen(room domain.RoomID) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.timeline.room == room
}

// older fetches the limit messages before the oldest shown, keeping the view where it is.
func (u *ui) older(ctx context.Context, room domain.RoomID, from string, limit int) {
	page, err := u.backend.Timeline(ctx, room, from, limit)
	if err != nil {
		u.loadFailed(room, fmt.Errorf("older messages: %w", err)) // loading stays: reopening asks again
		return
	}
	u.mu.Lock()
	defer u.w.Invalidate()
	defer u.mu.Unlock()
	if u.timeline.room != room {
		return
	}
	added := u.timeline.upsert(page.Messages)
	u.timeline.react(page.Reactions, false)
	u.timeline.list.Position.First += added
	u.timeline.next, u.timeline.loading = page.Next, false
}

// loadThreads reads the room's threads, each to hang beneath its anchor.
func (u *ui) loadThreads(ctx context.Context, room domain.RoomID) {
	threads, err := u.backend.ListThreads(ctx, room)
	if err != nil {
		return // a network without threads (Telegram) says so here
	}
	by := map[domain.EventID][]domain.Thread{}
	for i := range threads {
		at := cmp.Or(threads[i].Anchor, threads[i].Root)
		by[at] = append(by[at], threads[i])
	}
	u.mu.Lock()
	if u.timeline.room == room {
		u.timeline.threads = by
	}
	u.knowThreads(room, threads)
	u.mu.Unlock()
	u.w.Invalidate()
}

func (u *ui) merge(ctx context.Context, room domain.RoomID, msgs []domain.Message) {
	u.mu.Lock()
	if u.timeline.room == room {
		u.timeline.upsert(msgs)
	}
	u.mu.Unlock()
	u.markRead(ctx)
	u.w.Invalidate()
}

// upsert folds msgs in by ID, keeping time order; it returns how many were new, in the
// main timeline and older than every message held (what a prepend shifts the view by).
func (t *timeline) upsert(msgs []domain.Message) int {
	var oldest time.Time
	if len(t.msgs) > 0 {
		oldest = t.msgs[0].Timestamp
	}
	before := 0
	at := make(map[domain.EventID]int, len(t.msgs)+len(msgs))
	for i := range t.msgs {
		at[t.msgs[i].ID] = i
	}
	for k := range msgs {
		m := msgs[k] // a copy: its body is changed, and msgs is the caller's
		m.Body = shortcodes(m.Body)
		if i, ok := at[m.ID]; ok {
			t.msgs[i] = m
			continue
		}
		if !oldest.IsZero() && m.Timestamp.Before(oldest) && isMain(m) {
			before++
		}
		at[m.ID] = len(t.msgs)
		t.msgs = append(t.msgs, m)
	}
	slices.SortStableFunc(t.msgs, func(a, b domain.Message) int {
		if c := a.Timestamp.Compare(b.Timestamp); c != 0 {
			return c
		}
		return int(a.Seq - b.Seq)
	})
	return before
}

// follow folds kithd's streams in: messages into the open room, unread into the
// badges, a reattach into a fresh read of the unread cache. Every other stream is read
// and dropped, since an unread one blocks once its buffer fills.
func (u *ui) follow(ctx context.Context) {
	b := u.backend
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-b.Messages():
			if !ok {
				return
			}
			u.mu.Lock()
			u.bump(m.RoomID, m.Timestamp)
			u.keepLatest(m.RoomID, m)
			u.mu.Unlock()
			u.merge(ctx, m.RoomID, []domain.Message{m})
			if m.ThreadRoot != "" && m.ThreadRoot != m.ID {
				go u.loadThreads(ctx, m.RoomID)
			}
		case n := <-b.Unread():
			u.mu.Lock()
			u.unread[n.RoomID] = n
			u.mu.Unlock()
			u.w.Invalidate()
		case back, ok := <-b.Attached():
			if !ok {
				return // Start returned: the streams are closed for good
			}
			u.attached(ctx, back)
		case c := <-b.Changed():
			u.changed(ctx, c)
		case a := <-b.Activity():
			u.mu.Lock()
			u.typing[a.RoomID] = a.Typing
			u.mu.Unlock()
			u.w.Invalidate()
		case r := <-b.Reactions():
			u.mu.Lock()
			if u.timeline.room == r.Reaction.RoomID {
				u.timeline.react([]domain.Reaction{r.Reaction}, r.Removed)
			}
			u.mu.Unlock()
			u.w.Invalidate()
		case rooms := <-b.Invites():
			u.takeInvites(rooms)
		case step := <-b.Verifications():
			u.mu.Lock()
			u.verify.stepped(step)
			u.mu.Unlock()
			u.w.Invalidate()
		case uri := <-b.Follows():
			go u.followLink(ctx, uri)
		case snap := <-b.ConfigChanges():
			go u.configChanged(ctx, snap)
		}
	}
}

// changed reads again what kithd says changed.
func (u *ui) changed(ctx context.Context, c domain.Change) {
	switch c {
	case domain.ChangeRooms:
		go u.rereadRooms(ctx)
	case domain.ChangeRail:
		go u.loadRail(ctx)
	case domain.ChangeAccounts:
		go u.readLink(ctx) // a bridge took an account over, or gave it back
	case domain.ChangeDrafts:
		// Another window, or kith-mcp, wrote a draft: each changed one is taken
		// where nothing typed here is unsaved (loadDrafts).
		go u.loadDrafts(ctx)
	case domain.ChangeLanguages:
		go u.offerLanguages(ctx, false)
	case domain.ChangeBackupWarning:
		go u.readBackupWarning(ctx)
	case domain.ChangeThemeFiles:
		go u.readThemeFiles(ctx)
	default: // read and dropped: the window does not follow the others yet
	}
}

// configChanged takes the config as a change, however made, left it: the device file is
// read again with it, and the theme, keys, [display] and unread counts drawn from then on
// are the two files' as they are now; the profiles listed and the rooms are read again, as
// the desktop does. A device file that does not check leaves the last settings.
// shortcut: an edit of the device file alone (by hand, or the TUI's) shows only with the
// next config change or start, as the desktop's.
func (u *ui) configChanged(ctx context.Context, snap config.Snapshot) {
	u.mu.Lock()
	dev, now, had := u.device, u.pal.scheme, u.pal.themes
	u.mu.Unlock()
	if read, err := readDevice(u.devicePath); err != nil {
		log.Printf("the device file: %v (its last settings kept)", err)
	} else {
		read.Keys.FillDefaults()
		dev = read
	}
	pal := themeFrom(snap.Config.GUI.Theme, dev.GUI.Theme, readThemes(ctx, u.backend, had), now)
	source, serr := setup.UnreadSource(snap.Config.Display.Unread)
	profiles, perr := setup.Profiles(snap.Config)
	u.mu.Lock()
	u.useSettings(pal, dev)
	if serr == nil {
		u.local = source != config.UnreadNotifications
	}
	if perr == nil {
		u.profiles.names = u.profiles.names[:0:0]
		for _, p := range profiles {
			u.profiles.names = append(u.profiles.names, p.Name)
		}
	}
	page := u.settings
	u.mu.Unlock()
	u.w.Invalidate()
	if page != nil {
		go u.readBridge(ctx, page)
	}
	u.rereadRooms(ctx)
}

// attached takes losing kithd (back false) and getting it back: the banner says so,
// and what no stream replays is read again.
func (u *ui) attached(ctx context.Context, back bool) {
	u.mu.Lock()
	u.kithd.detached = !back
	if !back {
		u.verify.lost()
	} else {
		u.phone.asked = false // the previews are read again, as the rooms are below
	}
	u.mu.Unlock()
	u.w.Invalidate()
	go u.readLink(ctx)
	if back {
		go u.reloadUnread(ctx)
		go u.rereadRooms(ctx) // changed while away: no frame says so
		go u.loadRail(ctx)
		go u.loadDrafts(ctx) // written elsewhere meanwhile
		go u.readInvites(ctx)
		go u.readBackupWarning(ctx)
	}
}

func (u *ui) reloadUnread(ctx context.Context) {
	unread, err := u.backend.CachedUnread(ctx)
	if err != nil {
		log.Printf("unread: %v", err)
		return
	}
	u.mu.Lock()
	clear(u.unread)
	for _, n := range unread {
		u.unread[n.RoomID] = n
	}
	u.mu.Unlock()
	u.w.Invalidate()
}

// markRead sends a receipt for the open room's newest main-timeline message, once per
// message, while the window has focus: announced or private as send_receipts and the
// [[display.read_rule]] naming the room, its home or the sender say (domain.ResolveRead);
// then the open thread's (markThreadRead).
func (u *ui) markRead(ctx context.Context) {
	defer u.markThreadRead(ctx)
	u.mu.Lock()
	t := &u.timeline
	var newest domain.EventID
	place := domain.DownloadPlace{RoomID: string(t.room)}
	for i := len(t.msgs) - 1; i >= 0; i-- {
		if m := &t.msgs[i]; m.ThreadRoot == "" {
			newest, place.Sender, place.Person = m.ID, m.Sender, sender(*m)
			break
		}
	}
	if !u.focused || t.loading || newest == "" {
		u.mu.Unlock()
		return
	}
	room := t.room
	if newest == t.marked {
		u.mu.Unlock()
		return
	}
	t.marked = newest
	private := u.receiptPrivate(place)
	u.mu.Unlock()
	go func() {
		log.Printf("read receipt: %s at %s (private %v)", room, newest, private)
		if err := u.backend.MarkRead(ctx, room, newest, private); err != nil {
			log.Printf("read receipt: %v", err)
			u.mu.Lock()
			if u.timeline.room == room && u.timeline.marked == newest {
				u.timeline.marked = "" // the next trigger tries again
			}
			u.mu.Unlock()
		}
	}()
}

// receiptPrivate is whether a receipt at place goes private, as send_receipts and the
// [[display.read_rule]] naming its room, the room's home or the sender say.
func (u *ui) receiptPrivate(place domain.DownloadPlace) bool {
	if r, ok := u.rail.served[domain.RoomID(place.RoomID)]; ok {
		place.Space, place.SpaceLabel = r.Home, r.HomeLabel
	}
	return !domain.ResolveRead(u.display.SendsReceipts(), u.display.ReadAfter(), readRules(u.display), place).Send
}

// markThreadRead sends the open thread's receipt for its newest reply, once per reply,
// while the window has focus: its own (MSC3771), the room's position left alone, so its
// row in the room list goes once read.
func (u *ui) markThreadRead(ctx context.Context) {
	u.mu.Lock()
	t := &u.timeline
	at := -1 // the thread's newest reply
	for i := len(t.msgs) - 1; i >= 0 && t.thread != ""; i-- {
		if t.msgs[i].ThreadRoot == t.thread {
			at = i
			break
		}
	}
	var newest domain.Message
	if at >= 0 {
		newest = t.msgs[at]
	}
	if !u.focused || newest.ID == "" || newest.ID == t.threadMarked {
		u.mu.Unlock()
		return
	}
	t.threadMarked = newest.ID
	room, root := t.room, t.thread
	private := u.receiptPrivate(domain.DownloadPlace{RoomID: string(room), Thread: string(root), Sender: newest.Sender, Person: sender(newest)})
	u.mu.Unlock()
	go func() {
		if err := u.backend.MarkThreadRead(ctx, room, root, newest.ID, private); err != nil {
			log.Printf("thread receipt: %v", err)
			u.mu.Lock()
			if u.timeline.room == room && u.timeline.threadMarked == newest.ID {
				u.timeline.threadMarked = "" // the next trigger tries again
			}
			u.mu.Unlock()
		}
	}()
}

// markThreadRow marks a thread read from its row, unopened (rooms.mark_read on it), at
// its newest unread reply.
func (u *ui) markThreadRow(ctx context.Context, room domain.RoomID, th domain.ThreadUnread) {
	if th.Latest == "" {
		return
	}
	private := u.receiptPrivate(domain.DownloadPlace{RoomID: string(room), Thread: string(th.Root)})
	go func() {
		if err := u.backend.MarkThreadRead(ctx, room, th.Root, th.Latest, private); err != nil {
			log.Printf("thread receipt: %v", err)
		}
	}()
}

func (u *ui) drawnTimeline() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.timeline.drawn && !u.timeline.loading
}

func (u *ui) layout(ctx context.Context, gtx C) D {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.frame++
	gtx = u.scale.get().apply(gtx)
	paint.Fill(gtx.Ops, u.pal.background)
	if u.blur {
		gtx.Execute(key.FocusCmd{})
		u.blur = false
	}
	if u.focus != nil {
		gtx.Execute(key.FocusCmd{Tag: u.focus})
		u.focus = nil
	}
	switch {
	case u.err != "":
		return layout.UniformInset(unit.Dp(16)).Layout(gtx, material.Body1(u.th, u.err).Layout)
	case u.player != nil && u.player.full:
		return u.layoutFull(ctx, gtx)
	case u.profiles.picking || u.profiles.switching != "":
		return u.layoutProfiles(gtx)
	}
	u.measure(gtx)
	var dims D
	if u.narrow {
		u.leftWidth = 0
		dims = u.layoutPhone(ctx, gtx)
	} else {
		panes := u.panes(ctx)
		dims = layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				bar := u.layoutToolbar(ctx, gtx)
				u.topHeight = bar.Size.Y
				return bar
			}),
			layout.Rigid(func(gtx C) D {
				banner := u.layoutBanner(gtx)
				u.topHeight += banner.Size.Y
				return banner
			}),
			layout.Flexed(1, func(gtx C) D {
				if u.settings != nil {
					return u.layoutSettings(ctx, gtx)
				}
				return layout.Flex{}.Layout(gtx, panes...)
			}),
		)
	}
	u.layoutCards(ctx, gtx)
	if u.ran != nil {
		u.landCommand(ctx, gtx)
	}
	u.keys(ctx, gtx)
	u.saveDrafts(ctx)
	u.noteTyping(ctx, gtx)
	u.title()
	return dims
}

// panes are the window's columns under the toolbar: the rail when shown, the room list,
// and the open room, ruled apart.
func (u *ui) panes(ctx context.Context) []layout.FlexChild {
	rule := func(gtx C) D {
		size := image.Pt(gtx.Dp(1), gtx.Constraints.Max.Y)
		paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: size}.Op())
		return D{Size: size}
	}
	spaces, rooms := u.scale.get().columns()
	panes := []layout.FlexChild{}
	if u.railShown {
		panes = append(panes,
			layout.Rigid(func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Dp(spaces)
				gtx.Constraints.Max.X = gtx.Constraints.Min.X
				fill(gtx, u.pal.bar)
				return u.layoutRail(gtx)
			}),
			layout.Rigid(rule))
	}
	return append(panes,
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Dp(rooms)
			gtx.Constraints.Max.X = gtx.Constraints.Min.X
			fill(gtx, u.pal.surface)
			return u.layoutRooms(ctx, gtx)
		}),
		layout.Rigid(rule),
		layout.Flexed(1, func(gtx C) D { return u.layoutRoom(ctx, gtx) }))
}

// layoutCards draws the cards up over the window, in the order they stack.
func (u *ui) layoutCards(ctx context.Context, gtx C) {
	u.layoutBulk(ctx, gtx)
	if u.viewing != nil {
		u.layoutViewer(gtx)
	}
	if u.picking != nil {
		u.layoutPicker(ctx, gtx)
	}
	if u.linking != nil {
		u.layoutLinking(ctx, gtx)
	}
	if u.helping != nil {
		u.layoutHelp(gtx)
	}
	if u.revisions != nil {
		u.layoutHistory(gtx)
	}
	if u.prompting != nil {
		u.layoutPrompt(gtx)
	}
	if u.sameAs != nil {
		u.layoutSame(ctx, gtx)
	}
	if u.filing != nil {
		u.layoutFiling(ctx, gtx)
	}
	if u.people != nil {
		u.layoutPeople(ctx, gtx)
	}
	if u.person != nil {
		u.layoutPerson(ctx, gtx)
	}
	u.layoutOffers(ctx, gtx)
	u.layoutVerify(ctx, gtx) // over everything: a request may come at any time
}

// title puts the unread count in the window's title and the tray, as the desktop's tray
// badge: every room's count summed but those a silent tag holds, as its badge does
// (rooms.ts total).
func (u *ui) title() {
	n := 0
	for i := range u.rooms {
		id := u.rooms[i].ID
		if u.rail.silenced[id] {
			continue // counts_unread = false (Archived): counted as read, as on the rail
		}
		c, _ := u.unread[id].Count(u.local)
		n += c
	}
	if n == u.titled {
		return
	}
	u.titled = n
	u.tray.set(n)
	title := "kith (gio)"
	if n > 0 {
		title = fmt.Sprintf("(%d) %s", n, title)
	}
	u.w.Option(app.Title(title))
}

// layoutToolbar is the desktop's top bar: the rail's toggle, back and forward through
// the rooms opened, search and its scope, and the pages.
func (u *ui) layoutToolbar(ctx context.Context, gtx C) D {
	if u.nav.rail.Clicked(gtx) {
		u.railShown = !u.railShown
	}
	if u.nav.back.Clicked(gtx) && u.at > 0 {
		u.at--
		u.openLocked(ctx, u.history[u.at])
	}
	if u.nav.forward.Clicked(gtx) && u.at < len(u.history)-1 {
		u.at++
		u.openLocked(ctx, u.history[u.at])
	}
	if u.nav.goTo.Clicked(gtx) {
		u.goTo()
	}
	if u.nav.scope.Clicked(gtx) {
		u.searchScope = (u.searchScope + 1) % searchScope(len(scopeNames))
	}
	asked := u.nav.search.Clicked(gtx)
	for {
		ev, ok := u.search.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			asked = true
		}
	}
	if asked {
		if u.searchScope == scopeRoom && u.current == "" {
			u.searchScope = scopeAll
		}
		u.runSearch(ctx)
	}
	m := op.Record(gtx.Ops)
	dims := layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Top: unit.Dp(6), Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		gap := layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout)
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.rail, "▥", true, u.railShown) }), gap,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.back, "←", u.at > 0, false) }), gap,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.forward, "→", u.at < len(u.history)-1, false) }), gap,
			layout.Flexed(1, func(gtx C) D {
				return u.field(gtx, func(gtx C) D {
					return u.editor(&u.search, "Search: words, from:, since:, until:").Layout(gtx)
				})
			}), gap,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.scope, scopeNames[u.searchScope], true, false) }), gap,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.search, "Search", true, false) }), gap,
			layout.Rigid(func(gtx C) D { return u.button(gtx, &u.nav.goTo, "Go to", true, false) }), gap,
			layout.Rigid(u.layoutProfileButton), layout.Rigid(u.peopleButton(ctx)), gap,
			layout.Rigid(u.settingsButton(ctx)),
		)
	})
	call := m.Stop()
	paint.FillShape(gtx.Ops, u.pal.bar, clip.Rect{Max: dims.Size}.Op())
	call.Add(gtx.Ops)
	line := image.Rect(0, dims.Size.Y-gtx.Dp(1), dims.Size.X, dims.Size.Y)
	paint.FillShape(gtx.Ops, u.pal.border, clip.Rect(line).Op())
	return dims
}

// button is a raised button with label; a disabled one is muted and does nothing, an
// on one is in the selection color.
func (u *ui) button(gtx C, btn *widget.Clickable, label string, enabled, on bool) D {
	bg, fg := u.pal.raised, u.pal.text
	switch {
	case !enabled:
		fg = u.pal.muted
	case on:
		bg = u.pal.selection
	}
	if !enabled {
		gtx = gtx.Disabled()
	}
	return btn.Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		dims := layout.Inset{Left: unit.Dp(10), Right: unit.Dp(10), Top: unit.Dp(5), Bottom: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
			l := material.Body2(u.th, label)
			l.Color = fg
			return l.Layout(gtx)
		})
		call := m.Stop()
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: dims.Size}, gtx.Dp(6)).Op(gtx.Ops))
		call.Add(gtx.Ops)
		return dims
	})
}

// editor is e drawn with hint in the muted color.
func (u *ui) editor(e *widget.Editor, hint string) material.EditorStyle {
	st := material.Editor(u.th, e, hint)
	st.HintColor = u.pal.muted
	return st
}

// field is an input's box: raised, bordered, rounded.
func (u *ui) field(gtx C, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	dims := widget.Border{Color: u.pal.border, Width: unit.Dp(1), CornerRadius: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Top: unit.Dp(5), Bottom: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return w(gtx)
		})
	})
	call := m.Stop()
	paint.FillShape(gtx.Ops, u.pal.raised, clip.UniformRRect(image.Rectangle{Max: dims.Size}, gtx.Dp(6)).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return dims
}

func (u *ui) layoutRooms(ctx context.Context, gtx C) D {
	if u.rooms == nil {
		return layout.UniformInset(unit.Dp(12)).Layout(gtx, material.Body2(u.th, "Loading rooms").Layout)
	}
	if u.searching != nil {
		return u.layoutSearch(ctx, gtx)
	}
	shown, places := u.filterEvents(ctx, gtx)
	if len(u.placeBtns) != len(u.rail.rows) {
		u.placeBtns = make([]widget.Clickable, len(u.rail.rows))
	}
	u.askThreads(ctx, shown)
	rows := u.listRows(shown)
	cursor := u.cursorRow(rows)
	// The open thread's row, when listed, is the one selected; else the open room's.
	threadListed := slices.ContainsFunc(rows, func(r listRow) bool {
		return r.more == 0 && r.thread.Root != "" && r.thread.Root == u.timeline.thread
	})
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			if u.narrow && !u.phone.filtering {
				return D{}
			}
			return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx C) D {
				return u.field(gtx, u.editor(&u.filter, "Go to a room or place (Ctrl+K)").Layout)
			})
		}),
		layout.Flexed(1, func(gtx C) D {
			invites := u.inviteRows()
			return material.List(u.th, &u.roomList).Layout(gtx, invites+len(rows)+len(places), func(gtx C, j int) D {
				if j < invites {
					return u.layoutInviteRow(ctx, gtx, j)
				}
				j -= invites
				if j < len(rows) {
					return u.layoutListRow(ctx, gtx, rows[j], u.rowOpen(rows[j], threadListed), u.pane == paneRooms && j == cursor)
				}
				return u.layoutPlaceRow(gtx, places[j-len(rows)])
			})
		}),
	)
}

// filterEvents takes the Go to field's keys: Esc clears it, Enter opens the first room
// it shows, else goes to the first place. It answers the rooms and places shown then.
func (u *ui) filterEvents(ctx context.Context, gtx C) (shown []int, places []int) {
	shown, places = u.filtered(), u.places()
	for {
		ev, ok := gtx.Event(key.Filter{Focus: &u.filter, Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			u.filter.SetText("")
			u.focus = &u.composer
		}
	}
	for {
		ev, ok := u.filter.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			switch {
			case len(shown) > 0:
				u.filter.SetText("")
				u.openLocked(ctx, u.rooms[shown[0]].ID)
			case len(places) > 0:
				u.goToPlace(places[0])
			}
			shown, places = u.filtered(), u.places()
		}
	}
	return shown, places
}

// rowOpen is whether r is what the window has open: the open thread's row when that is
// listed, else the open room's.
func (u *ui) rowOpen(r listRow, threadListed bool) bool {
	if u.rooms[r.room].ID != u.current {
		return false
	}
	if r.key() == (rowKey{}) {
		return !threadListed
	}
	return r.more == 0 && r.thread.Root == u.timeline.thread
}

// filtered is the indexes of the rooms the list shows: the rail row's, or while the
// filter has text, as the desktop's switcher (switcher.ts): every room whose name,
// members or ID hold each word typed, whichever row it is in, those with unread first.
func (u *ui) filtered() []int {
	typed := u.filter.Text()
	shown := make([]int, 0, len(u.rooms))
	var unread []int
	for i := range u.rooms {
		room := &u.rooms[i]
		switch {
		case strings.TrimSpace(typed) == "":
			if u.inRow(room.ID) || room.ID == u.current && u.stickyRow() {
				shown = append(shown, i)
			}
		case holdsAll(typed, u.roomName(*room), room.DisplayName(), strings.Join(room.Members, " "), string(room.ID)):
			if c, _ := u.unread[room.ID].Count(u.local); c > 0 {
				unread = append(unread, i)
			} else {
				shown = append(shown, i)
			}
		}
	}
	return append(unread, shown...)
}

// places is the rail rows whose label or key hold each word typed in the filter, which
// the switcher offers after the rooms; none while it is empty.
// shortcut: reached by click or by Enter when no room matches, not by the room list's
// cursor.
func (u *ui) places() []int {
	typed := u.filter.Text()
	if strings.TrimSpace(typed) == "" {
		return nil
	}
	var out []int
	for i := range u.rail.rows {
		if row := &u.rail.rows[i]; holdsAll(typed, row.Label, row.Key) {
			out = append(out, i)
		}
	}
	return out
}

// holdsAll is whether texts hold every word of typed, in any case.
func holdsAll(typed string, texts ...string) bool {
	all := strings.ToLower(strings.Join(texts, " "))
	for w := range strings.FieldsSeq(strings.ToLower(typed)) {
		if !strings.Contains(all, w) {
			return false
		}
	}
	return true
}

// goToPlace shows rail row i's rooms, the filter emptied.
func (u *ui) goToPlace(i int) {
	u.filter.SetText("")
	u.rail.sel = i
	u.roomList.Position = layout.Position{}
	reveal(&u.rail.list.List, i, len(u.rail.rows))
}

// openLocked is open called with mu held.
func (u *ui) openLocked(ctx context.Context, room domain.RoomID) {
	u.mu.Unlock()
	u.open(ctx, room)
	u.mu.Lock()
}

// layoutListRow is a row of the room list: a room's, a thread's or a count's. open is
// whether it is the room or thread shown, cursor whether the keys are on it.
func (u *ui) layoutListRow(ctx context.Context, gtx C, row listRow, open, cursor bool) D {
	btn := &u.roomBtns[row.room]
	if row.key() != (rowKey{}) {
		if btn = u.rowBtns[row.key()]; btn == nil {
			btn = new(widget.Clickable)
			u.rowBtns[row.key()] = btn
		}
	}
	picking, isRoom := u.bulk != nil && !u.bulk.places, row.key() == (rowKey{})
	if u.tapped(gtx, btn) {
		switch {
		case picking && isRoom:
			u.pickRoom(u.rooms[row.room].ID)
		case !picking:
			u.enterRow(ctx, row)
		}
	}
	if isRoom && !picking && u.held(gtx, btn) {
		if u.narrow {
			u.roomSheet(u.rooms[row.room])
		} else {
			u.selectRoom(u.rooms[row.room].ID) // the desktop has no sheet
		}
	}
	m := op.Record(gtx.Ops)
	var dims D
	switch {
	case isRoom && picking:
		dims = layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.layoutCheck(gtx, u.roomPicked(u.rooms[row.room].ID)) }),
			layout.Flexed(1, func(gtx C) D { return u.layoutRoomRow(ctx, gtx, btn, row.room) }))
	case isRoom:
		dims = u.layoutRoomRow(ctx, gtx, btn, row.room)
	default:
		dims = btn.Layout(gtx, func(gtx C) D { return u.layoutThreadRow(gtx, row) })
	}
	call := m.Stop()
	r := image.Rectangle{Min: image.Pt(gtx.Dp(4), 0), Max: image.Pt(dims.Size.X-gtx.Dp(4), dims.Size.Y)}
	if open {
		paint.FillShape(gtx.Ops, u.pal.selection, clip.UniformRRect(r, gtx.Dp(6)).Op(gtx.Ops))
	}
	if cursor {
		u.outline(gtx, r)
	}
	call.Add(gtx.Ops)
	return dims
}

// layoutRoomRow is room i's row: its picture, name and unread, and before them, when it
// has thread rows, the fold that hides or shows them.
func (u *ui) layoutRoomRow(ctx context.Context, gtx C, btn *widget.Clickable, i int) D {
	room := u.rooms[i]
	threads := 0
	if u.display.Threads.Mode() != config.ThreadsNever && !room.IsInvite() && !u.rail.silenced[room.ID] {
		threads = len(u.threadsUnder(room.ID))
	}
	if u.foldBtns[i].Clicked(gtx) {
		u.foldThreads(room.ID)
	}
	if u.narrow {
		return u.layoutPhoneRoomRow(ctx, gtx, btn, room)
	}
	n := u.unread[room.ID]
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.layoutFold(gtx, i, threads > 0) }),
		layout.Flexed(1, func(gtx C) D {
			return btn.Layout(gtx, func(gtx C) D {
				return layout.Inset{Left: unit.Dp(2), Right: unit.Dp(12), Top: unit.Dp(4), Bottom: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return u.layoutFace(ctx, gtx, face{room: room.ID}, room.Picture, string(room.ID), u.roomName(room), 24)
						}),
						layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
						layout.Flexed(1, func(gtx C) D {
							l := material.Body1(u.th, u.roomName(room))
							l.MaxLines = 1
							if n.HasUnread(u.local) {
								l.Font.Weight = font.Bold
							} else {
								l.Color = u.pal.muted
							}
							return l.Layout(gtx)
						}),
						layout.Rigid(func(gtx C) D { return u.layoutRoomUnread(gtx, n) }),
					)
				})
			})
		}),
	)
}

// layoutFold is room i's fold, ▾ or ▸, when it has thread rows; a gap its width when not.
func (u *ui) layoutFold(gtx C, i int, hasThreads bool) D {
	gtx.Constraints.Min.X = gtx.Dp(14)
	if !hasThreads {
		return D{Size: image.Pt(gtx.Constraints.Min.X, 0)}
	}
	mark := "▾"
	if u.display.Threads.Folds(string(u.rooms[i].ID)) {
		mark = "▸"
	}
	return u.foldBtns[i].Layout(gtx, func(gtx C) D {
		l := material.Caption(u.th, mark)
		l.Color, l.Alignment = u.pal.muted, gtext.End
		return l.Layout(gtx)
	})
}

// layoutRoomUnread is a room's unread: a badge with mentions, a count without, a dot
// when marked unread.
func (u *ui) layoutRoomUnread(gtx C, n domain.Unread) D {
	count, highlights := n.Count(u.local)
	switch {
	case highlights > 0:
		return u.badge(gtx, fmt.Sprint(count), true)
	case count > 0:
		l := material.Caption(u.th, fmt.Sprint(count))
		l.Color = u.pal.muted
		return l.Layout(gtx)
	case n.Marked:
		return u.badge(gtx, "•", false)
	}
	return D{}
}

// layoutThreadRow is a thread's row under its room, its marker pointing up at it: the
// root's text and its unread replies; or a count's, of the threads not listed.
func (u *ui) layoutThreadRow(gtx C, row listRow) D {
	label := threadLabel(row.thread)
	if row.more > 0 {
		label = fmt.Sprintf("+%d more threads", row.more)
		if row.more == 1 {
			label = "+1 more thread"
		}
	}
	return layout.Inset{Left: unit.Dp(30), Right: unit.Dp(12), Top: unit.Dp(3), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				l := material.Body2(u.th, u.display.Threads.RowMark()+" ")
				l.Color = u.pal.muted
				return l.Layout(gtx)
			}),
			layout.Flexed(1, func(gtx C) D {
				l := material.Body2(u.th, label)
				l.MaxLines = 1
				if row.more > 0 || row.thread.Unread == 0 {
					l.Color = u.pal.muted
				} else {
					l.Font.Weight = font.Bold
				}
				return l.Layout(gtx)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
			layout.Rigid(func(gtx C) D {
				switch th := row.thread; {
				case row.more > 0:
				case th.Mentions > 0:
					return u.badge(gtx, fmt.Sprint(th.Unread), true)
				case th.Unread > 0:
					l := material.Caption(u.th, fmt.Sprint(th.Unread))
					l.Color = u.pal.muted
					return l.Layout(gtx)
				}
				return D{}
			}),
		)
	})
}

// layoutPlaceRow is rail row i offered by the switcher: a click goes to it.
func (u *ui) layoutPlaceRow(gtx C, i int) D {
	if u.placeBtns[i].Clicked(gtx) {
		u.goToPlace(i)
	}
	return u.placeBtns[i].Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: unit.Dp(10), Right: unit.Dp(12), Top: unit.Dp(6), Bottom: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, func(gtx C) D {
					l := material.Body1(u.th, u.rail.rows[i].Label)
					l.MaxLines = 1
					return l.Layout(gtx)
				}),
				layout.Rigid(func(gtx C) D {
					l := material.Caption(u.th, "place")
					l.Color = u.pal.muted
					return l.Layout(gtx)
				}),
			)
		})
	})
}

// badge is a count in a pill: red when it holds a mention, else the accent.
func (u *ui) badge(gtx C, text string, mention bool) D {
	bg, fg := u.pal.badgeColors(mention)
	l := material.Caption(u.th, text)
	l.Color, l.Font.Weight = fg, font.Bold
	m := op.Record(gtx.Ops)
	dims := layout.Inset{Left: unit.Dp(7), Right: unit.Dp(7), Top: unit.Dp(1), Bottom: unit.Dp(1)}.Layout(gtx, l.Layout)
	call := m.Stop()
	r := dims.Size.Y / 2
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: dims.Size}, r).Op(gtx.Ops))
	call.Add(gtx.Ops)
	return dims
}

func (u *ui) layoutRoom(ctx context.Context, gtx C) D {
	if u.current == "" {
		return D{Size: gtx.Constraints.Max}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.layoutHeader(ctx, gtx) }),
		layout.Rigid(u.layoutPlayer),
		layout.Flexed(1, func(gtx C) D {
			main := func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D { return u.layoutTimeline(ctx, gtx) }),
					layout.Rigid(u.layoutTyping),
					layout.Rigid(func(gtx C) D { return u.layoutStatus(gtx, &u.composer) }),
					layout.Rigid(func(gtx C) D {
						return u.layoutEditor(ctx, gtx, &u.composer, &u.attachBtn, "A message", "")
					}),
				)
			}
			switch {
			case u.timeline.thread == "":
				return main(gtx)
			case u.narrow:
				return u.layoutThread(ctx, gtx) // no room beside it: back returns to the room
			}
			return layout.Flex{}.Layout(gtx,
				layout.Flexed(1, main),
				layout.Rigid(func(gtx C) D {
					size := image.Pt(gtx.Dp(1), gtx.Constraints.Max.Y)
					paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: size}.Op())
					return D{Size: size}
				}),
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = min(gtx.Dp(380), gtx.Constraints.Max.X)
					gtx.Constraints.Max.X = gtx.Constraints.Min.X
					return u.layoutThread(ctx, gtx)
				}),
			)
		}),
	)
}

// layoutHeader is the open room's face and name over its timeline.
func (u *ui) layoutHeader(ctx context.Context, gtx C) D {
	i := slices.IndexFunc(u.rooms, func(r domain.Room) bool { return r.ID == u.current })
	if i < 0 {
		return D{}
	}
	room := u.rooms[i]
	m := op.Record(gtx.Ops)
	dims := layout.Inset{Left: unit.Dp(14), Right: unit.Dp(14), Top: unit.Dp(8), Bottom: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if !u.narrow {
					return D{}
				}
				return layout.Inset{Right: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
					b := material.IconButton(u.th, &u.phone.leave, backIcon, "Back")
					// The room's face's size (26dp) beside it.
					b.Background, b.Color, b.Size, b.Inset = u.pal.bar, u.pal.text, unit.Dp(18), layout.UniformInset(unit.Dp(4))
					return b.Layout(gtx)
				})
			}),
			layout.Rigid(func(gtx C) D {
				return u.layoutFace(ctx, gtx, face{room: room.ID}, room.Picture, string(room.ID), u.roomName(room), 26)
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
			layout.Flexed(1, func(gtx C) D {
				l := material.Subtitle1(u.th, u.roomName(room))
				l.Font.Weight, l.MaxLines = font.Bold, 1
				return l.Layout(gtx)
			}),
		)
	})
	call := m.Stop()
	paint.FillShape(gtx.Ops, u.pal.bar, clip.Rect{Max: dims.Size}.Op())
	call.Add(gtx.Ops)
	line := image.Rect(0, dims.Size.Y-gtx.Dp(1), dims.Size.X, dims.Size.Y)
	paint.FillShape(gtx.Ops, u.pal.border, clip.Rect(line).Op())
	u.headerHeight = dims.Size.Y
	return dims
}

func (u *ui) layoutTimeline(ctx context.Context, gtx C) D {
	t := &u.timeline
	t.shown = t.shown[:0]
	for i := range t.msgs {
		if isMain(t.msgs[i]) {
			t.shown = append(t.shown, i)
		}
	}
	if t.jump != "" {
		u.seek(ctx)
	}
	if t.err != "" && len(t.shown) == 0 {
		l := material.Body2(u.th, t.err)
		l.Color = u.pal.lost
		return layout.UniformInset(unit.Dp(12)).Layout(gtx, l.Layout)
	}
	view := image.Rectangle{Max: gtx.Constraints.Max}
	turned := t.size.X != 0 && t.size.X != view.Max.X
	t.size = view.Max
	area := clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops)
	event.Op(gtx.Ops, &t.span) // under every message: the drags of a span (span.go)
	u.spanEvents(gtx, t)
	heights := map[int]int{}
	dims := material.List(u.th, &t.list).Layout(gtx, len(t.shown), func(gtx C, k int) D {
		d := u.layoutMessage(ctx, gtx, t, t.shown, k, false)
		heights[k] = d.Size.Y
		return d
	})
	area.Pop()
	t.textBoxes(heights)
	if p := u.player; p != nil && p.inRow {
		// The timeline is the room pane's first row under its header and no dock.
		at := u.inset.Add(image.Pt(u.leftWidth, u.topHeight+u.headerHeight))
		box := t.videoBox(p.msg.ID, heights, view)
		if box.Empty() && turned && !p.at.Empty() { // the rows moved as the phone turned: back to the video
			if k := slices.IndexFunc(t.shown, func(i int) bool { return t.msgs[i].ID == p.msg.ID }); k >= 0 {
				t.list.ScrollTo(k)
				gtx.Execute(op.InvalidateCmd{})
			}
		}
		u.place(box.Add(at))
	}
	if len(t.msgs) > 0 {
		t.drawn = true
	}
	if t.list.Position.First == 0 && t.next != "" && !t.loading && len(t.msgs) > 0 {
		t.loading = true
		go u.older(ctx, t.room, t.next, pageSize)
	}
	return dims
}

// layoutMessage draws the k-th of list (indexes of t.msgs, the main timeline's or a
// thread's): a sender's run starts with their face, name and time under a faint line.
// In the main timeline a thread hangs beneath its anchor as a summary that opens it.
func (u *ui) layoutMessage(ctx context.Context, gtx C, t *timeline, list []int, k int, inThread bool) D {
	m := t.msgs[list[k]]
	prev := -1
	if k > 0 {
		prev = list[k-1]
	}
	st := t.stateOf(m.ID)
	st.rowsY, st.textSize = 0, image.Point{}
	newDay := prev < 0 || !sameDay(t.msgs[prev].Timestamp, m.Timestamp)
	newSince := !inThread && prev >= 0 && t.msgs[prev].ID == t.unreadFrom && u.display.ShowUnreadLine()
	head := newDay || newSince || t.msgs[prev].Sender != m.Sender ||
		m.Timestamp.Sub(t.msgs[prev].Timestamp) > 10*time.Minute
	var rows []layout.FlexChild
	if newDay {
		rows = append(rows, stacked(&st.rowsY, func(gtx C) D { return u.layoutDay(gtx, m.Timestamp) }))
	}
	if newSince {
		rows = append(rows, stacked(&st.rowsY, u.layoutNew))
	} else if head && !newDay {
		rows = append(rows, stacked(&st.rowsY, func(gtx C) D {
			return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
				size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(1))
				paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: size}.Op())
				return D{Size: size}
			})
		}))
	}
	var body []layout.FlexChild
	if head {
		body = append(body, stacked(&st.bodyY, func(gtx C) D { return u.layoutSenderLine(gtx, t, m) }))
	}
	if m.ReplyTo != "" && !m.Redacted {
		body = append(body, stacked(&st.bodyY, func(gtx C) D { return u.layoutReplyTo(ctx, gtx, t, st, m) }))
	}
	body = append(body, u.messageContent(ctx, gtx, t, st, m, inThread)...)
	if !inThread {
		body = append(body, u.threadSummaries(ctx, gtx, t, m)...)
	}
	rows = append(rows, layout.Rigid(func(gtx C) D { return u.layoutMessageRow(ctx, gtx, t, st, m, head, inThread, body) }))
	if selected := inThread && u.pane == paneThread && m.ID == t.threadSel || !inThread && u.pane == paneTimeline && m.ID == t.sel; !selected {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	}
	rec := op.Record(gtx.Ops)
	dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	call := rec.Stop()
	paint.FillShape(gtx.Ops, u.faint(0x14), clip.Rect{Max: dims.Size}.Op())
	bar := image.Rect(0, 0, gtx.Dp(3), dims.Size.Y)
	paint.FillShape(gtx.Ops, u.pal.accent, clip.Rect(bar).Op())
	call.Add(gtx.Ops)
	return dims
}

// layoutSenderLine is the head of a sender's run: their name in their color, and the time.
func (u *ui) layoutSenderLine(gtx C, t *timeline, m domain.Message) D {
	return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			l := material.Body1(u.th, sender(m))
			l.Font.Weight = font.Bold
			l.Color = t.color(m.Sender)
			return l.Layout(gtx)
		}),
		layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D {
			l := material.Caption(u.th, m.Timestamp.Local().Format("3:04 PM"))
			l.Color = u.pal.muted
			return l.Layout(gtx)
		}),
	)
}

// messageContent is what m says: its poll, picture, player or file, its text, whether
// it was edited, and its reactions; the clicks on them taken.
func (u *ui) messageContent(ctx context.Context, gtx C, t *timeline, st *msgState, m domain.Message, inThread bool) []layout.FlexChild {
	var out []layout.FlexChild
	switch {
	case m.Redacted:
	case m.Poll != nil:
		out = append(out, stacked(&st.bodyY, func(gtx C) D { return u.layoutPoll(ctx, gtx, t, st, m) }))
	case m.Media.IsImage():
		if st.image.Clicked(gtx) {
			if p := t.images[m.ID]; p != nil && p.ok {
				u.viewImage(ctx, t.room, m.ID, p)
			}
		}
		out = append(out, stacked(&st.bodyY, func(gtx C) D {
			return st.image.Layout(gtx, func(gtx C) D { return u.layoutImage(ctx, gtx, t, m) })
		}))
	case m.Media != nil && u.player != nil && u.player.msg.ID == m.ID && inThread != isMain(m) && u.inPlace(u.player):
		out = append(out, stacked(&st.bodyY, func(gtx C) D { return u.layoutInRow(gtx, st, m) }))
	case m.Media != nil && (m.Media.Type == domain.MediaVideo || m.Media.Type == domain.MediaAudio):
		if st.media.Clicked(gtx) {
			u.play(ctx, m)
		}
		out = append(out, stacked(&st.bodyY, func(gtx C) D { return u.layoutPlayable(ctx, gtx, t, st, m) }))
	case m.Media != nil:
		out = append(out, stacked(&st.bodyY, func(gtx C) D { return u.layoutSave(ctx, gtx, m) }))
	}
	if txt := text(m); txt != "" && (m.Poll == nil || m.Redacted) && (m.Media == nil || txt != m.Media.Name) {
		out = append(out, stacked(&st.bodyY, func(gtx C) D {
			d := u.layoutText(gtx, st, m, txt)
			st.textAt, st.textSize = st.bodyAt.Add(image.Pt(0, st.bodyY)), d.Size
			return d
		}))
	}
	if m.Edited && !m.Redacted {
		if st.history.Clicked(gtx) {
			u.openHistory(ctx, m)
		}
		out = append(out, layout.Rigid(func(gtx C) D {
			l := material.Caption(u.th, "(edited)")
			l.Color = u.pal.muted
			return st.history.Layout(gtx, l.Layout)
		}))
	}
	if rs := t.reactions[m.ID]; len(rs) > 0 && !m.Redacted {
		rtl := seltext.RightToLeft(text(m))
		out = append(out, layout.Rigid(func(gtx C) D { return u.layoutReactions(gtx, rs, rtl) }))
	}
	return out
}

// threadSummaries are the threads hanging under m in the main timeline, each a summary
// that opens it.
func (u *ui) threadSummaries(ctx context.Context, gtx C, t *timeline, m domain.Message) []layout.FlexChild {
	var out []layout.FlexChild
	threads := t.threads[m.ID]
	for i := range threads {
		th := &threads[i]
		btn := t.threadBtns[th.Root]
		if btn == nil {
			btn = new(widget.Clickable)
			t.threadBtns[th.Root] = btn
		}
		if btn.Clicked(gtx) {
			u.openThread(ctx, th.Root)
		}
		out = append(out, layout.Rigid(func(gtx C) D {
			replies := "1 reply"
			if th.Count != 1 {
				replies = fmt.Sprintf("%d replies", th.Count)
			}
			l := material.Caption(u.th, replies+" · "+th.LatestSenderName)
			l.Color, l.Font.Weight = u.pal.link, font.Bold
			return layout.Inset{Top: unit.Dp(2)}.Layout(gtx, func(gtx C) D { return btn.Layout(gtx, l.Layout) })
		}))
	}
	return out
}

// layoutMessageRow is m's row: the face at the head of a run (a gap the face's width
// otherwise), then body, which a click selects and a right-click copies.
func (u *ui) layoutMessageRow(ctx context.Context, gtx C, t *timeline, st *msgState, m domain.Message, head, inThread bool, body []layout.FlexChild) D {
	const faceSize = 32
	top := unit.Dp(1)
	if head {
		top = unit.Dp(8)
	}
	rowTop, faceW := st.rowsY, 0
	return layout.Inset{Left: unit.Dp(14), Right: unit.Dp(16), Top: top}.Layout(gtx, func(gtx C) D {
		return layout.Flex{}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if !head {
					faceW = gtx.Dp(faceSize)
					return D{Size: image.Pt(faceW, 0)}
				}
				version := t.pictures[m.Sender]
				d := u.layoutFace(ctx, gtx, face{room: t.room, person: m.Sender}, version, m.Sender, sender(m), faceSize)
				faceW = d.Size.X
				return d
			}),
			layout.Rigid(layout.Spacer{Width: unit.Dp(10)}.Layout),
			layout.Flexed(1, func(gtx C) D {
				// The column starts past the inset, the face and the gap: the body's origin.
				st.bodyAt, st.bodyY = image.Pt(gtx.Dp(14)+faceW+gtx.Dp(10), rowTop+gtx.Dp(top)), 0
				held := func() {}
				if u.narrow && !inThread {
					held = func() {
						st.text.EndPress() // lifting the finger then opens no link under it
						u.messageSheet(m)
					}
				}
				return u.copyable(gtx, &st.touch, text(m), func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, body...)
				}, func() {
					if inThread {
						t.threadSel, u.pane = m.ID, paneThread
					} else {
						t.sel, u.pane = m.ID, paneTimeline
					}
				}, held)

			}),
		)
	})
}

// outline is the keys' cursor around r.
func (u *ui) outline(gtx C, r image.Rectangle) {
	rr := clip.UniformRRect(r, gtx.Dp(6))
	paint.FillShape(gtx.Ops, u.pal.accent, clip.Stroke{Path: rr.Path(gtx.Ops), Width: float32(gtx.Dp(1.5))}.Op())
}

// stateOf is id's widgets, made on first use.
func (t *timeline) stateOf(id domain.EventID) *msgState {
	st := t.state[id]
	if st == nil {
		st = new(msgState)
		t.state[id] = st
	}
	return st
}

// layoutImage draws an image message at most 360×300dp, holding its box while it loads.
func (u *ui) layoutImage(ctx context.Context, gtx C, t *timeline, m domain.Message) D {
	maxW, maxH := gtx.Dp(360), gtx.Dp(300)
	p := t.images[m.ID]
	if p == nil {
		p = new(picture)
		t.images[m.ID] = p
		go u.loadImage(ctx, t.room, m.ID, p, maxW, maxH, false)
	}
	p.drawn = u.frame
	gif := m.Media.Mime == "image/gif"
	if !p.ok {
		w, h := maxW, maxH/2
		if m.Media.Width > 0 && m.Media.Height > 0 {
			w, h = u.mediaSize(gtx, gif, m.Media.Width, m.Media.Height, maxW, maxH)
		}
		size := image.Pt(w, h)
		paint.FillShape(gtx.Ops, u.faint(0x10), clip.Rect{Max: size}.Op())
		return D{Size: size}
	}
	b := p.op.Size()
	w, h := u.mediaSize(gtx, gif, b.X, b.Y, maxW, maxH)
	if p.preview && m.Media.Width > 0 && m.Media.Height > 0 {
		w, h = u.mediaSize(gtx, gif, m.Media.Width, m.Media.Height, maxW, maxH) // the preview drawn at the whole one's size
	}
	gtx.Constraints = layout.Exact(image.Pt(w, h))
	return widget.Image{Src: p.op, Fit: widget.Contain}.Layout(gtx)
}

// layoutPlayable is a video or recording not playing, which a click plays: a recording's
// bar, a video's thumbnail with ▶ over it once it loads, else ▶ and its name (a network
// with no thumbnails, the bridge out of reach).
func (u *ui) layoutPlayable(ctx context.Context, gtx C, t *timeline, st *msgState, m domain.Message) D {
	name := fmt.Sprintf("▶ %s", m.Media.Name)
	if !m.Media.IsVideo() {
		return u.recordingRow(gtx, m, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &st.media, playIcon, "Play "+m.Media.Name, false) }),
				layout.Flexed(1, func(gtx C) D { return u.barSlider(new(widget.Float))(gtx.Disabled()) }),
			)
		})
	}
	maxW, maxH := gtx.Dp(360), gtx.Dp(300)
	p := t.images[m.ID]
	if p == nil {
		p = new(picture)
		t.images[m.ID] = p
		go u.loadImage(ctx, t.room, m.ID, p, maxW, maxH, true)
	}
	p.drawn = u.frame
	if !p.ok {
		return u.button(gtx, &st.media, name, true, false)
	}
	b := p.op.Size()
	w, h := u.mediaSize(gtx, true, b.X, b.Y, maxW, maxH)
	if m.Media.Width > 0 && m.Media.Height > 0 {
		w, h = u.mediaSize(gtx, true, m.Media.Width, m.Media.Height, maxW, maxH) // the thumbnail drawn at the video's size
	}
	size := image.Pt(w, h)
	return st.media.Layout(gtx, func(gtx C) D {
		semantic.Button.Add(gtx.Ops)
		semantic.DescriptionOp("Play " + m.Media.Name).Add(gtx.Ops)
		gtx.Constraints = layout.Exact(size)
		widget.Image{Src: p.op, Fit: widget.Contain}.Layout(gtx)
		disc := gtx.Dp(48)
		defer op.Offset(image.Pt((w-disc)/2, (h-disc)/2)).Push(gtx.Ops).Pop()
		paint.FillShape(gtx.Ops, color.NRGBA{A: 0x99}, clip.Ellipse{Max: image.Pt(disc, disc)}.Op(gtx.Ops))
		pad := disc / 5
		defer op.Offset(image.Pt(pad, pad)).Push(gtx.Ops).Pop()
		gtx.Constraints = layout.Exact(image.Pt(disc-2*pad, disc-2*pad))
		playIcon.Layout(gtx, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
		return D{Size: size}
	})
}

// recordingRow is a recording in its message: its name, but a voice note's, over a bar of w.
func (u *ui) recordingRow(gtx C, m domain.Message, w layout.Widget) D {
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(360))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			switch strings.ToLower(strings.TrimSpace(m.Media.Name)) {
			case "", "audio", "m.audio", domain.VoiceMessage: // what bridges call one
				return D{}
			}
			l := material.Caption(u.th, m.Media.Name)
			l.MaxLines = 1
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D { return u.strip(gtx, w) }),
	)
}

// loadImage reads and decodes an image message's picture, or a video's thumbnail (poster:
// its preview, all a video has to draw), in one of the window's few image slots. One whose turn comes after it left the screen (the last frame did not
// draw it: scrolled past) is dropped, read again once drawn again; idle, no frame passes,
// so what is on screen stays.
func (u *ui) loadImage(ctx context.Context, room domain.RoomID, id domain.EventID, p *picture, maxW, maxH int, poster bool) {
	u.imageSlots <- struct{}{}
	defer func() { <-u.imageSlots }()
	u.mu.Lock()
	gone := p.drawn != u.frame
	if t := &u.timeline; gone && t.room == room && t.images[id] == p {
		delete(t.images, id)
	}
	u.mu.Unlock()
	if gone {
		return
	}
	var data []byte
	var err error
	if poster {
		data, err = u.backend.LoadPreview(ctx, room, id, previewSide)
	} else {
		data, err = u.backend.LoadImage(ctx, room, id)
	}
	preview := false
	if !poster && connect.CodeOf(err) == connect.CodeUnavailable {
		// The bridge out of reach: the preview kith-proxy keeps, as the desktop shows it.
		if small, perr := u.backend.LoadPreview(ctx, room, id, previewSide); perr == nil {
			data, err, preview = small, nil, true
		}
	}
	var img paint.ImageOp
	if err == nil {
		img, err = decode(data, maxW, maxH)
	}
	u.mu.Lock()
	switch {
	case err != nil && poster: // a video without a thumbnail keeps its ▶ button: nothing to say
		p.err = err
	case err != nil:
		p.err = err
		log.Printf("image %s: %v", id, err)
	default:
		p.op, p.ok, p.preview = img, true, preview
	}
	u.mu.Unlock()
	u.w.Invalidate()
}

// previewSide is the longer side of the preview asked for a picture that does not load
// whole, as the desktop asks it (desktop/src/main/media.ts).
const previewSide = 320

// decode reads an image scaled down to fit maxW×maxH px, ready to draw. Kept at full
// size, every photo scrolled past held megabytes for as long as its room was open.
func decode(data []byte, maxW, maxH int) (paint.ImageOp, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return paint.ImageOp{}, fmt.Errorf("decode the picture: %w", err)
	}
	b := img.Bounds()
	w, h := fit(b.Dx(), b.Dy(), maxW, maxH)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	} else {
		// A camera photo is ten times the size drawn: CatmullRom over all of it is
		// 380 ms. A cheap step to twice the size first leaves it 25 ms, alike to see.
		src := img
		if b.Dx() > 2*w && b.Dy() > 2*h {
			mid := image.NewRGBA(image.Rect(0, 0, 2*w, 2*h))
			draw.ApproxBiLinear.Scale(mid, mid.Bounds(), img, b, draw.Src, nil)
			src, b = mid, mid.Bounds()
		}
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	}
	return paint.NewImageOp(dst), nil
}

// viewImage shows p, an image message's picture, over the window at once, and the image at
// full size once read: the timeline keeps only the size it draws.
func (u *ui) viewImage(ctx context.Context, room domain.RoomID, id domain.EventID, p *picture) {
	shown := &p.op
	u.viewing = shown
	go func() {
		data, err := u.backend.LoadImage(ctx, room, id)
		var full paint.ImageOp
		if err == nil {
			full, err = decode(data, math.MaxInt, math.MaxInt)
		}
		if err != nil {
			log.Printf("image %s: %v", id, err)
			return
		}
		u.mu.Lock()
		if u.viewing == shown {
			u.viewing = &full
		}
		u.mu.Unlock()
		u.w.Invalidate()
	}()
}

// measure keeps what this frame's window size decides: laid out for a phone, held
// upright, and where the room pane starts.
func (u *ui) measure(gtx C) {
	u.narrow = gtx.Constraints.Max.X < gtx.Dp(narrowWidth)
	u.upright = u.narrow && gtx.Constraints.Max.Y > gtx.Constraints.Max.X
	spaces, rooms := u.scale.get().columns()
	u.leftWidth = gtx.Dp(rooms) + gtx.Dp(1)
	if u.railShown {
		u.leftWidth += gtx.Dp(spaces) + gtx.Dp(1)
	}
}

// mediaSize is how big a picture of w×h is drawn in the timeline: fitted into maxW×maxH,
// or, a video or GIF (moving) on a phone held upright, as wide as the timeline, however
// tall that makes it.
func (u *ui) mediaSize(gtx C, moving bool, w, h, maxW, maxH int) (int, int) {
	if moving && u.upright {
		full := gtx.Constraints.Max.X
		return full, max(1, h*full/max(1, w))
	}
	return fit(w, h, maxW, maxH)
}

// fit scales w×h down to fit maxW×maxH, never up.
func fit(w, h, maxW, maxH int) (int, int) {
	scale := min(1, float64(maxW)/float64(w), float64(maxH)/float64(h))
	return max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
}

// layoutPlayer is the dock over the timeline: the attachment's name, for a video the 16:9
// box its picture is kept over, and a bar of play/pause, stop, the sound with its slider,
// and the speed; stop alone while it fetches or once it could not play.
func (u *ui) layoutPlayer(gtx C) D {
	p := u.player
	if p != nil && !p.video {
		u.place(image.Rectangle{}) // it starts wherever its bar is
	}
	if p == nil || u.inPlace(p) || !u.playerClicks(gtx, p) {
		return D{}
	}
	inset := gtx.Dp(8)
	state, toggle, toggleName, playing := playerState(p)
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	var header int
	return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				dims := material.Body2(u.th, fmt.Sprintf("%s %s: %s", state, p.msg.Media.Type, p.msg.Media.Name)).Layout(gtx)
				header = dims.Size.Y
				return dims
			}),
			layout.Rigid(func(gtx C) D {
				if !p.video {
					return D{}
				}
				w := min(gtx.Constraints.Max.X, gtx.Dp(640))
				size := image.Pt(w, w*9/16)
				paint.FillShape(gtx.Ops, color.NRGBA{A: 0xff}, clip.Rect{Max: size}.Op())
				// The dock is the room pane's first row, so its box is at a known place.
				at := u.inset.Add(image.Pt(u.leftWidth+inset, u.topHeight+u.headerHeight+inset+header))
				u.place(image.Rectangle{Min: at, Max: at.Add(size)})
				return D{Size: size}
			}),
			layout.Rigid(func(gtx C) D { return u.playerBar(gtx, p, playing, toggle, toggleName) }),
		)
	})
}

// playerClicks does what the player's bar was clicked for; false once its stop ended it.
func (u *ui) playerClicks(gtx C, p *player) bool {
	if u.closeBtn.Clicked(gtx) {
		u.stopLocked()
		return false
	}
	if u.pauseBtn.Clicked(gtx) {
		u.playerKey("player.play_pause")
	}
	if u.speedBtn.Clicked(gtx) {
		u.playerKey("player.next_speed")
	}
	if u.muteBtn.Clicked(gtx) {
		p.muted = !p.muted
	}
	if u.fullBtn.Clicked(gtx) {
		u.setFull(p, !p.full)
	}
	u.seekBar(p, u.position.Update(gtx), u.position.Dragging())
	u.volume.Update(gtx)
	u.setVolume(p, float64(u.volume.Value), u.volume.Dragging())
	return true
}

// playerState is what the player says it does, its play/pause button, and whether it
// plays (rather than fetches, or could not start).
func playerState(p *player) (state string, toggle *widget.Icon, toggleName string, playing bool) {
	state, toggle, toggleName = "Playing", pauseIcon, "Pause"
	switch {
	case p.err != nil:
		state = "Can't play: " + p.err.Error()
	case p.file == "":
		state = "Fetching"
	case p.paused.Load():
		state, toggle, toggleName = "Paused", playIcon, "Play"
	}
	return state, toggle, toggleName, p.running() && p.err == nil
}

// layoutInRow is a video or recording playing in its message. A video has the box its picture is kept over, in the
// video's shape, what it does while not playing, and the player's bar.
func (u *ui) layoutInRow(gtx C, st *msgState, m domain.Message) D {
	p := u.player
	if !u.playerClicks(gtx, p) {
		return D{}
	}
	state, toggle, toggleName, playing := playerState(p)
	bar := func(gtx C) D { return u.playerButtons(gtx, p, playing, toggle, toggleName) }
	if u.videoTap.Clicked(gtx) && ownControls && p.win != nil {
		p.win.tap()
	}
	if !p.video {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return u.recordingRow(gtx, m, bar) }),
			layout.Rigid(func(gtx C) D {
				if p.err == nil {
					return D{}
				}
				l := material.Caption(u.th, state)
				l.Color = u.pal.lost
				return l.Layout(gtx)
			}),
		)
	}
	maxW := min(gtx.Constraints.Max.X, gtx.Dp(640))
	w, h := maxW, maxW*9/16
	if p.size.X > 0 && p.size.Y > 0 {
		w, h = u.mediaSize(gtx, true, p.size.X, p.size.Y, maxW, gtx.Dp(360))
	}
	if !u.upright {
		// In a phone on its side the timeline is low: the picture leaves room for the
		// sender over it and the bar under it.
		w, h = fit(w, h, w, max(gtx.Dp(90), u.timeline.size.Y-gtx.Dp(76)))
	}
	st.videoAt, st.videoSize = st.bodyAt.Add(image.Pt(0, st.bodyY)), image.Pt(w, h)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			paint.FillShape(gtx.Ops, color.NRGBA{A: 0xff}, clip.Rect{Max: st.videoSize}.Op())
			if !ownControls {
				return D{Size: st.videoSize}
			}
			return u.videoTap.Layout(gtx, func(gtx C) D { return D{Size: st.videoSize} }) // a tap for the shell's controls
		}),
		layout.Rigid(func(gtx C) D {
			if state == "Playing" || ownControls && playing { // the shell's controls say paused
				return D{}
			}
			l := material.Caption(u.th, state)
			l.Color = u.pal.muted
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D {
			if ownControls && p.err == nil {
				return D{} // the shell's controls lie over the picture, once it plays; till then, nothing to show
			}
			gtx.Constraints.Max.X = min(maxW, max(w, gtx.Dp(240))) // the picture's width; a tall video's is too narrow
			return u.strip(gtx, bar)
		}),
	)
}

// layoutFull is the playing video over the whole window, fullscreen, with the player's
// bar along the bottom; a tap on the video hides the bar, giving the video the whole
// screen, and another brings it back (the picture is the engine's own surface over the
// window, which nothing drawn here can cover). Esc or the bar's button leaves it.
func (u *ui) layoutFull(ctx context.Context, gtx C) D {
	p := u.player
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, color.NRGBA{A: 0xff}, clip.Rect{Max: size}.Op())
	if u.playerClicks(gtx, p) {
		if u.videoTap.Clicked(gtx) {
			if ownControls && p.win != nil {
				p.win.tap()
			} else {
				p.bare = !p.bare
			}
		}
		_, toggle, toggleName, playing := playerState(p)
		video := func(gtx C) D {
			u.place(within(p.size, image.Rectangle{Min: u.inset, Max: u.inset.Add(gtx.Constraints.Max)}))
			return u.videoTap.Layout(gtx, func(gtx C) D { return D{Size: gtx.Constraints.Max} })
		}
		if p.bare || ownControls {
			video(gtx)
		} else {
			layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Flexed(1, video),
				layout.Rigid(func(gtx C) D { return u.playerBar(gtx, p, playing, toggle, toggleName) }),
			)
		}
	}
	u.keys(ctx, gtx)
	return D{Size: size}
}

// playerBar is the player's bar, one slim strip as wide as it may be: play/pause (toggle),
// stop, a ball where it is, which drags to seek, the sound, with its slider where there is
// room, the speed and, for a video, fullscreen while it plays; stop alone while not.
func (u *ui) playerBar(gtx C, p *player, playing bool, toggle *widget.Icon, toggleName string) D {
	if p.full { // edge to edge on the bar's color alone, no room around it
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		d := u.playerButtons(gtx, p, playing, toggle, toggleName)
		call := m.Stop()
		paint.FillShape(gtx.Ops, u.pal.bar, clip.Rect{Max: d.Size}.Op())
		call.Add(gtx.Ops)
		return d
	}
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(640)) // as wide as the picture
	return u.strip(gtx, func(gtx C) D { return u.playerButtons(gtx, p, playing, toggle, toggleName) })
}

// strip is w on a slim bar as wide as it may be.
func (u *ui) strip(gtx C, w layout.Widget) D {
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	return layout.Inset{Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
		m := op.Record(gtx.Ops)
		dims := layout.Inset{Left: unit.Dp(4), Right: unit.Dp(4), Top: unit.Dp(2), Bottom: unit.Dp(2)}.Layout(gtx, w)
		call := m.Stop()
		paint.FillShape(gtx.Ops, u.pal.bar, clip.UniformRRect(image.Rectangle{Max: dims.Size}, gtx.Dp(6)).Op(gtx.Ops))
		call.Add(gtx.Ops)
		return dims
	})
}

// barSlider is f's slider in a player's bar.
func (u *ui) barSlider(f *widget.Float) layout.Widget {
	s := material.Slider(u.th, f)
	s.FingerSize = unit.Dp(28) // the icons' height
	return s.Layout
}

// playerButtons is what the bar of what plays holds, in a row; a recording's says how far
// it is too.
func (u *ui) playerButtons(gtx C, p *player, playing bool, toggle *widget.Icon, toggleName string) D {
	stop := layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &u.closeBtn, stopIcon, "Stop", false) })
	if !playing {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, stop)
	}
	sound, soundName := soundIcon, "Mute"
	if p.muted {
		sound, soundName = muteIcon, "Unmute"
	}
	gap := layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout)
	roomy := gtx.Constraints.Max.X >= gtx.Dp(400) // a phone has volume keys
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &u.pauseBtn, toggle, toggleName, false) }),
		gap, stop,
		layout.Flexed(1, u.barSlider(&u.position)),
		layout.Rigid(func(gtx C) D {
			if p.video {
				return D{}
			}
			return material.Caption(u.th, fmt.Sprintf("%d:%02d", int(p.pos)/60, int(p.pos)%60)).Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &u.muteBtn, sound, soundName, false) }),
		layout.Rigid(func(gtx C) D {
			if !roomy {
				return D{}
			}
			gtx.Constraints.Min.X = gtx.Dp(80)
			return u.barSlider(&u.volume)(gtx)
		}),
		layout.Rigid(func(gtx C) D {
			b := material.Button(u.th, &u.speedBtn, speedLabel(p.speed))
			b.Background, b.Color, b.TextSize, b.Inset = color.NRGBA{}, u.pal.text, unit.Sp(13), layout.UniformInset(unit.Dp(6))
			return b.Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D {
			if !p.video {
				return D{}
			}
			icon, name := fullIcon, "Fullscreen"
			if p.full {
				icon, name = unfullIcon, "Leave fullscreen"
			}
			return u.footIcon(gtx, &u.fullBtn, icon, name, false)
		}),
	)
}

// layoutEditor is a composer: Enter is a newline and [keys.insert] send sends (see
// composing). The main composer (attach set) also has Attach, which sends a file picked
// in the desktop's file chooser, and Send; root is the thread a reply goes into, "" for
// the main timeline.
func (u *ui) layoutEditor(ctx context.Context, gtx C, ed *widget.Editor, attach *widget.Clickable, hint string, root domain.EventID) D {
	if attach != nil {
		u.composerClicks(ctx, gtx, ed, attach, root)
	}
	u.pasteKey(ctx, gtx, ed)
	offer := u.complete(ctx, gtx, ed)
	replyTo := u.aimOf(ed).replyTo
	if replyTo == "" {
		replyTo = root // the thread the draft answers
	}
	s := u.followWords(ctx, ed, replyTo, offer != nil)
	var next nextOffer
	if caret, _ := ed.Selection(); offer == nil && s.walk == nil {
		next = u.offerAt(ed.Text(), caret, s)
	}
	u.walkKeys(ctx, gtx, ed, s, next)
	words := func(gtx C) D { return u.layoutWords(gtx, ed, s, next.ghost, hint) }
	box := func(gtx C) D {
		if attach != nil {
			return u.layoutMainComposer(gtx, ed, attach, words)
		}
		return layout.Inset{Left: unit.Dp(12), Right: unit.Dp(12), Top: unit.Dp(6), Bottom: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
			return u.field(gtx, func(gtx C) D {
				return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(6)}.Layout(gtx, words)
			})
		})
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			if attach == nil {
				return D{}
			}
			return u.layoutPollForm(ctx, gtx)
		}),
		layout.Rigid(func(gtx C) D {
			if attach == nil {
				return D{}
			}
			return u.layoutLaterForm(ctx, gtx)
		}),
		layout.Rigid(func(gtx C) D { return u.layoutWalk(gtx, s) }),
		layout.Rigid(func(gtx C) D { return u.layoutCompletion(gtx, offer) }),
		layout.Rigid(func(gtx C) D { return u.layoutNextWords(gtx, ed, s, next) }),
		layout.Rigid(func(gtx C) D {
			if attach == nil {
				return D{} // a thread's composer: the room's shows them
			}
			return u.layoutUnsent(ctx, gtx)
		}),
		layout.Rigid(func(gtx C) D {
			dims := box(gtx)
			if attach != nil { // files dropped on the main composer, as the desktop takes them
				u.takeDrops(ctx, gtx, &u.dropTag)
				defer pointer.PassOp{}.Push(gtx.Ops).Pop() // a tap goes on to the composer under it
				defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
				event.Op(gtx.Ops, &u.dropTag)
			}
			return dims
		}))
}

// attach asks for a file and sends it under its own name.
func (u *ui) attach(ctx context.Context, room domain.RoomID) {
	path, err := chooseFile(ctx, "Attach a file")
	if errors.Is(err, filedialog.ErrCanceled) {
		return
	}
	if err != nil {
		u.say("No file: " + err.Error())
		return
	}
	u.sendFile(ctx, room, path)
}

// submit sends what ed holds into root ("" for the main timeline): as a reply or an
// edit when one is pending in ed.
// layoutMainComposer is the main composer across the whole bottom of its pane, edge to
// edge as a phone's messengers have it: the words on the field's color under a line in
// the border's, and the icons under them on a band of the bar's color under another.
func (u *ui) layoutMainComposer(gtx C, ed *widget.Editor, attach *widget.Clickable, words layout.Widget) D {
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			// the words start where the first icon under them does
			return u.band(gtx, u.pal.raised, layout.Inset{Left: unit.Dp(18), Right: unit.Dp(8), Top: unit.Dp(9), Bottom: unit.Dp(6)}, words)
		}),
		layout.Rigid(func(gtx C) D {
			return u.band(gtx, u.pal.bar, layout.UniformInset(unit.Dp(5)), func(gtx C) D {
				return layout.Inset{Left: unit.Dp(3), Right: unit.Dp(3)}.Layout(gtx, func(gtx C) D { return u.layoutComposerActions(gtx, ed, attach) })
			})
		}))
}

// band is w inside in, on a full-width fill of bg under a line in the border's color.
func (u *ui) band(gtx C, bg color.NRGBA, in layout.Inset, w layout.Widget) D {
	m := op.Record(gtx.Ops)
	dims := in.Layout(gtx, w)
	call := m.Stop()
	dims.Size.X = gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, bg, clip.Rect{Max: dims.Size}.Op())
	paint.FillShape(gtx.Ops, u.pal.border, clip.Rect{Max: image.Pt(dims.Size.X, gtx.Dp(1))}.Op())
	call.Add(gtx.Ops)
	return dims
}

func (u *ui) submit(ctx context.Context, ed *widget.Editor, root domain.EventID) {
	body := strings.TrimSpace(ed.Text())
	if body == "" {
		return
	}
	a := u.aimOf(ed)
	if a.editing == "" { // an edit's words are the message
		if u.command(ctx, ed, root, body) {
			return
		}
		if strings.HasPrefix(body, "//") {
			body = body[1:] // `//` sends one slash
		}
	}
	ed.SetText("")
	draft := domain.Draft{Body: body, ThreadRoot: root, Mentions: u.mentions[ed], Plain: !u.markdown}
	delete(u.mentions, ed)
	draft.ReplyTo, draft.Edits = a.replyTo, a.editing
	if a.editing != "" {
		ed.SetText(a.editSaved) // the words the edit set aside
	}
	*a = aim{}
	go u.send(ctx, u.current, draft)
}

func sender(m domain.Message) string {
	if m.SenderName != "" {
		return m.SenderName
	}
	return m.Sender
}

func text(m domain.Message) string {
	switch {
	case m.Redacted:
		return "Message deleted"
	case m.Undecrypted:
		return "(waiting for the key)"
	case m.Emote:
		return "* " + m.Body
	}
	return m.Body
}
