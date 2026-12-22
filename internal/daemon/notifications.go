package daemon

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/notify"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// Notifications decides and delivers notifications; the daemon sees every message
// whether or not a TUI is attached. Config-derived state behind mu is replaced by Reload.
type Notifications struct {
	// members reads a person's current name in a room; nil knows none.
	members func(ctx context.Context, room domain.RoomID, user string) (string, error)
	// hides reports whether a message is from a hidden person or answers one; nil hides none.
	hides func(ctx context.Context, msg domain.Message) (bool, error)
	scope *scopeIndex

	// syncs counts each account's sync responses processed; see caughtUp.
	syncsMu sync.Mutex
	syncs   map[domain.RoomOwner]int

	// arrivals are the rooms that gained messages, each with the oldest, waiting for
	// the filters; arrivalsWake tells RunArrivals (arrivals.go).
	arrivalsMu   sync.Mutex
	arrivals     map[domain.RoomID]time.Time
	arrivalsWake chan struct{}

	// limiter has its own lock and outlives any one config.
	limiter notify.Limiter

	mu sync.Mutex
	// standIns are unannounced bridge placeholders by message and arrival time; the edit
	// replacing one is announced instead (placeholderSpan).
	standIns map[domain.EventID]time.Time
	// late counts, per room, the old messages a filled gap brought, folded into one.
	late map[string]int
	// keep and keepRules are [storage] messages_per_room and its rules.
	keep      int
	keepRules []domain.KeepRule
	// mediaArchive and mediaRules are [storage] archive_media and its rules,
	// mediaEncrypt and encryptRules encrypt_media and its, timedArchive and timedRules
	// archive_disappearing and its; archiveWarn is archive_warn_mb in bytes.
	mediaArchive bool
	mediaMembers int // archive_media_max_members
	mediaRules   []domain.ArchiveRule
	mediaEncrypt bool
	encryptRules []domain.EncryptRule
	timedArchive bool
	timedRules   []domain.DisappearingRule
	archiveWarn  int64
	limit        notify.Limit
	rules        []notify.Rule
	clock        domain.Clock // how a notification writes its {date} and {time}
	// shape shows names by the name rules; roomRules is whether a direct chat's label
	// is shaped too.
	shape     shaper
	roomRules bool
	temps     notify.Temps
	autocopy  domain.AutoCopy
	// profiles are the [[profile]]s: each notification is published to every one
	// holding its room.
	profiles []domain.Profile
	// profileRails is what each profile's rail is built from, by lower-cased name; rails
	// is the rails served (rail.go), which every change to what they are built from
	// moves on.
	profileRails map[string]profileRail
	rails        *railCache
	// tracked is the word list as rules; trackedNotify the global switch a rule's
	// `notify` may override.
	tracked       []domain.TrackedRule
	trackedNotify bool
	// selves are the IDs that are this person, asked per message.
	selves func() []string
	// people reads the directory; nil knows nobody.
	people func(context.Context) (domain.Directory, error)
	// names names people as kithd names them everywhere; nil names them by the
	// directory alone.
	names *Names
	// filters has its own lock and outlives reloads: a moved room stays moved.
	filters *filterWatch
	// archive mirrors push_archive tag membership into each room's network archive.
	// Nil leaves pushing off (test cases, or a daemon without a Router hooked up).
	archive *archiveWatch
	// archiver is Router.SetRoomArchived; nil leaves push_archive inert.
	archiver setArchiver
	// log hears what Deliver cannot return; nil is silent.
	log *slog.Logger

	// notices carries each notification to the profile streams (NotificationStream).
	// One about a message has the message's ID, so every bridge raising it gives the
	// same; any other has an ID of boot and a count, never reused across restarts.
	notices *hub[notice]
	boot    string
	count   atomic.Uint64
	// recent is the last noticeKeep of notices, oldest first, at most noticeMax, for a
	// stream that asks for what it missed (NotificationStreamRequest.since_unix_ms).
	// shortcut: memory only, so a restart loses it; keep it in the cache if a woken
	// phone is seen to miss notifications across kithd restarts.
	recentMu sync.Mutex
	recent   []notice
}

