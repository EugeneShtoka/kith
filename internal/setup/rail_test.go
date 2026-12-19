package setup

import (
	"testing"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// The icons the config gives a tag and a space reach their rail rows.
func TestRailRowsTakeTheConfigsIcons(t *testing.T) {
	t.Parallel()

	cfg := config.Config{Tags: []config.Tag{{Name: "Work", Rule: []string{"*"}, Icon: "💼"}}}
	tags, _, err := Tags(cfg)
	if err != nil {
		t.Fatal(err)
	}
	names := []config.DisplayName{{Target: config.NameTargetSpace + "Family", Icon: "🏠"}}
	space := domain.Space{ID: "matrix:a/!fam:x", Name: "Family"}
	got := map[string]string{}
	for _, r := range domain.BuildRail(RailSpec(tags, config.Rail{}, names), []domain.Space{space}, nil).Rows {
		got[r.Key] = r.Icon
	}
	if got["tag:Work"] != "💼" || got["Family"] != "🏠" {
		t.Errorf("icons by row %v, want Work's and Family's", got)
	}
}
