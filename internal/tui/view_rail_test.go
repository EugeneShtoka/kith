package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A row given an icon draws it before its name, and keeps it when a narrow rail cuts the
// name short; a row without one draws its name alone.
func TestARailRowDrawsItsIcon(t *testing.T) {
	t.Parallel()

	m := newModel()
	groups := groupsOf([]domain.RailRow{{Key: "tag:Work", Label: "Work", Icon: "💼"}, {Key: "tag:Plain", Label: "Plain"}})
	if row := ansi.Strip(m.railRow(groups[0], false, false, 30)); !strings.Contains(row, "💼 Work") {
		t.Errorf("the iconed row is %q, want its icon before its name", row)
	}
	if row := ansi.Strip(m.railRow(groups[1], false, false, 30)); strings.Contains(row, "💼") || !strings.Contains(row, "Plain") {
		t.Errorf("the plain row is %q, want its name alone", row)
	}
	long := groupsOf([]domain.RailRow{{Key: "tag:L", Label: strings.Repeat("Long ", 10), Icon: "💼"}})[0]
	if row := ansi.Strip(m.railRow(long, false, false, 14)); !strings.HasPrefix(strings.TrimLeft(row, " "+cursor(false)), "💼") {
		t.Errorf("a long iconed row is %q, want its icon kept", row)
	}
	pictured := groupsOf([]domain.RailRow{{Key: "tag:Work", Label: "Work", Icon: savedIcon}})[0]
	if row := ansi.Strip(m.railRow(pictured, false, false, 30)); strings.Contains(row, "file:") || !strings.Contains(row, "Work") {
		t.Errorf("a pictured row is %q, want its name alone (no picture in a terminal)", row)
	}
}
