package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	emojidata "github.com/EugeneShtoka/kith/internal/emoji"

	tea "charm.land/bubbletea/v2"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keybind"
	"github.com/EugeneShtoka/kith/internal/notify"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// The settings screen shows every row's current value, since the config file records
// only what differs from the defaults.

type settingKind int

const (
	settingToggle settingKind = iota // flips immediately
	settingChoice                    // opens a picker of the allowed values
	settingText                      // typed below its group's rows
	settingNumber                    // typed in place, or stepped with + and -
	settingList                      // a list of entries, edited one at a time
	settingMulti                     // a set of allowed values, ticked in a picker
	settingOpen                      // leads somewhere rather than holding a value
)

type setting struct {
	key   string
	label string
	// group is the settingGroups entry it is listed under.
	group   string
	show    func(config.Settings) string
	kind    settingKind
	choices []settingChoiceOption
	// edit is what a settingText prompt starts with when the shown form ("no limit") is
	// not typeable back. Empty means unset.
	edit func(config.Settings) string
	// set writes a new value; an error is shown to the user.
	set func(*config.Settings, string) error
	// count is a settingNumber's value; least is the lowest + and - step to.
	count func(config.Settings) int
	least int
	// help says what a typed value may be.
	help string
	// doc is default.toml's text for it; covers lists the properties a hand-written row
	// stands for besides its key, which get no row.
	doc        string
	covers     []string
	entries    func(config.Settings) []string
	setEntries func(*config.Settings, []string) error
	open       func(Model) (Model, tea.Cmd)
	// entryLabel shows a list entry (a room by its name); nil shows it as written.
	entryLabel func(string) string
}

type settingChoiceOption struct {
	value, label, detail string
}

// levelChoices are the notification levels, named by internal/notify.
var levelChoices = func() []settingChoiceOption {
	describe := map[notify.Level]string{
		notify.LevelNone:    "never notify",
		notify.LevelMention: "only when you're named",
		notify.LevelDM:      "mentions and direct messages",
		notify.LevelAll:     "every message",
	}
	levels := notify.Levels()
	out := make([]settingChoiceOption, 0, len(levels))
	for _, l := range levels {
		out = append(out, settingChoiceOption{l.String(), l.String(), describe[l]})
	}
	return out
}()

// mediaModeChoices come from config's vocabulary so the picker cannot offer a mode the
// validator rejects.
var mediaModeChoices = func() []settingChoiceOption {
	describe := map[string]string{
		config.MediaPlaceholder: "a text chip only; the view key opens it full size",
		config.MediaInline:      "drawn in the timeline with block characters",
	}
	modes := config.MediaModes()
	out := make([]settingChoiceOption, 0, len(modes))
	for _, mode := range modes {
		out = append(out, settingChoiceOption{mode, mode, describe[mode]})
	}
	return out
}()

// ringChoices are the sound levels plus unset, meaning the sound follows the popup.
var ringChoices = append([]settingChoiceOption{
	{ringFollowsShow, "same as notifications", "any popup makes its sound"},
}, levelChoices...)

// ringFollowsShow is the shown value for an unset ring; written back as unset.
const ringFollowsShow = "same"

// The notification rows edit two unscoped rules: account-wide and quiet hours, told
// apart by having a schedule.

func accountRuleAt(rules []config.Rule) int {
	for i := range rules {
		if rules[i].Match == "" && rules[i].Sender == "" && rules[i].When == "" {
			return i
		}
	}
	return -1
}

// quietRuleAt is the index of the scheduled account-wide rule (quiet hours), or -1.
func quietRuleAt(rules []config.Rule) int {
	for i := range rules {
		if rules[i].Match == "" && rules[i].Sender == "" && rules[i].When != "" {
			return i
		}
	}
	return -1
}

// editAccountRule applies change to the account-wide rule, creating it on first edit.
func editAccountRule(c *config.Settings, change func(*config.Rule)) {
	at := accountRuleAt(c.Bridge.Notifications.Rules)
	if at < 0 {
		c.Bridge.Notifications.Rules = append(c.Bridge.Notifications.Rules, config.Rule{Name: "everything"})
		at = len(c.Bridge.Notifications.Rules) - 1
	}
	change(&c.Bridge.Notifications.Rules[at])
}