// How much of the published notices recent keeps, and the slack a replay reaches back
// by for another bridge's clock.
const (
	noticeKeep  = 24 * time.Hour
	noticeMax   = 2000
	noticeSlack = 2 * time.Minute
)

// notice is one notification published to the topics (profile IDs) of every
// profile holding its room.
type notice struct {
	id     string
	topics []string
	alert  notify.Notification
	code   string    // a verification code to copy, announced by alert
	at     time.Time // when it was published
}

// UseArchiver gives the push_archive reconciler the function it calls to apply
// archive state on each network. Call before Reload so the first reconcile has it.
func (n *Notifications) UseArchiver(archiver func(ctx context.Context, roomID domain.RoomID, archived bool) error) {
	n.archiver = archiver
}

// UseSelves sets every ID that is this person on any network, including bridge
// puppets; a function because accounts may log in later. Their messages never
// notify and make a room a conversation for the filters. Call before Run.
func (n *Notifications) UseSelves(selves func() []string) {
	n.selves = selves
	if n.filters != nil {
		n.filters.mine, n.filters.selves = n.isMine, selves
	}
}

// UseMemberNames sets where a person's current name in a room is read; a name in a
// message may be stale. Call before Run.
func (n *Notifications) UseMemberNames(names func(ctx context.Context, room domain.RoomID, user string) (string, error)) {
	n.members = names
}

// UseHidden sets how a message from a hidden person (a muted tag's people), or a
// direct reply to one, is recognized. Call before Run.
func (n *Notifications) UseHidden(hides func(ctx context.Context, msg domain.Message) (bool, error)) {
	n.hides = hides
}

// hidden reports whether msg is hidden; a failed read hides nothing.
func (n *Notifications) hidden(ctx context.Context, msg domain.Message) bool {
	if n.hides == nil {
		return false
	}
	hidden, err := n.hides(ctx, msg)
	if err != nil {
		n.log.Warn("ask whether a message is hidden", "err", err)
		return false
	}
	return hidden
}

// memberName is user's name in room now, "" when unknown.
func (n *Notifications) memberName(ctx context.Context, room domain.RoomID, user string) string {
	if n.members == nil || user == "" {
		return ""
	}
	name, err := n.members(ctx, room, user)
	if err != nil {
		n.log.Warn("read a member's name", "err", err)
	}
	return name
}

// UseDirectory sets where people are named from (domain.Directory). Call before Run.
func (n *Notifications) UseDirectory(people func(context.Context) (domain.Directory, error)) {
	n.people = people
	if n.filters != nil {
		n.filters.directory = people
	}
}

// UseNames sets how people are named, as every client names them, and has names read
// each room's home, whose name rule it follows, from here. Call before Run.
func (n *Notifications) UseNames(names *Names) {
	n.names = names
	names.UseHomes(n.homeOf)
}

// homeOf is a room's first home in home order.
func (n *Notifications) homeOf(ctx context.Context, room domain.RoomID) string {
	return n.scope.FirstHome(n.scope.Facts(ctx, room))
}

// lazyDirectory reads the directory the first time a notification needs it.
type lazyDirectory struct {
	dir  domain.Directory
	read bool
}

func (n *Notifications) directory(ctx context.Context, once *lazyDirectory) domain.Directory {
	if !once.read && n.people != nil {
		once.read = true
		dir, err := n.people(ctx)
		if err != nil {
			n.log.Warn("read the directory", "err", err)
		}
		once.dir = dir
	}
	return once.dir
}

// byNumber is label, or the directory's name for it when label is only a number.
func (n *Notifications) byNumber(ctx context.Context, once *lazyDirectory, label string) string {
	if _, isNumber := domain.PhoneIn(label); !isNumber {
		return label
	}
	if name, ok := n.directory(ctx, once).Named(label); ok {
		return name
	}
	return label
}

