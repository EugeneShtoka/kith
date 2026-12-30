package tui

import (
	"strings"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keybind"
)

// action is something a keypress asks for. Handlers switch on actions, not literal keys, so
// bindings are configurable and help is generated.
type action int

// The actions. actNone means "this key does nothing here".
const (
	actNone action = iota
	actQuit
	actInterrupt
	actPaste
	actHelp
	actJumpTo
	actJumpBack
	actJumpForward
	actFocusNext
	actFocusPrev
	actFocusRail
	actFocusRooms
	actFocusTimeline
	actFocusComposer
	actToggleDND
	actToggleMute
	actUp
	actDown
	actBack
	actOpen
	actPageUp
	actPageDown
	actHalfPageUp
	actHalfPageDown
	actSelectOldest
	actSelectNewest
	actScrollOldest
	actScrollNewest
	actInsert
	actReply
	actGoReply
	actReact
	actRedact
	actEdit
	actNextMention
	actPrevMention
	actNextAttachment
	actPrevAttachment
	actPrevDay
	actNextDay
	actExternalEdit
	actCut
	actSearchScope
	actSend
	actNewline
	actCancel
	actConfirm
	actJoin
	actLeave
	actEditPlace
	actAccept
	actReject
	actSubmit
	actYes
	actNo
	actYesAll
	actNoAll
	actSearchRoom
	actSearchAll
	actMentions
	actFiles
	actToggleUnreadFirst
	actToggleMentionsFirst
	actToggleDraftsFirst
	actSortRecent
	actSortAlpha
	actJump
	actClose
	actNext
	actPrev
	actAcceptCompletion
	actDismiss
	actOpenEmoji
	actAcceptEmoji
	actCancelEmoji
	actFilter
	// actRenameThread spans three scopes; a chord, not a letter, because the thread list always
	// filters.
	actRenameThread
	actTogglePick
	actIncrease      // the number under the cursor up (settings)
	actDecrease      // and down
	actMoveEntryUp   // the entry under the cursor up a place (a settings list)
	actMoveEntryDown // and down
	actRemoveEntry   // the entry under the cursor out of its list (a settings or tag list)
	actAcceptPick
	actClosePick
	actName
	actPerson // the phonebook card of the person in view
	actSaid   // everything the person in view said
	// actTagPeople switches the room list on a tag between its rooms and its people.
	actTagPeople
	actShowPeople
	actCopyText
	actCopyURL
	actOpenURL
	actOpenURLFocus
	// actRunScript is bound to nothing: it is the intent of a chooser opened for a user command
	// whose need has several answers.
	actRunScript
	actTopic
	actStar
	actSource // show the raw event JSON of the message under the cursor
	actHistory
	actNotifyRule
	actSettings
	actProfile
	actCommand
	// actRedraw clears and redraws the screen, removing cells left by a terminal that laid text
	// out differently than measured.
	actRedraw
	actComplete
	actCompleteAll
	actModelPreview
	actCopyCode
	actAttach
	actDownload
	actSaveAs
	actViewMedia
	actVote
	actMarkRead
	actMarkAllRead
	actMarkUnread
	actInvite
	// actKick and actBan act on the person under a picker's cursor.
	actKick
	actBan
	actSpaces
	actToggleArchived // show or hide the place's archived rooms
	actOpenThread
	actStartThread
	actListThreads
	actFoldThreads
	// actPlay opens a message's media; the rest are live while a voice note is loaded.
	actPlay
	actPlayPause
	actSeekBack
	actSeekForward
	actSlower
	actFaster
	actNormalSpeed
	actSaveSpeed
	actStopPlay
	actReveal
	actShowMarked
	actSpellWalk
	actSpellSkip
	actSpellAdd
	actSpellIgnore
	actSpellSkipAll
	actSpellIgnoreAll
	// Editing text in a field (scopeEdit), after the field's own actions.
	actEditLeft
	actEditRight
	actEditWordLeft
	actEditWordRight
	actEditStart
	actEditEnd
	actEditDeleteBack
	actEditDeleteForward
	actEditDeleteWordBack
	actEditDeleteWordForward
	actEditDeleteToStart
	actEditDeleteToEnd
	actEditUndo
	actEditRedo
	actEditRowUp
	actEditRowDown
	// Position actions: the n-th completion option (scopeInsert), palette emoji (scopeReact) and
	// spelling suggestion (scopeSpell); consecutive, so the position is the offset.
	actChoose1
	actChoose2
	actChoose3
	actChoose4
	actChoose5
	actPick1
	actPick2
	actPick3
	actPick4
	actPick5
	actPick6
	actPick7
	actPick8
	actPick9
	actPick10
	actSpellChoose1
	actSpellChoose2
	actSpellChoose3
	actSpellChoose4
	actSpellChoose5
	actSpellChoose6
	actSpellChoose7
	actSpellChoose8
	actSpellChoose9
)

