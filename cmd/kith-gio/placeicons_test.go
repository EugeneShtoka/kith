//go:build gio

package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// iconKithd is configKithd whose first write finds another writer's change made since
// the window read the config.
type iconKithd struct {
	*configKithd
	once sync.Once
}

func (k *iconKithd) UpdateConfig(ctx context.Context, r *connect.Request[v1.UpdateConfigRequest]) (*connect.Response[v1.UpdateConfigResponse], error) {
	k.once.Do(func() { k.setShared("dark.accent", "#123456") })
	return k.configKithd.UpdateConfig(ctx, r)
}

// iconOf is place's icon as k's config holds it: the tag's own, else the space's.
func (k *iconKithd) iconOf(place string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if tag, ok := domain.TagOf(place); ok {
		for i := range k.cfg.Tags {
			if k.cfg.Tags[i].Name == tag {
				return k.cfg.Tags[i].Icon
			}
		}
		return ""
	}
	return k.cfg.Display.SpaceIcons()[place]
}

// A space's icon is written in its [[display.name]], a tag's in the tag, over another
// writer's change made since the read, which is kept; Clear takes a tag's away; a
// change waits while one is written.
func TestAPlacesIconIsWrittenWhereTheTerminalWritesIt(t *testing.T) {
	k := &iconKithd{configKithd: &configKithd{cfg: config.Config{Tags: []config.Tag{{Name: "Work", Icon: "💼"}}}}}
	u := kithdUI(t, k)
	u.pal = themeOf(config.Config{}, config.Device{})
	u.devicePath = filepath.Join(t.TempDir(), "device.toml")
	if err := os.WriteFile(u.devicePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	family, work := domain.RailRow{Key: "Family", Label: "Family"}, domain.RailRow{Key: "tag:Work", Label: "Work", Icon: "💼"}
	u.mu.Lock()
	u.rail.rows = []domain.RailRow{family, work, {Key: domain.RailFallbackKey, Label: "All"}}
	u.openSettings()
	p := u.settings
	u.setPlaceIcon(t.Context(), &p.icons, family.Key, family.Label, func() (string, error) { return "🏠", nil })
	u.setPlaceIcon(t.Context(), &p.icons, work.Key, work.Label, func() (string, error) { return "X", nil }) // busy: dropped
	u.mu.Unlock()
	settled(t, u, "the icon written", func() bool { return !p.icons.busy })
	if got := k.iconOf("Family"); got != "🏠" {
		t.Errorf("Family's icon = %q (%s)", got, p.icons.note)
	}
	if got := k.shared("dark.accent"); got != "#123456" {
		t.Errorf("the other writer's change = %q, want it kept", got)
	}
	if got := k.iconOf("tag:Work"); got != "💼" {
		t.Errorf("Work's icon = %q, want the change asked while busy dropped", got)
	}
	if got := len(u.iconPlaces()); got != 2 {
		t.Errorf("%d places offered, want the fallback row left out", got)
	}
	u.mu.Lock()
	p.icons.row(&work).clear.Click()
	u.mu.Unlock()
	drawSettings(t, u)
	settled(t, u, "the icon cleared", func() bool { return !p.icons.busy })
	if got := k.iconOf("tag:Work"); got != "" {
		t.Errorf("Work's icon after Clear = %q", got)
	}
	if got := k.iconOf("Family"); got != "🏠" {
		t.Errorf("Family's icon after Work's Clear = %q", got)
	}
}