func accountShow(c config.Settings) string {
	if at := accountRuleAt(c.Bridge.Notifications.Rules); at >= 0 && c.Bridge.Notifications.Rules[at].Show != "" {
		return c.Bridge.Notifications.Rules[at].Show
	}
	return notify.LevelMention.String()
}

func setAccountShow(c *config.Settings, v string) error {
	editAccountRule(c, func(r *config.Rule) { r.Show = v })
	return nil
}

// accountRing is the account-wide sound level; unset follows the popup.
func accountRing(c config.Settings) string {
	if at := accountRuleAt(c.Bridge.Notifications.Rules); at >= 0 && c.Bridge.Notifications.Rules[at].Ring != "" {
		return c.Bridge.Notifications.Rules[at].Ring
	}
	return ringFollowsShow
}

func setAccountRing(c *config.Settings, v string) error {
	if v == ringFollowsShow {
		v = ""
	}
	editAccountRule(c, func(r *config.Rule) { r.Ring = v })
	return nil
}

// quietWindowText is the quiet-hours schedule as the prompt accepts it, empty when none.
func quietWindowText(c config.Settings) string {
	if at := quietRuleAt(c.Bridge.Notifications.Rules); at >= 0 {
		return c.Bridge.Notifications.Rules[at].When
	}
	return ""
}

// setQuietWindow writes the schedule onto the scheduled rule, creating it on first
// edit and removing it when cleared.
func setQuietWindow(c *config.Settings, value string) error {
	value = strings.TrimSpace(value)
	at := quietRuleAt(c.Bridge.Notifications.Rules)
	if value == "" || value == "none" {
		if at >= 0 {
			c.Bridge.Notifications.Rules = append(c.Bridge.Notifications.Rules[:at], c.Bridge.Notifications.Rules[at+1:]...)
		}
		return nil
	}
	// The rules' own parser, so what is accepted here works at the next start.
	if _, err := notify.ParseWhen(value); err != nil {
		return fmt.Errorf("%q is not two HH:MM times — try 22:00-08:00, or empty for none", value)
	}
	if at < 0 {
		c.Bridge.Notifications.Rules = append(c.Bridge.Notifications.Rules, config.Rule{Name: "quiet hours", Show: notify.LevelNone.String()})
		at = len(c.Bridge.Notifications.Rules) - 1
	}
	c.Bridge.Notifications.Rules[at].When = value
	return nil
}

// quietShow is what still notifies during quiet hours: the scheduled rule's level.
func quietShow(c config.Settings) string {
	if at := quietRuleAt(c.Bridge.Notifications.Rules); at >= 0 {
		return orDefault(c.Bridge.Notifications.Rules[at].Show, "none")
	}
	return "none"
}

func setQuietShow(c *config.Settings, v string) error {
	at := quietRuleAt(c.Bridge.Notifications.Rules)
	if at < 0 {
		return errors.New("there are no quiet hours yet — set them first")
	}
	c.Bridge.Notifications.Rules[at].Show = v
	return nil
}

// settingsList is every row in display order: curatedSettings, then one per uncovered
// property (settingsgen.go).
var settingsList = buildSettings(curatedSettings)

