package tui

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/EugeneShtoka/kith/internal/domain"
)

func (m Model) renderRail(h int) string {
	const w = railWidth
	active := m.focus == paneRail
	lines := make([]string, 0, len(m.rail.groups))
	// The cursor's row, not its index: dividers take rows too.
	cursorRow := 0
	for i, g := range m.rail.groups {
		selected := i == m.rail.cursor
		if selected {
			cursorRow = len(lines)
		}
		lines = append(lines, m.railRow(g, selected, active, w-paneBorder))
		if g.sepAfter {
			lines = append(lines, m.theme.Muted.Render(railDivider(w)))
		}
	}
	return m.framePane("Spaces", windowRows(lines, cursorRow, paneBodyRows(h)), w, h, active)
}

func (m Model) railRow(g group, selected, active bool, inner int) string {
	badge, highlight := m.groupBadge(g)
	icon := g.icon
	if domain.IsPictureIcon(icon) {
		icon = "" // shortcut: a terminal draws no picture icon; draw it in blocks (blockImage) if one is wanted
	}
	label := rowLabel{name: g.label, lead: icon}
	if _, down := m.accountDown(g); down {
		label.lead = strings.TrimSpace(downMark + " " + icon)
	}
	if m.rail.cfg.NetworkColors {
		label.color = m.networkColor(g.network)
	}
	if g.countInLabel {
		label.trail = fmt.Sprintf("(%d)", m.groupSize(g)) // survives a long label's truncation
	}
	return m.listRow(label, badge, highlight, inner, selected, active)
}

func (m Model) groupSize(g group) int {
	view := m.unreadView()
	n := 0
	for i := range m.rooms.all {
		if g.admits(view, m.rooms.all[i]) {
			n++
		}
	}
	return n
}

// listRow lays out a rail or room-list row: marker, label flush left, unread badge
// right-aligned, the row style filling the width. The name is ellipsized rather than
// the badge, so a long name never hides the count.
func (m Model) listRow(label rowLabel, badge string, highlight bool, inner int, selected, active bool) string {
	style := m.theme.PaneRow(selected, active)
	marker := m.theme.Marker(selected, active).Render(cursor(selected))
	inner -= cursorWidth
	lead, trail := label.lead, label.trail
	if lead != "" {
		lead += " "
	}
	if trail != "" {
		trail = " " + trail
	}
	room := ansi.StringWidth(lead) + ansi.StringWidth(trail)
	// One column between name and count, so a long name never abuts its badge.
	space := inner - ansi.StringWidth(badge) - 1
	if label.color != nil {
		return marker + m.coloredRow(label, badge, highlight, inner, space, selected, active)
	}
	if badge == "" || space < 1 {
		return marker + style.Width(inner).Render(lead+nameCell(label.name, inner-room)+trail)
	}
	drawn := lead + nameCell(label.name, space-room) + trail
	pad := strings.Repeat(" ", max(space-ansi.StringWidth(drawn)+1, 0))
	return marker + style.Render(drawn+pad) + m.countCell(badge, highlight, selected, active)
}

// The half-circles that end a pill, one cell each.
const (
	pillLeft  = "\ue0b6"
	pillRight = "\ue0b4"
)

// countCell draws a row's badge on the row's fill: a count as a round-ended pill where the
// terminal draws one, else, as a silent tag's "·N" always is, in its tint alone.
func (m Model) countCell(badge string, highlight, selected, active bool) string {
	tint := m.theme.OnPaneRow(m.theme.Badge(highlight), selected, active)
	if !m.roundPills || strings.HasPrefix(badge, "·") {
		return tint.Render(badge)
	}
	// The ends take the place of the badge's padding, so both forms are as wide.
	return tint.Render(pillLeft) + m.theme.Count(highlight).Render(strings.TrimSpace(badge)) + tint.Render(pillRight)
}

// drawsPillEnds reports whether the terminal, by its XTVERSION name, draws the pill's ends
// itself: elsewhere they need a patched font, and show as boxes without one.
func drawsPillEnds(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "wezterm") || strings.HasPrefix(name, "kitty") || strings.HasPrefix(name, "ghostty")
}

// coloredRow is listRow's row past the marker for a name in its own color: same
// layout, the name a separate segment on the row's fill.
func (m Model) coloredRow(label rowLabel, badge string, highlight bool, inner, space int, selected, active bool) string {
	style := m.theme.PaneRow(selected, active)
	lead, trail := label.lead, label.trail
	if lead != "" {
		lead += " "
	}
	if trail != "" {
		trail = " " + trail
	}
	// As in listRow: with a badge, the name gets space and one column before the count;
	// without, it fills the row.
	width, nameWidth := inner, inner
	if badge != "" && space >= 1 {
		width, nameWidth = space+1, space
	} else {
		badge = ""
	}
	name := nameCell(label.name, nameWidth-ansi.StringWidth(lead)-ansi.StringWidth(trail))
	pad := strings.Repeat(" ", max(width-ansi.StringWidth(lead+name+trail), 0))
	row := style.Render(lead) + style.Foreground(label.color).Render(name) + style.Render(trail+pad)
	if badge == "" {
		return row
	}
	return row + m.countCell(badge, highlight, selected, active)
}