// choiceOf is the option position an action takes (0 for the first), if it is one.
func choiceOf(act action) (int, bool) {
	if act >= actChoose1 && act <= actChoose5 {
		return int(act - actChoose1), true
	}
	return 0, false
}

// suggestionOf is the suggestion position an action takes (0 for the first), if it is one.
func suggestionOf(act action) (int, bool) {
	if act >= actSpellChoose1 && act <= actSpellChoose9 {
		return int(act - actSpellChoose1), true
	}
	return 0, false
}

// pickOf is the palette position an action reacts with (0 for the first), if it is one.
func pickOf(act action) (int, bool) {
	if act >= actPick1 && act <= actPick10 {
		return int(act - actPick1), true
	}
	return 0, false
}

// scope is the mode a binding applies in; handlers consult scopes most specific first.
type scope = keybind.Scope

const (
	scopeGlobal     = keybind.Global
	scopeCommand    = keybind.Command
	scopeNav        = keybind.Nav
	scopeRail       = keybind.Rail
	scopeRooms      = keybind.Rooms
	scopeTimeline   = keybind.Timeline
	scopeSearch     = keybind.Search
	scopeInsert     = keybind.Insert
	scopeCompletion = keybind.Completion
	scopeEmoji      = keybind.Emoji
	scopePicker     = keybind.Picker
	scopeReact      = keybind.React
	scopePlayer     = keybind.Player
	scopeVerify     = keybind.Verify
	scopeConfirm    = keybind.Confirm
	scopePrompt     = keybind.Prompt
	scopeSpell      = keybind.Spell
	scopeEdit       = keybind.Edit
)

// scopeTitles name the scopes in the help overlay, in the order it lists them.
var scopeTitles = []struct {
	scope scope
	title string
}{
	{scopeGlobal, "Anywhere"},
	{scopeCommand, "Anywhere but while typing"},
	{scopeNav, "Moving around"},
	{scopeRail, "Spaces rail"},
	{scopeRooms, "Room list"},
	{scopeTimeline, "Timeline — message cursor"},
	{scopeSearch, "Search results"},
	{scopeInsert, "Composing a message"},
	{scopeCompletion, "Completion popup (@… :…)"},
	{scopeSpell, "Correcting a misspelling"},
	{scopeEmoji, "Emoji browser"},
	{scopePicker, "Choosers (people, identities, colors)"},
	{scopeReact, "Reacting"},
	{scopePlayer, "Voice note playing"},
	{scopePrompt, "At a prompt"},
	{scopeConfirm, "Confirming"},
	{scopeVerify, "Device verification"},
	{scopeEdit, "Editing text (in any field)"},
}

// keyAction is one of keybind.Rows with the action it asks for. The path finds a row's keys,
// default and help label (config.KeyDoc), and names it in issues.
type keyAction struct {
	scope scope
	act   action
	name  string // the config path, "timeline.reply"
}

// label is what the row does, for the help overlay.
func (r keyAction) label() string {
	if label, ok := helpLabelOverrides[r.scope][r.name]; ok {
		return label
	}
	doc, _ := config.KeyDoc(r.name)
	return doc
}

// helpLabelOverrides word a row differently where one binding serves two scopes.
var helpLabelOverrides = map[scope]map[string]string{
	scopeTimeline: {"emoji.open": "react with any emoji (the grid)"},
	scopeInsert:   {"composer.external_edit": "finish this message in $EDITOR"},
	scopePrompt:   {"search.scope": "widen or narrow: room → space → everywhere"},
}

// keyActions are keybind.Rows with their actions, in help order.
var keyActions = func() []keyAction {
	out := make([]keyAction, len(keybind.Rows))
	for i, r := range keybind.Rows {
		out[i] = keyAction{r.Scope, actionOf[r.Path], r.Path}
	}
	return out
}()