// curatedSettings are the hand-written rows, for settings that are more than their key.
var curatedSettings = []setting{
	{
		key: "notifications.enabled", group: "notifications", label: "Notifications",
		show: func(c config.Settings) string { return onOff(c.Device.Notifications.Enabled) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Device.Notifications.Enabled = !c.Device.Notifications.Enabled
			return nil
		},
	},
	{
		key: "notifications.show", group: "notifications", label: "Notify me for",
		show:    accountShow,
		kind:    settingChoice,
		choices: levelChoices,
		set:     setAccountShow,
	},
	{
		key: "notifications.ring", group: "notifications", label: "Play a sound for",
		show:    accountRing,
		kind:    settingChoice,
		choices: ringChoices,
		set:     setAccountRing,
	},
	{
		key: "notifications.quiet_hours", group: "notifications", label: "Quiet hours",
		show: func(c config.Settings) string { return orDefault(quietWindowText(c), "none") },
		kind: settingText,
		edit: quietWindowText,
		set:  setQuietWindow,
		help: "a window like 23:00-08:00 — empty for none",
	},
	{
		key: "notifications.quiet_show", group: "notifications", label: "During quiet hours, notify for",
		show:    quietShow,
		kind:    settingChoice,
		choices: levelChoices,
		set:     setQuietShow,
	},
	{
		key: "notifications.desktop", group: "notifications", label: "Desktop popups",
		show: func(c config.Settings) string { return onOff(c.Device.Notifications.Desktop) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Device.Notifications.Desktop = !c.Device.Notifications.Desktop
			return nil
		},
	},
	{
		key: "notifications.rules", group: "notifications", label: "Notification rules",
		show: func(c config.Settings) string { return ruleCountNote(len(c.Bridge.Notifications.Rules)) },
		kind: settingOpen,
		open: Model.openRuleList,
	},
	{
		key: "notifications.sound", group: "notifications", label: "Notification sound",
		show: func(c config.Settings) string { return orDefault(c.Device.Notifications.Sound, "silent") },
		kind: settingText,
		edit: func(c config.Settings) string { return c.Device.Notifications.Sound },
		set:  func(c *config.Settings, v string) error { c.Device.Notifications.Sound = v; return nil },
		help: "a sound file's path — empty for silent",
	},
	{
		key: "notifications.timeout", group: "notifications", label: "Popup stays up for",
		show: func(c config.Settings) string { return timeoutNote(c.Device.Notifications) },
		kind: settingNumber,
		edit: func(c config.Settings) string {
			if c.Device.Notifications.Timeout == nil {
				return ""
			}
			return strconv.Itoa(*c.Device.Notifications.Timeout)
		},
		set:   setPopupTimeout,
		count: popupSeconds,
		least: -1,
		help:  "seconds — -1 until dismissed, 0 your desktop's default, empty kith's default",
	},
	{
		key: "display.open_in_insert_mode", group: "composer", label: "Open rooms ready to type",
		show: func(c config.Settings) string { return onOff(c.Device.Display.OpenInInsertMode()) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Device.Display.OpenInInsert = flipped(c.Device.Display.OpenInInsertMode())
			return nil
		},
	},
	{
		// Send and newline are a pair, so flipping enter writes both.
		key: "keys.insert.enter", group: "composer", label: "Enter key",
		show: enterKeyShow,
		kind: settingToggle,
		set:  toggleEnterKey,
	},
	{
		key: "display.color_messages", group: "display", label: "Tint message bodies",
		show: func(c config.Settings) string { return onOff(c.Device.Display.ColorMessages) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Device.Display.ColorMessages = !c.Device.Display.ColorMessages
			return nil
		},
	},
	{
		key: "display.room_name_rules", group: "names", label: "Name rules apply to room names",
		show: func(c config.Settings) string { return onOff(c.Bridge.Display.ApplyRoomNameRules()) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Bridge.Display.RoomNameRules = flipped(c.Bridge.Display.ApplyRoomNameRules())
			return nil
		},
	},
	{
		key: "display.max_name_length", group: "names", label: "Sender name width",
		show:  func(c config.Settings) string { return showCount(c.Device.Display.MaxNameLength, "no limit") },
		kind:  settingNumber,
		edit:  func(c config.Settings) string { return countText(c.Device.Display.MaxNameLength) },
		set:   func(c *config.Settings, v string) error { return setInt(&c.Device.Display.MaxNameLength, v) },
		count: func(c config.Settings) int { return c.Device.Display.MaxNameLength },
		help:  "columns — 0 or empty for no limit",
	},
	{
		key: "display.unread", group: "display", label: "Unread badges count",
		show: func(c config.Settings) string { return orDefault(c.Bridge.Display.Unread, config.UnreadMessages) },
		kind: settingChoice,
		choices: []settingChoiceOption{
			{config.UnreadMessages, config.UnreadMessages, "what you have not read"},
			{config.UnreadNotifications, config.UnreadNotifications,
				"what your push rules would have pinged you about"},
		},
		set: func(c *config.Settings, v string) error { c.Bridge.Display.Unread = v; return nil },
	},
	{
		key: "display.media.mode", group: "media", label: "Images",
		show: func(c config.Settings) string {
			return orDefault(c.Device.Display.Media.Mode, config.MediaPlaceholder)
		},
		kind:    settingChoice,
		choices: mediaModeChoices,
		set:     func(c *config.Settings, v string) error { c.Device.Display.Media.Mode = v; return nil },
	},
	{
		key: "display.media.max_height", group: "media", label: "Inline image height",
		show:  func(c config.Settings) string { return showCount(c.Device.Display.Media.MaxHeight, "default") },
		kind:  settingNumber,
		edit:  func(c config.Settings) string { return countText(c.Device.Display.Media.MaxHeight) },
		set:   func(c *config.Settings, v string) error { return setInt(&c.Device.Display.Media.MaxHeight, v) },
		count: func(c config.Settings) int { return c.Device.Display.Media.MaxHeight },
		help:  "rows — 0 or empty for the default",
	},
	{
		key: "codes.length", group: "codes", label: "Code length",
		show:   func(c config.Settings) string { return showRange(c.Bridge.Codes.Min(), c.Bridge.Codes.Max()) },
		kind:   settingText,
		edit:   func(c config.Settings) string { return showRange(c.Bridge.Codes.Min(), c.Bridge.Codes.Max()) },
		set:    setCodeLength,
		covers: []string{"codes.min_length", "codes.max_length"},
		help:   "a range like 4-8, or 6 for exactly six — empty for the default",
	},
	{
		key: "codes.letters", group: "codes", label: "Codes may contain letters",
		show: func(c config.Settings) string { return onOff(c.Bridge.Codes.LettersAllowed()) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Bridge.Codes.Letters = flipped(c.Bridge.Codes.LettersAllowed())
			return nil
		},
	},
	{
		key: "codes.digits", group: "codes", label: "Codes may contain digits",
		show: func(c config.Settings) string { return onOff(c.Bridge.Codes.DigitsAllowed()) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Bridge.Codes.Digits = flipped(c.Bridge.Codes.DigitsAllowed())
			return nil
		},
	},
	{
		key: "codes.require_digit", group: "codes", label: "Codes must contain a digit",
		show: func(c config.Settings) string { return onOff(c.Bridge.Codes.DigitRequired()) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			c.Bridge.Codes.RequireDigit = flipped(c.Bridge.Codes.DigitRequired())
			return nil
		},
	},
	{
		// Turning it on is refused unless [clipboard] command and [codes] include are set,
		// rather than reading "on" while doing nothing.
		key: "clipboard.auto_copy", group: "codes", label: "Auto-copy codes as they arrive",
		show: func(c config.Settings) string { return onOff(c.Bridge.Clipboard.AutoCopy) },
		kind: settingToggle,
		set: func(c *config.Settings, _ string) error {
			if c.Bridge.Clipboard.AutoCopy {
				c.Bridge.Clipboard.AutoCopy = false
				return nil
			}
			flipped := c.Bridge
			flipped.Clipboard.AutoCopy = true
			if err := setup.AutoCopyUnavailable(flipped, c.Device); err != nil {
				return err
			}
			c.Bridge.Clipboard.AutoCopy = true
			return nil
		},
	},
	{
		key: "codes.symbols", group: "codes", label: "Other characters in a code",
		show: func(c config.Settings) string { return orDefault(c.Bridge.Codes.Symbols, "none") },
		kind: settingText,
		edit: func(c config.Settings) string { return c.Bridge.Codes.Symbols },
		set:  func(c *config.Settings, v string) error { c.Bridge.Codes.Symbols = v; return nil },
		help: "the characters, written together — empty for none",
	},
	{
		key: "display.emoji.set", group: "emoji", label: "Emoji set",
		show: func(c config.Settings) string { return orDefault(c.Device.Display.Emoji.Set, emojiCurated) },
		kind: settingChoice,
		choices: []settingChoiceOption{
			{emojiCurated, emojiCurated, fmt.Sprintf("%d hand-picked, browsable end to end", len(emojidata.Curated))},
			{emojiStandard, emojiStandard, fmt.Sprintf("+%d single-glyph emoji from Unicode", len(emojidata.Standard))},
			{emojiComplete, emojiComplete, fmt.Sprintf("+%d composed: families, professions, flags", len(emojidata.Sequences))},
		},
		set: func(c *config.Settings, v string) error { c.Device.Display.Emoji.Set = v; return nil },
	},
	{
		key: "display.time_format", group: "look", label: "Time format",
		show:    func(c config.Settings) string { return orDefault(c.Bridge.Display.TimeFormat, domain.DefaultTimeStyle) },
		kind:    settingChoice,
		choices: timeStyleChoices(),
		set:     func(c *config.Settings, v string) error { c.Bridge.Display.TimeFormat = v; return nil },
	},
	{
		key: "display.skin_tone", group: "emoji", label: "Emoji skin tone",
		show:    func(c config.Settings) string { return orDefault(c.Device.Display.SkinTone, "none") },
		kind:    settingChoice,
		choices: skinToneChoices(),
		set:     func(c *config.Settings, v string) error { c.Device.Display.SkinTone = v; return nil },
	},
	{
		key: "display.reactions.scope", group: "emoji", label: "React palette ranking",
		show: func(c config.Settings) string { return orDefault(c.Device.Display.Reactions.Scope, "room") },
		kind: settingChoice,
		choices: []settingChoiceOption{
			{"room", "room", "this conversation, then its space, then everywhere"},
			{"space", "space", "the space, then everywhere"},
			{"global", "global", "one ranking everywhere"},
			{"static", "static", "no ranking; the fixed list"},
		},
		set: func(c *config.Settings, v string) error { c.Device.Display.Reactions.Scope = v; return nil },
	},
	{
		key: "backup.every", group: "advanced", label: "Backup · schedule",
		show:   showBackupSchedule,
		kind:   settingText,
		edit:   func(c config.Settings) string { return orDefault(c.Bridge.Backup.Cron, c.Bridge.Backup.Every) },
		set:    setBackupSchedule,
		covers: []string{"backup.cron"},
		help:   "an interval (6h, 7d) or a cron expression (0 3 * * *) — empty for every 24h",
	},
}