// namer names people as every client does (Names), shown as the rule naming room (in
// home) and them says.
func (n *Notifications) namer(ctx context.Context, once *lazyDirectory, shape shaper, room domain.RoomID, home string) func(user string, known ...string) string {
	return func(user string, known ...string) string {
		people := domain.People{Dir: n.directory(ctx, once)}
		if n.names != nil {
			people = n.names.People(ctx)
		}
		return shape.showIn(room, home, user, people.Name(user, known...))
	}
}

func (n *Notifications) isMine(sender string) bool {
	return sender != "" && n.selves != nil && slices.Contains(n.selves(), sender)
}

// UseLogger sets where failed deliveries, copies and cache reads are logged; nil is
// silent. Call before Run.
func (n *Notifications) UseLogger(log *slog.Logger) {
	if log == nil {
		return
	}
	n.log = log
	n.scope.log = log
	if n.filters != nil {
		n.filters.log = log
	}
}

// levelFor is warn, or debug while ctx is ending: our own shutdown is not a failure.
func levelFor(ctx context.Context) slog.Level {
	if ctx.Err() != nil {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

// tracksAWordIn reports whether the body carries a tracked word that may interrupt.
func (n *Notifications) tracksAWordIn(msg domain.Message, room domain.RoomFacts) bool {
	n.mu.Lock()
	rules, fallback := n.tracked, n.trackedNotify
	n.mu.Unlock()
	if len(rules) == 0 {
		return false
	}
	words := domain.TrackedFor(rules, room, msg.Sender)
	if !words.Any() {
		return false
	}
	return domain.TrackedNotifies(rules, words.Find(msg.Body), fallback, room, msg.Sender)
}

// NewNotifications builds the notifier from cfg, refusing a config that will not parse.
// It shows nothing itself: kith-notify shows what it publishes (NotificationStream).
func NewNotifications(cfg config.Config, src scopeSource) (*Notifications, error) {
	n := &Notifications{
		scope:        newScopeIndex(src, cfg.Display.Names, homeOrderOf(cfg)),
		notices:      newHub[notice](),
		boot:         rand.Text(),
		arrivalsWake: make(chan struct{}, 1),
		rails:        newRailCache(),
	}
	// A source with nowhere to keep moves leaves the filters off.
	if store, ok := src.(filterStore); ok {
		n.filters = newFilterWatch(store)
		n.filters.changed = n.rails.bump // a catch or a release moves a room's rows
		n.scope.caught = n.filters.caught
		n.filters.facts = n.scope.Facts
		if people, ok := src.(personStore); ok {
			n.filters.people = people
		}
	}
	n.archive = newArchiveWatch()
	if err := n.Reload(cfg); err != nil {
		return nil, err
	}
	return n, nil
}

// Reload replaces the config-derived state, or changes nothing and returns the error.
// Temporary (DND) rules are runtime state and survive.
func (n *Notifications) Reload(cfg config.Config) error {
	rules, err := setup.NotificationRules(cfg.Notifications)
	if err != nil {
		return err
	}
	keep, keepRules, err := setup.KeepRules(cfg.Storage)
	if err != nil {
		return err
	}
	limit, err := setup.NotificationLimit(cfg.Notifications)
	if err != nil {
		return err
	}
	autocopy, err := setup.AutoCopy(cfg)
	if err != nil {
		return err
	}
	filters, err := setup.Filters(cfg)
	if err != nil {
		return err
	}
	clock, err := setup.Clock(cfg.Display)
	if err != nil {
		return err
	}
	profiles, rails, err := profileRails(cfg)
	if err != nil {
		return err
	}

	// Last, once the rest is in place: every rail is built from the config.
	defer n.rails.bump()
	n.scope.SetAliases(cfg.Display.Names)
	n.scope.SetHomeOrder(homeOrderOf(cfg))
	n.applyTagsAndArchives(cfg, filters, profiles)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rules, n.limit, n.clock = rules, limit, clock
	n.profiles, n.profileRails = profiles, rails
	n.shape = newShaper(cfg, nil)
	n.roomRules = cfg.Display.ApplyRoomNameRules()
	n.keep, n.keepRules = keep, keepRules
	n.useMedia(cfg.Storage)
	n.autocopy = autocopy
	n.tracked, n.trackedNotify = setup.TrackedRules(cfg.Display.Tracked), cfg.Display.Tracked.Notify
	return nil
}

// applyTagsAndArchives pushes the config's tags into the scope and runs them
// through the filters, archive mapping and push_archive reconciler, which pushes for
// each profile with the tags as it has them.
func (n *Notifications) applyTagsAndArchives(cfg config.Config, filters domain.Filters, profiles []domain.Profile) {
	// Already validated by Reload.
	tags, _, _ := setup.Tags(cfg)
	n.scope.SetTags(tags)
	// A moved room stays moved through a reload.
	if n.filters != nil {
		_, _, groups, _ := setup.HiddenInputs(cfg)
		n.filters.reload(filters, tags, groups)
	}
	archives, _ := setup.Archives(cfg, tags)
	n.scope.SetArchives(archives)
	n.applyArchiveWatcher(tags, profiles)
}

// applyArchiveWatcher updates the push_archive reconciler with the new tags and
// profiles and re-runs it. A tag or profile that just started pushing catches up to
// the network; one that stopped leaves its rooms where they are.
func (n *Notifications) applyArchiveWatcher(tags domain.TagSet, profiles []domain.Profile) {
	if n.archive == nil {
		return
	}
	n.archive.setPushing(tags, profiles)
	n.archive.setLog(n.log)
	n.pushArchiveReconcile()
}

// pushArchiveReconcile runs the push_archive diff against the current scope, in the
// background and never two at once (archiveWatch.kick). A scope read that fails (the
// cache went away mid-reload) skips it, and the next one picks it up. Called from
// Reload and from InvalidateScope's hub, so the reconciler reacts to filter catches,
// picked list changes, and new rooms alike.
func (n *Notifications) pushArchiveReconcile() {
	if n.archive == nil || n.archiver == nil {
		return
	}
	n.archive.kick(n.scope.All, n.archiver)
}

// RescanFilters judges cached messages since since, as if they arrived now, and returns
// the rooms that would move into a tag. With apply it moves them, only those in rooms
// when that is not empty, and returns the ones it moved.
func (n *Notifications) RescanFilters(ctx context.Context, since time.Time, apply bool, rooms []domain.RoomID) ([]domain.MoveCandidate, error) {
	if n.filters == nil {
		return nil, nil
	}
	all, err := n.scope.All(ctx)
	if err != nil {
		return nil, err
	}
	return n.filters.rescan(ctx, all, since, apply, rooms)
}

// MoveWithHidden moves each of rooms that is a direct message, never written in, with
// someone a muted tag hides into that tag. kithd calls it with the rooms of people just
// hidden.
func (n *Notifications) MoveWithHidden(ctx context.Context, rooms []domain.RoomID) {
	if n.filters == nil {
		return
	}
	for _, room := range rooms {
		n.filters.moveWithPerson(ctx, room)
	}
}

// RescanPeople judges the senders of cached messages since since, as if they arrived
// then, and returns the people the filters' sender moves would mark. With apply it
// marks them, only those in people when that is not empty, and returns the ones it
// marked.
func (n *Notifications) RescanPeople(ctx context.Context, since time.Time, apply bool, people []string) ([]domain.PersonCandidate, error) {
	if n.filters == nil {
		return nil, nil
	}
	all, err := n.scope.All(ctx)
	if err != nil {
		return nil, err
	}
	return n.filters.rescanPeople(ctx, all, since, apply, people)
}

// SetDND puts a temporary rule in force, replacing one naming the same thing.
func (n *Notifications) SetDND(r notify.Rule) notify.Temps {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.temps = n.temps.Add(r).Live(time.Now())
	return n.temps
}

// ClearDND lifts the rule naming this place and person.
func (n *Notifications) ClearDND(match, sender string) notify.Temps {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.temps = n.temps.Remove(match, sender).Live(time.Now())
	return n.temps
}

// ClearAllDND lifts every temporary rule.
func (n *Notifications) ClearAllDND() notify.Temps {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.temps = nil
	return nil
}

// DND reports the temporary rules in force, lapsed ones dropped.
func (n *Notifications) DND() notify.Temps {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.temps = n.temps.Live(time.Now())
	return n.temps
}

// Synced records a sync response of account on arriving. mautrix runs it before that
// response's events, so messages handled while on's count is one are its catch-up
// batch.
func (n *Notifications) Synced(on domain.RoomOwner, _ time.Time) {
	n.syncsMu.Lock()
	defer n.syncsMu.Unlock()
	if n.syncs == nil {
		n.syncs = map[domain.RoomOwner]int{}
	}
	n.syncs[on]++
}

// caughtUp reports whether room's account is past its catch-up batch; nothing is
// announced retroactively. Each account that reports syncs has its own: one caught up
// never lets another's batch through. An account that reports none is past it once any
// account is.
func (n *Notifications) caughtUp(room domain.RoomID) bool {
	n.syncsMu.Lock()
	defer n.syncsMu.Unlock()
	if count, reports := n.syncs[domain.OwnerOf(room)]; reports {
		return count > 1
	}
	for _, count := range n.syncs {
		if count > 1 {
			return true
		}
	}
	return false
}

// InvalidateScope drops the room/space index, e.g. after a refresh has landed.
// The push_archive reconciler re-runs since the room set or tag membership may
// have changed.
func (n *Notifications) InvalidateScope() {
	n.scope.Invalidate()
	n.rails.bump()
	n.pushArchiveReconcile()
}

// TagMarked rereads the moves and releases after a client marked one (MarkTag), so the
// rooms a release frees leave the tag's row now, not at the next reread.
func (n *Notifications) TagMarked(ctx context.Context) {
	if n.filters != nil {
		n.filters.seed(ctx)
	}
}

// caught is the tags filters moved room into; none without filters.
func (n *Notifications) caught(room domain.RoomID) []string {
	if n.filters == nil {
		return nil
	}
	return n.filters.caught(room)
}

// profileRail is what the named profile's rail is built from.
func (n *Notifications) profileRail(name string) (profileRail, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	p, ok := n.profileRails[strings.ToLower(name)]
	return p, ok
}

// MessagesKept is how many messages the cache keeps of a room, negative for all.
// Called on every cache write, so it never rebuilds the index (which reads the
// cache): a room not yet indexed is judged by its ID and network alone.
func (n *Notifications) MessagesKept(roomID domain.RoomID) int {
	n.mu.Lock()
	keep, rules := n.keep, n.keepRules
	n.mu.Unlock()
	if len(rules) == 0 {
		return keep
	}
	return domain.MessagesKept(keep, rules, n.scope.Known(roomID))
}

// MediaArchived is whether kithd keeps a copy of room's attachments, judged as
// MessagesKept is, except that the index is built if need be: the archive asks from its
// own worker, never mid-write, and a room's size is only known once it is indexed (its
// first pass at a start would otherwise keep every big room's).
func (n *Notifications) MediaArchived(roomID domain.RoomID) bool {
	n.mu.Lock()
	archived, most, rules := n.mediaArchive, n.mediaMembers, n.mediaRules
	n.mu.Unlock()
	if len(rules) == 0 && most <= 0 {
		return archived
	}
	return domain.MediaArchived(archived, most, rules, n.scope.Facts(context.Background(), roomID))
}

// useMedia takes [storage]'s media archive settings; n.mu is held.
func (n *Notifications) useMedia(st config.Storage) {
	n.mediaArchive, n.mediaRules = setup.ArchiveRules(st)
	n.mediaMembers = st.ArchiveMediaMaxMembers
	n.mediaEncrypt, n.encryptRules = setup.EncryptRules(st)
	n.timedArchive, n.timedRules = setup.DisappearingRules(st)
	n.archiveWarn = st.ArchiveWarnBytes()
}

// MediaEncrypted is whether kithd keeps room's archived attachments encrypted, judged
// as MessagesKept is.
func (n *Notifications) MediaEncrypted(roomID domain.RoomID) bool {
	n.mu.Lock()
	encrypted, rules := n.mediaEncrypt, n.encryptRules
	n.mu.Unlock()
	if len(rules) == 0 {
		return encrypted
	}
	return domain.MediaEncrypted(encrypted, rules, n.scope.Known(roomID))
}

// DisappearingArchived is whether kithd keeps a copy of room's disappearing messages'
// attachments too, judged as MessagesKept is.
func (n *Notifications) DisappearingArchived(roomID domain.RoomID) bool {
	n.mu.Lock()
	archived, rules := n.timedArchive, n.timedRules
	n.mu.Unlock()
	if len(rules) == 0 {
		return archived
	}
	return domain.DisappearingArchived(archived, rules, n.scope.Known(roomID))
}

// ArchiveWarnBytes is how large the media archive grows before a warning; negative
// never warns.
func (n *Notifications) ArchiveWarnBytes() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.archiveWarn
}

// MediaSay raises a popup about the media archive saying body, to every profile as
// BackupsSay does.
func (n *Notifications) MediaSay(body string) {
	n.notify("", notify.Notification{
		Sender:   "kith media",
		Room:     "kith media",
		Body:     body,
		Sent:     time.Now(),
		Replaces: "kith:media",
	}, "", n.everyTopic())
}

// Deliver captures a verification code if configured, then raises a notification
// if one is earned. It runs on the stream pump, which shutdown joins, so every sink
// must be bounded; a wedged notification daemon once held SIGTERM.
func (n *Notifications) Deliver(ctx context.Context, msg domain.Message) (notify.Notification, bool) {
	now := time.Now()
	mine := n.isMine(msg.Sender)

	n.captureCode(ctx, msg, mine)
	var news bool
	if msg, news = n.instead(msg, now); !news {
		return notify.Notification{}, false
	}

	// A hidden person's message, or a reply to one, never notifies, nor moves the room
	// by a filter: their room is not theirs. Asked after code capture.
	if !mine && n.hidden(ctx, msg) {
		// Their direct message, though, moves where they are.
		if n.filters != nil {
			n.filters.moveWithPerson(ctx, msg.RoomID)
		}
		return notify.Notification{}, false
	}
	// The filters run first, so the scope sees the tags they moved the room into.
	// A sender they just marked is hidden from this message on.
	if n.filters != nil && !mine && n.filters.watch(ctx, msg, n.scope.Facts(ctx, msg.RoomID)) && n.hidden(ctx, msg) {
		return notify.Notification{}, false
	}
	// A room a tag with notifies = false holds never notifies, nor one in no profile.
	// Asked after code capture, and after the filters moved the room.
	facts := n.scope.Facts(ctx, msg.RoomID)
	topics := n.topics(ctx, facts, msg)
	if n.scope.Mutes(facts) || len(topics) == 0 {
		return notify.Notification{}, false
	}
	scope, _ := n.scope.Scope(ctx, msg.RoomID, msg.Sender, msg.ThreadRoot)

	alert, ok := n.decide(ctx, msg, scope, mine, now)
	if !ok {
		return notify.Notification{}, false
	}
	alert.Link = domain.KithLink(msg.RoomID, msg.ID)
	alert = n.foldLate(alert, msg, now)
	alert, ok = n.rated(alert, string(msg.RoomID), now)
	if !ok {
		return notify.Notification{}, false
	}
	n.notify(string(msg.ID), alert, "", topics)
	return alert, true
}

// topics are the IDs of the profiles holding the room, in config order, less those
// hiding msg: its sender, or whom it answers, is among the people the profile excludes.
func (n *Notifications) topics(ctx context.Context, facts domain.RoomFacts, msg domain.Message) []string {
	n.mu.Lock()
	var holding []domain.Profile
	for _, p := range n.profiles {
		if p.Holds(facts) {
			holding = append(holding, p)
		}
	}
	n.mu.Unlock()
	var topics []string
	for _, p := range holding {
		if p.People.Empty() || n.isMine(msg.Sender) || !n.hidden(domain.WithProfile(ctx, p.Name), msg) {
			topics = append(topics, profileID(p.Name))
		}
	}
	return topics
}

// placeholderSpan is how long a bridge placeholder waits for its replacing edit.
const placeholderSpan = 10 * time.Minute

// instead is what a message announces: nothing for a bridge placeholder (kept a
// while), and for the edit replacing one, the edited message as new.
func (n *Notifications) instead(msg domain.Message, now time.Time) (domain.Message, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for id, at := range n.standIns {
		if now.Sub(at) > placeholderSpan {
			delete(n.standIns, id)
		}
	}
	if msg.Placeholder && !msg.IsUpdate() {
		if n.standIns == nil {
			n.standIns = map[domain.EventID]time.Time{}
		}
		n.standIns[msg.ID] = now
		return msg, false
	}
	if _, held := n.standIns[msg.ID]; held && msg.Edited && !msg.Redacted {
		delete(n.standIns, msg.ID)
		msg.Edited, msg.EditedAt, msg.RevisionID = false, time.Time{}, ""
	}
	return msg, true
}

// rated applies the per-room burst limit: past the burst, messages are counted and
// summarized in one popup that replaces itself per room.
func (n *Notifications) rated(alert notify.Notification, room string, now time.Time) (notify.Notification, bool) {
	n.mu.Lock()
	limit := n.limit
	n.mu.Unlock()

	switch decision, held := n.limiter.Allow(room, limit, now); decision {
	case notify.Deliver:
		return alert, true
	case notify.Summarize:
		// About the room, not one message: no sender, body or sound.
		return notify.Notification{
			Room:     alert.Room,
			Space:    alert.Space,
			Protocol: alert.Protocol,
			Sent:     alert.Sent,
			Body:     newMessages(held),
			Silent:   true,
			Replaces: room,
			Link:     domain.KithLink(domain.RoomID(room), ""),
		}, true
	case notify.Hold:
		return notify.Notification{}, false
	}
	return alert, true
}

// lateAfter is how old a message from a filled gap may be and still notify on its own.
const lateAfter = 10 * time.Minute

// foldLate folds a message older than lateAfter that a filled gap brought into one
// silent popup per room counting them; any other message there starts the count over.
func (n *Notifications) foldLate(alert notify.Notification, msg domain.Message, now time.Time) notify.Notification {
	room := string(msg.RoomID)
	n.mu.Lock()
	defer n.mu.Unlock()
	if !msg.Late || now.Sub(msg.Timestamp) <= lateAfter {
		delete(n.late, room)
		return alert
	}
	if n.late == nil {
		n.late = map[string]int{}
	}
	n.late[room]++
	return notify.Notification{
		Room:     alert.Room,
		Space:    alert.Space,
		Protocol: alert.Protocol,
		Sent:     alert.Sent,
		Body:     earlierMessages(n.late[room]),
		Silent:   true,
		Replaces: room,
		Link:     domain.KithLink(msg.RoomID, ""),
	}
}

func earlierMessages(count int) string {
	if count == 1 {
		return "1 message from earlier"
	}
	return fmt.Sprintf("%d messages from earlier", count)
}

func newMessages(held int) string {
	if held == 1 {
		return "1 new message"
	}
	return fmt.Sprintf("%d new messages", held)
}

// notify publishes an alert to topics under id ("" mints one of its own), with a code
// to copy ("" none).
func (n *Notifications) notify(id string, alert notify.Notification, code string, topics []string) {
	if len(topics) == 0 {
		return
	}
	n.mu.Lock()
	clock := n.clock
	n.mu.Unlock()
	if !alert.Sent.IsZero() {
		alert.Date, alert.Time = clock.ShortDate(alert.Sent), clock.Time(alert.Sent)
	}
	if id == "" {
		id = fmt.Sprintf("%s-%d", n.boot, n.count.Add(1))
	}
	v := notice{id: id, topics: topics, alert: alert, code: code, at: time.Now()}
	n.recentMu.Lock()
	n.recent = append(n.recent, v)
	drop := max(len(n.recent)-noticeMax, 0)
	for drop < len(n.recent) && v.at.Sub(n.recent[drop].at) > noticeKeep {
		drop++
	}
	n.recent = slices.Delete(n.recent, 0, drop)
	n.recentMu.Unlock()
	n.notices.broadcast(v)
}

// since is the notices kept that were published at or after t less noticeSlack,
// oldest first.
func (n *Notifications) since(t time.Time) []notice {
	n.recentMu.Lock()
	defer n.recentMu.Unlock()
	from := t.Add(-noticeSlack)
	i, _ := slices.BinarySearchFunc(n.recent, from, func(v notice, t time.Time) int { return v.at.Compare(t) })
	return slices.Clone(n.recent[i:])
}

// decide is Deliver's trigger, with scope and clock as arguments.
func (n *Notifications) decide(ctx context.Context, msg domain.Message, scope notify.Scope, mine bool, now time.Time) (notify.Notification, bool) {
	// Edits and redaction markers never interrupt.
	if msg.IsUpdate() {
		return notify.Notification{}, false
	}
	if !n.caughtUp(msg.RoomID) {
		return notify.Notification{}, false
	}
	n.mu.Lock()
	rules := notify.Rules(n.rules, n.temps)
	n.mu.Unlock()

	facts := n.scope.Facts(ctx, msg.RoomID)
	event := notify.Event{
		Mine:      mine,
		Mentioned: msg.Mentioned,
		Direct:    n.scope.Direct(ctx, msg.RoomID),
		Tracked:   n.tracksAWordIn(msg, facts),
	}
	outcome := notify.Resolve(rules, scope, now).Decide(event)
	if !outcome.Notify {
		return notify.Notification{}, false
	}
	// A room can be in several spaces and tags; {space} is the first by priority.
	home := n.scope.FirstHome(facts)
	space := domain.HomeLabel(home)
	var once lazyDirectory // read only when someone is to be named
	n.mu.Lock()
	shape, roomRules := n.shape, n.roomRules
	n.mu.Unlock()
	name := n.namer(ctx, &once, shape, msg.RoomID, home)
	room := n.byNumber(ctx, &once, facts.Name)
	if roomRules && facts.Direct && shape.firstOnlyIn(msg.RoomID, home) {
		room = domain.FirstName(room)
	}
	// NotifyBody keeps what the sender covered up covered.
	body, _ := domain.ResolveMentions(msg.NotifyBody(), msg.Mentions, func(mn domain.Mention, words string) string {
		return name(mn.UserID, n.memberName(ctx, msg.RoomID, mn.UserID), words)
	})
	return notify.Notification{
		Sender:   name(msg.Sender, n.memberName(ctx, msg.RoomID, msg.Sender), msg.SenderName),
		SenderID: msg.Sender,
		Room:     room,
		Space:    space,
		Body:     truncateRunes(body, notifyBodyRunes),
		Protocol: domain.ProtocolOf(msg.Sender).String(),
		Sent:     msg.Timestamp,
		Rules:    outcome.Rules,
		Silent:   outcome.Silent,
	}, true
}

// notifyBodyRunes caps how much of a message reaches a desktop popup.
const notifyBodyRunes = 140

// truncateRunes shortens s to at most n runes, appending an ellipsis when cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Run delivers a notification for every message on the fan-out until ctx ends or the
// stream closes, judging what arrived unannounced meanwhile (RunArrivals). It blocks.
func (n *Notifications) Run(ctx context.Context, s *Streams) {
	ctx, cancel := context.WithCancel(ctx)
	var arrivals sync.WaitGroup
	arrivals.Go(func() { n.RunArrivals(ctx) })
	defer arrivals.Wait()
	defer cancel()
	id, msgs := s.SubscribeMessages()
	defer s.ReleaseMessages(id)
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-msgs:
			if !ok {
				return
			}
			n.Deliver(ctx, msg)
		}
	}
}

// homeOrderOf is the config's part of the home order; spaces are added as the index
// reads them.
func homeOrderOf(cfg config.Config) domain.HomeOrder { return setup.PlacesOf(cfg).Order }