// actionOf is the action each [keys] path asks for; keybind.Rows says in which scopes.
var actionOf = map[string]action{
	"edit.left":                actEditLeft,
	"edit.right":               actEditRight,
	"edit.word_left":           actEditWordLeft,
	"edit.word_right":          actEditWordRight,
	"edit.start":               actEditStart,
	"edit.end":                 actEditEnd,
	"edit.delete_back":         actEditDeleteBack,
	"edit.delete_forward":      actEditDeleteForward,
	"edit.delete_word_back":    actEditDeleteWordBack,
	"edit.delete_word_forward": actEditDeleteWordForward,
	"edit.delete_to_start":     actEditDeleteToStart,
	"edit.delete_to_end":       actEditDeleteToEnd,
	"edit.undo":                actEditUndo,
	"edit.redo":                actEditRedo,
	"edit.row_up":              actEditRowUp,
	"edit.row_down":            actEditRowDown,
	"interrupt":                actInterrupt,
	"paste":                    actPaste,
	"focus_next":               actFocusNext,
	"focus_prev":               actFocusPrev,
	"focus_rail":               actFocusRail,
	"focus_rooms":              actFocusRooms,
	"focus_timeline":           actFocusTimeline,
	"focus_composer":           actFocusComposer,
	"toggle_dnd":               actToggleDND,
	"toggle_mute":              actToggleMute,
	"redraw":                   actRedraw,
	"jump_to":                  actJumpTo,
	"jump_back":                actJumpBack,
	"jump_forward":             actJumpForward,
	"help":                     actHelp,
	"quit":                     actQuit,
	"settings":                 actSettings,
	"profile":                  actProfile,
	"command":                  actCommand,
	"search.room":              actSearchRoom,
	"search.all":               actSearchAll,
	"search.mentions":          actMentions,
	"search.files":             actFiles,
	"sort.unread_first":        actToggleUnreadFirst,
	"sort.mentions_first":      actToggleMentionsFirst,
	"sort.drafts_first":        actToggleDraftsFirst,
	"sort.recent":              actSortRecent,
	"sort.alphabetical":        actSortAlpha,
	"nav.up":                   actUp,
	"nav.down":                 actDown,
	"nav.open":                 actOpen,
	"nav.back":                 actBack,
	"nav.page_up":              actPageUp,
	"nav.page_down":            actPageDown,
	"nav.half_page_up":         actHalfPageUp,
	"nav.half_page_down":       actHalfPageDown,
	"nav.select_oldest":        actSelectOldest,
	"nav.select_newest":        actSelectNewest,
	"nav.scroll_oldest":        actScrollOldest,
	"nav.scroll_newest":        actScrollNewest,
	"rail.name":                actName,
	"rail.notify_rule":         actNotifyRule,
	"rail.mark_read":           actMarkRead,
	"rail.leave":               actLeave,
	"rail.edit":                actEditPlace,
	"rooms.accept":             actAccept,
	"rooms.reject":             actReject,
	"rooms.people":             actShowPeople,
	"rooms.view_media":         actViewMedia,
	"rooms.rename_thread":      actRenameThread,
	"rooms.list_threads":       actListThreads,
	"rooms.fold_threads":       actFoldThreads,
	"rooms.name":               actName,
	"rooms.person":             actPerson,
	"rooms.said":               actSaid,
	"rooms.tag_people":         actTagPeople,
	"rooms.notify_rule":        actNotifyRule,
	"rooms.join":               actJoin,
	"rooms.leave":              actLeave,
	"rooms.mark_read":          actMarkRead,
	"rooms.mark_all_read":      actMarkAllRead,
	"rooms.mark_unread":        actMarkUnread,
	"rooms.invite":             actInvite,
	"rooms.spaces":             actSpaces,
	"rooms.archived":           actToggleArchived,
	"timeline.insert":          actInsert,
	"emoji.open":               actOpenEmoji,
	"timeline.rename_thread":   actRenameThread,
	"timeline.name":            actName,
	"timeline.person":          actPerson,
	"timeline.said":            actSaid,
	"timeline.notify_rule":     actNotifyRule,
	"timeline.copy_text":       actCopyText,
	"timeline.copy_url":        actCopyURL,
	"timeline.open_url":        actOpenURL,
	"timeline.open_url_focus":  actOpenURLFocus,
	"timeline.topic":           actTopic,
	"timeline.star":            actStar,
	"timeline.source":          actSource,
	"timeline.history":         actHistory,
	"timeline.copy_code":       actCopyCode,
	"timeline.download":        actDownload,
	"timeline.save_as":         actSaveAs,
	"timeline.view_media":      actViewMedia,
	"timeline.vote":            actVote,
	"timeline.play":            actPlay,
	"timeline.reply":           actReply,
	"timeline.go_reply":        actGoReply,
	"timeline.redact":          actRedact,
	"timeline.edit":            actEdit,
	"timeline.react":           actReact,
	"timeline.open_thread":     actOpenThread,
	"timeline.start_thread":    actStartThread,
	"timeline.list_threads":    actListThreads,
	"timeline.next_mention":    actNextMention,
	"timeline.prev_mention":    actPrevMention,
	"timeline.next_attachment": actNextAttachment,
	"timeline.prev_attachment": actPrevAttachment,
	"timeline.prev_day":        actPrevDay,
	"timeline.next_day":        actNextDay,
	"composer.external_edit":   actExternalEdit,
	"timeline.reveal":          actReveal,
	"timeline.show_marked":     actShowMarked,
	"spell.open":               actSpellWalk,
	"completion.next":          actNext,
	"completion.prev":          actPrev,
	"completion.accept":        actAcceptCompletion,
	"completion.dismiss":       actDismiss,
	"spell.skip":               actSpellSkip,
	"spell.add":                actSpellAdd,
	"spell.ignore":             actSpellIgnore,
	"spell.skip_all":           actSpellSkipAll,
	"spell.ignore_all":         actSpellIgnoreAll,
	"spell.stop":               actDismiss,
	"spell.choose_1":           actSpellChoose1,
	"spell.choose_2":           actSpellChoose2,
	"spell.choose_3":           actSpellChoose3,
	"spell.choose_4":           actSpellChoose4,
	"spell.choose_5":           actSpellChoose5,
	"spell.choose_6":           actSpellChoose6,
	"spell.choose_7":           actSpellChoose7,
	"spell.choose_8":           actSpellChoose8,
	"spell.choose_9":           actSpellChoose9,
	"search.jump":              actJump,
	"search.close":             actClose,
	"search.scope":             actSearchScope,
	"search.star":              actStar,
	"picker.filter":            actFilter,
	"picker.name":              actName,
	"picker.person":            actPerson,
	"picker.kick":              actKick,
	"picker.ban":               actBan,
	"picker.rename":            actRenameThread,
	"picker.toggle":            actTogglePick,
	"picker.increase":          actIncrease,
	"picker.decrease":          actDecrease,
	"picker.move_up":           actMoveEntryUp,
	"picker.move_down":         actMoveEntryDown,
	"picker.remove":            actRemoveEntry,
	"picker.accept":            actAcceptPick,
	"picker.close":             actClosePick,
	"emoji.accept":             actAcceptEmoji,
	"emoji.cancel":             actCancelEmoji,
	"insert.send":              actSend,
	"insert.newline":           actNewline,
	"composer.cut":             actCut,
	"insert.attach":            actAttach,
	"spell.open_insert":        actSpellWalk,
	"insert.complete":          actComplete,
	"insert.complete_all":      actCompleteAll,
	"insert.model_preview":     actModelPreview,
	"insert.cancel":            actCancel,
	"insert.choose_1":          actChoose1,
	"insert.choose_2":          actChoose2,
	"insert.choose_3":          actChoose3,
	"insert.choose_4":          actChoose4,
	"insert.choose_5":          actChoose5,
	"player.play_pause":        actPlayPause,
	"player.back":              actSeekBack,
	"player.forward":           actSeekForward,
	"player.slower":            actSlower,
	"player.faster":            actFaster,
	"player.normal_speed":      actNormalSpeed,
	"player.save_speed":        actSaveSpeed,
	"player.stop":              actStopPlay,
	"react.send":               actSend,
	"react.cancel":             actCancel,
	"react.pick_1":             actPick1,
	"react.pick_2":             actPick2,
	"react.pick_3":             actPick3,
	"react.pick_4":             actPick4,
	"react.pick_5":             actPick5,
	"react.pick_6":             actPick6,
	"react.pick_7":             actPick7,
	"react.pick_8":             actPick8,
	"react.pick_9":             actPick9,
	"react.pick_10":            actPick10,
	"prompt.submit":            actSubmit,
	"prompt.cancel":            actCancel,
	"confirm.yes":              actYes,
	"confirm.no":               actNo,
	"confirm.yes_all":          actYesAll,
	"confirm.no_all":           actNoAll,
	"verify.confirm":           actConfirm,
	"verify.cancel":            actCancel,
}