// rowLabel is what a list row says: lead stays on the visual left, name is logical
// (drawn by listRow via nameCell), and trail follows the name and survives truncation.
type rowLabel struct {
	lead  string
	name  string
	trail string
	// color draws the name in its own color (its network's), nil for the row's.
	color color.Color
}

// groupBadge is a rail group's summed unread count ("" when none) and whether any of it
// highlights the user, unrendered so the row can paint it on its background.
func (m Model) groupBadge(g group) (badge string, highlight bool) {
	notifications, highlights := m.groupUnread(g)
	if notifications == 0 {
		return "", false
	}
	return countBadge(notifications), highlights > 0
}

// railDivider spans the rail's interior width (pane width minus its two border columns).
func railDivider(w int) string {
	if n := w - paneBorder; n > 0 {
		return strings.Repeat("─", n)
	}
	return ""
}

func (m Model) renderRooms(w, h int) string {
	active := m.focus == paneRooms
	if m.showingTagPeople() {
		people := m.shownTagPeople()
		return m.framePane(m.tagPeopleTitle(len(people)), m.tagPeopleLines(people, w-paneBorder, paneBodyRows(h), active), w, h, active)
	}
	rows := m.roomRows()
	cursor := m.rowCursor(rows)
	body := paneBodyRows(h)
	// Style only the visible window; styling every row made keypresses O(rooms).
	first := windowStart(cursor, body, len(rows))
	last := min(first+body, len(rows))
	lines := make([]string, 0, last-first)
	if len(rows) == 0 {
		lines = append(lines, m.theme.Muted.Render("(no rooms)"))
	}
	for i := first; i < last; i++ {
		lines = append(lines, m.roomListLine(rows[i], w-paneBorder, i == cursor, active))
	}
	title := isolate(m.rail.label()) // logical: framePane draws it
	// A list longer than the pane shows the cursor position.
	if len(rows) > body {
		title += fmt.Sprintf("  %d/%d", cursor+1, len(rows))
	}
	return m.framePane(title, lines, w, h, active)
}

// roomListLine draws one room-list row (a room, a thread under it, or the count of
// threads the cap left out) via listRow. Threads take their room's color.
func (m Model) roomListLine(r roomRow, inner int, selected, active bool) string {
	tint := m.roomNameColor(r.room)
	switch {
	case r.more > 0:
		return m.listRow(rowLabel{lead: m.prefs.device.Threads.RowMark(), name: m.moreThreadsLabel(r.more), color: tint},
			"", false, inner, selected, active)
	case r.isThread():
		badge := ""
		if r.thread.Unread > 0 {
			badge = countBadge(r.thread.Unread)
		}
		label := rowLabel{lead: m.prefs.device.Threads.RowMark(), name: m.threadRowLabel(r.thread), color: tint}
		if g, _ := m.currentGroup(); g.drafts { // its room may not be listed above it
			label.name = m.roomLabelHere(r.room) + " › " + label.name
		}
		if m.threadDrafted(r.room.ID, r.thread.Root) {
			label.trail = draftMark
		}
		return m.listRow(label, badge, r.thread.Mentions > 0, inner, selected, active)
	}
	label := rowLabel{name: m.roomLabelHere(r.room), color: tint}
	if person, ok := m.roomPerson(r.room); ok {
		label.name = m.besideName(label.name, person)
	}
	switch {
	case r.room.IsInvite():
		// Marked, so an invitation never reads as a room you can just open.
		label.lead = inviteMark
	case r.room.Replacement != "":
		// A replaced room looks ordinary but rejects sends; the mark says it is over.
		label.lead = replacedMark
	}
	// A held draft is marked after the name, so it neither shifts names nor reads as part
	// of the badge.
	if m.hasDraft(r.room.ID) {
		label.trail = draftMark
	}
	badge, highlight := m.unreadBadge(r.room)
	return m.listRow(label, badge, highlight, inner, selected, active)
}

// Row marks: an invitation, a room upgraded into another, a room holding a draft.
const (
	inviteMark   = "✉"
	replacedMark = "→"
	draftMark    = "✎"
)

// unreadBadge is a room's unread marker and whether it highlights the user. Rooms in a
// silent tag show "·N" untinted; a room marked unread with nothing new shows a pill holding "●".
func (m Model) unreadBadge(room domain.Room) (badge string, highlight bool) {
	view := m.unreadView()
	n, highlights := view.count(room)
	if n == 0 {
		if view.marked(room) {
			return " ● ", false
		}
		return "", false
	}
	if view.silenced(room) {
		return fmt.Sprintf("·%d", n), false
	}
	return countBadge(n), highlights > 0
}

// countBadge is an unread count as its pill says it, padded inside the pill.
func countBadge(n int) string { return fmt.Sprintf(" %d ", n) }
