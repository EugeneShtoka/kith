//go:build gio

package main

import (
	"slices"
	"testing"

	"github.com/EugeneShtoka/kith/internal/config"
)

// The gallery offers the .toml files GitHub lists in its themes folder, each read from
// the repo's raw files; anything else listed, or served from elsewhere, is left out.
func TestTheGalleryOffersItsOwnThemeFiles(t *testing.T) {
	listing := `[
		{"name": "cobalt.toml", "download_url": "https://raw.githubusercontent.com/EugeneShtoka/kith-themes/main/themes/cobalt.toml"},
		{"name": "dusk.toml", "download_url": "https://raw.githubusercontent.com/EugeneShtoka/kith-themes/main/themes/dusk.toml"},
		{"name": "README.md", "download_url": "https://raw.githubusercontent.com/EugeneShtoka/kith-themes/main/themes/README.md"},
		{"name": "sly.toml", "download_url": "https://example.com/sly.toml"},
		{"name": "fork.toml", "download_url": "https://raw.githubusercontent.com/someone/kith-themes/main/themes/fork.toml"},
		{"name": "folder", "download_url": null}
	]`
	entries, err := galleryEntries([]byte(listing))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.name)
	}
	if !slices.Equal(names, []string{"cobalt", "dusk"}) {
		t.Fatalf("the gallery offers %v", names)
	}
	if _, err := galleryEntries([]byte("<html>rate limited</html>")); err == nil {
		t.Fatal("a listing that is not GitHub's was read")
	}
}

// A saved theme file reaches the window: it reads the files again and draws by them, a
// mode naming the new one in its colors.
func TestASavedThemeFileIsDrawn(t *testing.T) {
	k := &themeKithd{}
	u := kithdUI(t, k)
	shared := config.GUITheme{Mode: "dusk"}
	u.mu.Lock()
	u.useSettings(themeFrom(shared, config.GUITheme{}, nil, schemeDark), config.Device{})
	before := u.pal.background
	u.mu.Unlock()
	u.readThemeFiles(t.Context())
	want, _ := hexColor("#1b1d2b")
	u.mu.Lock()
	defer u.mu.Unlock()
	if before == want || u.pal.background != want || u.th.Bg != want {
		t.Fatalf("background %v before, %v after; want dusk's %v", before, u.pal.background, want)
	}
}