// keymap resolves a pressed key to an action within a scope. Bindings may be sequences ("gg"
// or "g g"), stored as steps joined by a space. issues lists config problems, reported rather
// than fatal.
type keymap struct {
	rules keybind.Map // what the rest is read from, by path
	binds map[scope]map[string]action
	// prefixes maps each incomplete sequence to its owning scopes, so a press waits for its
	// partner only where the binding lives.
	prefixes map[string]map[scope]bool
	issues   []string
	// labels is each action's keys in resolution order, for help and the legend.
	labels map[scope]map[action][]string
	// jumps, tagKeys and scripts are sequences bound to a place ([keys.jump]), a tag
	// ([keys.tag], by name) or a user command. They resolve only where keys are commands, after
	// the action scopes, so they can neither swallow text nor shadow a built-in.
	jumps   map[string]domain.JumpTarget
	tagKeys map[string]string
	scripts map[string]string
}

// unbind deliberately leaves an action keyless.
const unbind = keybind.Unbound

// keymapFor builds the whole keymap: the action table, then [keys.jump] and user-command
// bindings, refused where they collide with the table.
func keymapFor(dev config.Device) keymap { return keymapOf(keybind.For(dev)) }

// newKeymap builds the keymap without user commands.
func newKeymap(keys config.Keys) keymap { return keymapOf(keybind.New(keys)) }

