package setup

import (
	"strings"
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

// An icon written as a saved picture's name ("file:") must be one, in a tag and in a
// space's display name; text and a real name are taken.
func TestAPictureIconMustNameASavedPicture(t *testing.T) {
	t.Parallel()

	saved := "file:" + strings.Repeat("ab", 32)
	for icon, ok := range map[string]bool{"💼": true, "FM": true, saved: true, "file:work.png": false, "file:": false} {
		_, _, err := Tags(config.Config{Tags: []config.Tag{{Name: "Work", Rule: []string{"*"}, Icon: icon}}})
		if (err == nil) != ok {
			t.Errorf("tag icon %q: err %v, want taken %v", icon, err, ok)
		}
		err = NameTargets(config.Display{Names: []config.DisplayName{{Target: config.NameTargetSpace + "Work", Icon: icon}}})
		if (err == nil) != ok {
			t.Errorf("space icon %q: err %v, want taken %v", icon, err, ok)
		}
	}
}