// showBackupSchedule is [backup]'s schedule in words: its cron expression or interval.
func showBackupSchedule(c config.Settings) string {
	switch {
	case strings.TrimSpace(c.Bridge.Backup.Cron) != "":
		return "cron " + c.Bridge.Backup.Cron
	case strings.TrimSpace(c.Bridge.Backup.Every) != "":
		return "every " + c.Bridge.Backup.Every
	}
	return "every 24h (default)"
}

// setBackupSchedule writes a typed schedule to [backup] cron when it reads as a cron
// expression (five fields, a descriptor like @daily, or a CRON_TZ= prefix), else to
// every, clearing the other so only one is set; empty clears both (the default).
// setup.Backups checks what was written.
func setBackupSchedule(c *config.Settings, v string) error {
	v = strings.TrimSpace(v)
	c.Bridge.Backup.Every, c.Bridge.Backup.Cron = "", ""
	if len(strings.Fields(v)) == 5 || strings.HasPrefix(v, "@") || strings.HasPrefix(v, "CRON_TZ=") {
		c.Bridge.Backup.Cron = v
	} else {
		c.Bridge.Backup.Every = v
	}
	return nil
}

// timeStyleChoices is every time style, each with how 14:30 looks in it.
func timeStyleChoices() []settingChoiceOption {
	styles := domain.TimeStyles()
	out := make([]settingChoiceOption, 0, len(styles))
	for _, s := range styles {
		out = append(out, settingChoiceOption{s[0], s[0], s[1]})
	}
	return out
}