// withScripts returns k with user-command bindings added, k untouched.
func (k keymap) withScripts(scripts []config.Command) keymap {
	return keymapOf(k.rules.WithScripts(scripts))
}

// keymapOf is rules with each path's action.
func keymapOf(rules keybind.Map) keymap {
	k := keymap{
		rules: rules, prefixes: rules.Prefixes, issues: rules.Issues,
		jumps: rules.Jumps, tagKeys: rules.TagKeys, scripts: rules.Scripts,
		binds: map[scope]map[string]action{}, labels: map[scope]map[action][]string{},
	}
	for s, binds := range rules.Binds {
		k.binds[s] = make(map[string]action, len(binds))
		for seq, path := range binds {
			k.binds[s][seq] = actionOf[path]
		}
	}
	for s, labels := range rules.Labels {
		k.labels[s] = make(map[action][]string, len(labels))
		for path, keys := range labels {
			k.labels[s][actionOf[path]] = keys
		}
	}
	return k
}

// tagFor is the tag a completed sequence puts rooms in, if it is one.
func (k keymap) tagFor(seq string) (string, bool) {
	tag, ok := k.tagKeys[seq]
	return tag, ok
}

// scriptFor is the command a sequence runs, if one does.
func (k keymap) scriptFor(seq string) (string, bool) {
	name, ok := k.scripts[seq]
	return name, ok
}

// jumpFor is the place a completed sequence goes to, if it is one.
func (k keymap) jumpFor(seq string) (domain.JumpTarget, bool) {
	target, ok := k.jumps[seq]
	return target, ok
}

// incomplete reports whether seq could still grow into a binding in one of scopes. A complete
// binding is never incomplete: with "g" and "g g" both bound, "g" fires.
func (k keymap) incomplete(seq string, scopes ...scope) bool {
	owners := k.prefixes[seq]
	for _, s := range scopes {
		if owners[s] {
			return true
		}
	}
	return false
}

// boundIn reports whether seq is a complete binding in one of scopes, or a jump or script
// (bound wherever keys are commands). Checking any scope instead broke `y y` in the timeline
// when `y` was bound in the room list.
func (k keymap) boundIn(seq string, scopes ...scope) bool {
	// Scripts too, or multi-step script bindings are abandoned mid-sequence.
	if _, ok := k.jumps[seq]; ok {
		return true
	}
	if _, ok := k.tagKeys[seq]; ok {
		return true
	}
	if _, ok := k.scripts[seq]; ok {
		return true
	}
	for _, s := range scopes {
		if _, ok := k.binds[s][seq]; ok {
			return true
		}
	}
	return false
}

// lookup resolves key to an action, trying scopes in order; actNone when unbound.
func (k keymap) lookup(key string, scopes ...scope) action {
	for _, s := range scopes {
		if act, ok := k.binds[s][key]; ok {
			return act
		}
	}
	return actNone
}

// keysFor lists the keys bound to act in declaration order, spelled for humans.
func (k keymap) keysFor(s scope, act action) []string {
	keys := k.labels[s][act]
	out := make([]string, len(keys))
	for i, key := range keys {
		out[i] = keybind.SpellSequence(key)
	}
	return out
}

// commandKeyHint is keyHint limited to keys that produce no text, for modes that filter as you
// type.
func (k keymap) commandKeyHint(s scope, act action) string {
	for _, key := range k.keysFor(s, act) {
		if !typesText(key) {
			return key
		}
	}
	return ""
}

// typesText reports whether pressing key would produce a character.
func typesText(key string) bool {
	if strings.Contains(key, "+") {
		return false
	}
	return len([]rune(key)) == 1
}

// keyHint is the first key bound to act (the config's preference), or "".
func (k keymap) keyHint(s scope, act action) string {
	if keys := k.keysFor(s, act); len(keys) > 0 {
		return keys[0]
	}
	return ""
}