func skinToneChoices() []settingChoiceOption {
	names := skinToneNames()
	out := make([]settingChoiceOption, 0, len(names))
	for _, name := range names {
		sample := "👍"
		if mod := skinToneModifier(name); mod != "" {
			sample = "👍" + mod
		}
		out = append(out, settingChoiceOption{name, name, sample + " 👋" + skinToneModifier(name)})
	}
	return out
}

// Settings are two levels: groups, then a group's settings. A change is applied and
// saved at once and the group stays open on the same row; esc steps back.

type settingGroup struct{ key, label string }

var settingGroups = []settingGroup{
	{"notifications", "Notifications"},
	{"names", "Names"},
	{"display", "Messages"},
	{"rooms", "Rail and room list"},
	{"composer", "Composer"},
	{"media", "Images and media"},
	{"emoji", "Emoji and reactions"},
	{"look", "Look"},
	{"spelling", "Spelling"},
	{"completion", "Completion"},
	{"assist", "Assistant"},
	{"codes", "Codes and clipboard"},
	{"filters", "Filters"},
	{"agent", "AI agent access"},
	{"networks", "Accounts and networks"},
	{"advanced", "Commands, logs and schedule"},
	{"keys", "Keys"},
	{"places", "Places"},
}

func groupSettings(group string) []setting {
	var out []setting
	for i := range settingsList {
		if settingsList[i].group == group {
			out = append(out, settingsList[i])
		}
	}
	return out
}

func groupLabel(group string) string {
	for _, g := range settingGroups {
		if g.key == group {
			return g.label
		}
	}
	return group
}

func (m Model) openSettings() (Model, tea.Cmd) { return m.settingsTop(""), m.askConfigConflicts() }

// configConflicter is a daemon that tells which keys of the config the bridges of its mesh
// wrote concurrently with different values. Optional, like configStore.
type configConflicter interface {
	ConfigConflicts(ctx context.Context) ([]domain.ConfigConflict, error)
}

// configConflictsMsg is the keys in conflict, by TOML path.
type configConflictsMsg struct{ paths map[string]bool }

// askConfigConflicts asks the daemon which keys are in conflict, so their rows say so.
func (m Model) askConfigConflicts() tea.Cmd {
	c, ok := m.backend.(configConflicter)
	if !ok {
		return nil
	}
	ctx := m.ctx
	return func() tea.Msg {
		conflicts, err := c.ConfigConflicts(ctx)
		if err != nil {
			return nil // a daemon without a mesh, or gone: no row says anything
		}
		paths := make(map[string]bool, len(conflicts))
		for _, k := range conflicts {
			paths[k.Path] = true
		}
		return configConflictsMsg{paths: paths}
	}
}

// handleConfigConflicts keeps the keys in conflict, and shows them in the group open.
func (m Model) handleConfigConflicts(msg configConflictsMsg) (Model, tea.Cmd) {
	m.conf.conflicts = msg.paths
	if m.picker.kind == pickerSetting && m.choosing.settingGroup != "" {
		at, _ := m.picker.selected()
		m = m.settingsIn(m.choosing.settingGroup, at.value)
	}
	return m, nil
}

// conflictNote is what a row adds when bridges of the mesh disagree on its key.
const conflictNote = " · bridges disagree: kith config conflicts"

// settingsTop shows the groups, the cursor on at. A group holding one row that leads
// somewhere (Tags) is that row.
func (m Model) settingsTop(at string) Model {
	items := make([]pickerItem, 0, len(settingGroups))
	for _, g := range settingGroups {
		rows := m.groupRows(g.key)
		detail := fmt.Sprintf("%d settings", len(rows))
		if len(rows) == 1 {
			detail = rows[0].show(m.settings())
		}
		items = append(items, pickerItem{label: g.label, detail: detail, value: g.key, match: g.label})
	}
	m.choosing.setting, m.choosing.settingGroup = "", ""
	m.picker = newPicker(pickerSettingGroups, items).at(at)
	return m
}

func (m Model) settingsIn(group, at string) Model {
	rows := m.groupRows(group)
	items := make([]pickerItem, 0, len(rows))
	for i := range rows {
		items = append(items, pickerItem{
			label:  rows[i].label,
			detail: choiceWords(rows[i], rows[i].show(m.settings())) + m.conflictNote(rows[i]),
			value:  rows[i].key,
			match:  rows[i].label + " " + rows[i].key,
		})
	}
	m.choosing.settingGroup, m.choosing.setting = group, at
	spec := pickerSpecs[pickerSetting]
	spec.title = "Settings: " + m.settingGroupLabel(group)
	m.picker = newPickerWith(pickerSetting, spec, items).at(at)
	return m
}

// choiceWords is a value as its row shows it: an empty choice by its option's words ("unset").
func choiceWords(s setting, value string) string {
	if value != "" {
		return value
	}
	for _, c := range s.choices {
		if c.value == "" {
			return c.label
		}
	}
	return value
}

// chooseSettingGroup opens a group; a single row leading somewhere goes straight there.
func (m Model) chooseSettingGroup(group string) (Model, tea.Cmd) {
	if rows := m.groupRows(group); len(rows) == 1 && rows[0].kind == settingOpen {
		m.choosing.settingGroup = group
		return m.chooseSetting(rows[0].key) // a record table's row has no open of its own
	}
	return m.settingsIn(group, ""), nil
}

// chooseSetting acts on a setting by kind. The group stays open: a toggle flips in
// place, a choice returns to it, a typed value is typed below the rows.
func (m Model) chooseSetting(key string) (Model, tea.Cmd) {
	s, ok := m.setting(key)
	if !ok {
		return m.settingsTop(m.choosing.settingGroup), nil
	}
	switch s.kind {
	case settingOpen:
		m.choosing.setting = key
		if s.open == nil { // a record table's or key table's row: its rows
			return m.settingsIn(key, ""), nil
		}
		return s.open(m)
	case settingToggle:
		return m.writeSetting(s, "")
	case settingChoice:
		m.choosing.setting = key
		m.picker = newPicker(pickerSettingValue, settingValueItems(s, s.show(m.settings()))).at(s.show(m.settings()))
		return m, nil
	case settingMulti:
		return m.settingSetOpen(s), nil
	case settingText, settingNumber:
		return m.editSettingInPlace(s, editText(s, m.settings())), nil
	case settingList:
		return m.settingEntriesOpen(s.key, ""), nil
	}
	return m, nil
}

// editSettingInPlace types a value for the setting below its group's rows, starting from text, selected
// so the first key replaces it.
func (m Model) editSettingInPlace(s setting, text string) Model {
	m = m.settingsIn(s.group, s.key)
	m = m.openPromptWith(promptSetting, text)
	m.prompt.fresh = text != ""
	return m
}

// stepSetting moves the number under the cursor by delta, no lower than its least.
func (m Model) stepSetting(delta int) (Model, tea.Cmd) {
	item, ok := m.picker.selected()
	if !ok {
		return m, nil
	}
	s, ok := m.setting(item.value)
	if !ok || s.kind != settingNumber {
		return m.say("+ and - change numbers; enter changes this one"), nil
	}
	return m.writeSetting(s, strconv.Itoa(max(s.count(m.settings())+delta, s.least)))
}

func settingValueItems(s setting, current string) []pickerItem {
	items := make([]pickerItem, 0, len(s.choices))
	for _, choice := range s.choices {
		detail := choice.detail
		if choice.value == current {
			detail = "current · " + detail
		}
		items = append(items, pickerItem{
			label:  choice.label,
			detail: detail,
			value:  choice.value,
			match:  choice.label + " " + choice.detail,
		})
	}
	return items
}

func (m Model) chooseSettingValue(value string) (Model, tea.Cmd) {
	s, ok := m.setting(m.choosing.setting)
	if !ok {
		return m.settingsTop(m.choosing.settingGroup), nil
	}
	return m.writeSetting(s, value)
}

// submitSetting applies a typed value. One that won't parse stays on the row, the
// reason on the status line.
func (m Model) submitSetting(value string) (Model, tea.Cmd) {
	s, ok := m.setting(m.choosing.setting)
	if !ok {
		return m, nil
	}
	cfg := m.settings().Clone()
	if err := s.set(&cfg, strings.TrimSpace(value)); err != nil {
		m = m.editSettingInPlace(s, value)
		m.prompt.fresh = false
		return m.sayErr(s.label, err), nil
	}
	return m.writeSetting(s, strings.TrimSpace(value))
}

// writeSetting applies one setting, saves, and reopens its group on its row; a value
// that won't parse changes nothing.
func (m Model) writeSetting(s setting, value string) (Model, tea.Cmd) {
	cfg := m.settings().Clone()
	if err := s.set(&cfg, value); err != nil {
		return m.settingsIn(s.group, s.key).sayErr(s.label, err), nil
	}
	next, cmd := m.applySettings(cfg, s.label+": "+s.show(cfg))
	return next.settingsIn(s.group, s.key), cmd
}

// settingPromptLabel names what a settings prompt sets: the row's label, or its list's
// for an entry.
func (m Model) settingPromptLabel() string {
	s, ok := m.setting(m.choosing.setting)
	if !ok {
		return "set to: "
	}
	if m.prompt.kind == promptSettingEntry {
		return s.label + " entry: "
	}
	return s.label + ": "
}

func (m Model) settingHelp() string {
	if m.prompt.kind == promptSettingEntry {
		return "the entry — empty removes it"
	}
	s, ok := m.setting(m.choosing.setting)
	if !ok || s.help == "" {
		return "type the new value"
	}
	return s.help
}

// popupSeconds is the popup timeout as + and - step it: -1 until dismissed, 0 the
// desktop's default, else seconds.
func popupSeconds(c config.Settings) int {
	if t := c.Device.Notifications.Timeout; t != nil && *t <= 0 {
		return *t
	}
	return int(c.Device.Notifications.PopupTimeout().Seconds())
}

func findSetting(key string) (setting, bool) {
	for i := range settingsList {
		if settingsList[i].key == key {
			return settingsList[i], true
		}
	}
	return setting{}, false
}

func timeoutNote(n config.DeviceNotifications) string {
	if n.Timeout == nil {
		return strconv.Itoa(int(n.PopupTimeout().Seconds())) + "s"
	}
	switch {
	case *n.Timeout < 0:
		return "until dismissed"
	case *n.Timeout == 0:
		return "your desktop's default"
	}
	return strconv.Itoa(int(n.PopupTimeout().Seconds())) + "s"
}

// setPopupTimeout reads a number of seconds; empty restores the default.
func setPopupTimeout(c *config.Settings, v string) error {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		c.Device.Notifications.Timeout = nil
		return nil
	}
	seconds, err := strconv.Atoi(trimmed)
	if err != nil {
		return fmt.Errorf(
			"%q is not a number of seconds (-1 keeps it up until dismissed, 0 leaves the length to your desktop)", v)
	}
	// Any negative is "never", normalized to the config's one spelling.
	if seconds < 0 {
		seconds = -1
	}
	c.Device.Notifications.Timeout = &seconds
	return nil
}

func ruleCountNote(n int) string {
	switch n {
	case 0:
		return "none"
	case 1:
		return "1 rule"
	default:
		return strconv.Itoa(n) + " rules"
	}
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

// orDefault names the default when v is unset. Undecorated, because the shown value
// is compared against the choices to mark the current one.
func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// showCount renders a number, naming what zero means rather than "0".
func showCount(n int, zero string) string {
	if n == 0 {
		return zero
	}
	return strconv.Itoa(n)
}

// showRange renders a length range, collapsing a range of one.
func showRange(lo, hi int) string {
	if lo == hi {
		return strconv.Itoa(lo)
	}
	return strconv.Itoa(lo) + "-" + strconv.Itoa(hi)
}

// setCodeLength parses "4-8", or a single number for an exact length.
func setCodeLength(c *config.Settings, value string) error {
	if value == "" {
		c.Bridge.Codes.MinLength, c.Bridge.Codes.MaxLength = 0, 0
		return nil
	}
	lo, hi, ranged := strings.Cut(value, "-")
	if !ranged {
		hi = lo
	}
	var min, max int
	if err := setInt(&min, strings.TrimSpace(lo)); err != nil {
		return err
	}
	if err := setInt(&max, strings.TrimSpace(hi)); err != nil {
		return err
	}
	if min < 1 || max < min {
		return fmt.Errorf("%q is not a length range — try 4-8, or 6 for exactly six", value)
	}
	c.Bridge.Codes.MinLength, c.Bridge.Codes.MaxLength = min, max
	return nil
}

func editText(s setting, cfg config.Settings) string {
	if s.edit != nil {
		return s.edit(cfg)
	}
	return s.show(cfg)
}

// countText is a count as the parser writes it: empty when unset.
func countText(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// setInt parses a count; empty means unset (zero).
func setInt(target *int, value string) error {
	if value == "" {
		*target = 0
		return nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return fmt.Errorf("%q is not a number", value)
	}
	*target = n
	return nil
}

func enterKeyShow(c config.Settings) string {
	return fmt.Sprintf("%s sends · %s new line",
		firstKey(c.Device.Keys.Bindings["insert.send"]), firstKey(c.Device.Keys.Bindings["insert.newline"]))
}

// toggleEnterKey swaps the send and newline bindings, so no key is claimed twice.
func toggleEnterKey(c *config.Settings, _ string) error {
	b := c.Device.Keys.Bindings
	b["insert.send"], b["insert.newline"] = b["insert.newline"], b["insert.send"]
	return nil
}

// firstKey is a binding list's preferred key, the one the app shows.
func firstKey(list string) string {
	if keys := config.SplitKeys(list); len(keys) > 0 {
		return keybind.SpellSequence(keys[0])
	}
	return "(unbound)"
}

func flipped(v bool) *bool {
	v = !v
	return &v
}

// conflictNote is conflictNote when bridges disagree on s's key or one it covers.
func (m Model) conflictNote(s setting) string {
	if m.conf.conflicts[s.key] || slices.ContainsFunc(s.covers, func(k string) bool { return m.conf.conflicts[k] }) {
		return conflictNote
	}
	return ""
}
