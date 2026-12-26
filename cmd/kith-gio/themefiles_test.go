//go:build gio

package main

import (
	"context"
	"maps"
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/setup"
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

// Export theme writes what the window draws as a theme file that checks: read back and
// named as the mode, it draws the same colors, under the theme's name, else my-<mode>.
func TestAnExportedThemeDrawsTheSame(t *testing.T) {
	dusk := config.GUIThemeFile{Base: "light"}
	dusk.SetRole("accent", "#ff8800")
	dusk.SetRole("badge", "#333333")
	themes := map[string]config.GUIThemeFile{"dusk": dusk, "light": {Base: "light"}, "dark": {Base: "dark"}}
	for _, tc := range []struct {
		name, want string
		shared     config.GUITheme
	}{
		{"a theme named", "dusk", config.GUITheme{Mode: "dusk", Light: config.GUIRoles{Text: "#101010"}}},
		{"system", "my-dark", config.GUITheme{Dark: config.GUIRoles{Accent: "#00ff00"}}},
		{"light", "my-light", config.GUITheme{Mode: "light"}},
	} {
		pal := themeFrom(tc.shared, config.GUITheme{}, themes, schemeDark)
		name, text := themeExport(pal)
		if name != tc.want {
			t.Errorf("%s: offered as %q, want %q", tc.name, name, tc.want)
		}
		back, err := config.ParseGUITheme([]byte(text))
		if err == nil {
			err = setup.GUIThemeFiles(map[string]config.GUIThemeFile{name: back})
		}
		if err != nil {
			t.Fatalf("%s: the export does not check: %v\n%s", tc.name, err, text)
		}
		again := themeFrom(config.GUITheme{Mode: name}, config.GUITheme{}, map[string]config.GUIThemeFile{name: back}, schemeLight)
		if again.mode != pal.mode || !maps.Equal(again.drawn, pal.drawn) {
			t.Errorf("%s: read back it draws %s %v, want %s %v", tc.name, again.mode, again.drawn, pal.mode, pal.drawn)
		}
	}
}

// Export everything writes the whole [gui.theme], this device's own over every
// device's, account and person colors too, as a config reads it back.
func TestExportEverythingWritesTheWholeTheme(t *testing.T) {
	shared := config.GUITheme{Mode: "dusk", Faces: "initials", Dark: config.GUIRoles{Accent: "#111111", Text: "#222222"},
		Accounts: map[string]string{"whatsapp:main/": "#25d366"}, People: map[string]string{"@a:x": "#ff0000"}}
	own := config.GUITheme{Mode: "light", Dark: config.GUIRoles{Accent: "#333333"}, People: map[string]string{"@b:x": "#00ff00"}}
	back, err := config.Decode(everythingExport(themeFrom(shared, own, nil, schemeDark)))
	if err != nil {
		t.Fatal(err)
	}
	got := back.GUI.Theme
	want := map[string]string{
		"mode": "light", "faces": "initials", "dark.accent": "#333333", "dark.text": "#222222",
		"accounts.whatsapp:main/": "#25d366", "people.@a:x": "#ff0000", "people.@b:x": "#00ff00",
	}
	if keys := got.Keys(); len(keys) != len(want) {
		t.Fatalf("the export sets %v, want %v", keys, want)
	}
	for key, v := range want {
		if have, _ := got.Get(key); have != v {
			t.Errorf("%s = %q, want %q", key, have, v)
		}
	}
}

// racingKithd is configKithd with another writer's change landing just before the
// first write, which that write is then refused over.
type racingKithd struct {
	*configKithd
	raced bool
}

func (k *racingKithd) UpdateConfig(ctx context.Context, r *connect.Request[v1.UpdateConfigRequest]) (*connect.Response[v1.UpdateConfigResponse], error) {
	if !k.raced {
		k.raced = true
		k.setShared("light.text", "#0f0f0f")
	}
	return k.configKithd.UpdateConfig(ctx, r)
}

// Importing an Export everything file writes each key where its row in Settings
// writes: this device's file for a key "only this device" holds, every device's for
// the rest. Another writer's change meanwhile is kept, the import written onto it.
func TestImportingEverythingWritesEachKeyWhereItsRowWrites(t *testing.T) {
	k := &racingKithd{configKithd: &configKithd{}}
	u := themeUI(t, k.configKithd, "[gui.theme.dark]\naccent = \"#000001\"\n")
	u.backend = kithdUI(t, k).backend
	text := everythingExport(themeFrom(config.GUITheme{
		Mode: "cobalt", Dark: config.GUIRoles{Accent: "#123456", Text: "#654321"},
		People: map[string]string{"@a:x": "#ff0000"},
	}, config.GUITheme{}, nil, schemeDark))
	imported, ok := everythingIn([]byte(text))
	if !ok {
		t.Fatalf("the export is not read as one:\n%s", text)
	}
	u.mu.Lock()
	p := u.settings
	u.mu.Unlock()
	u.importEverything(t.Context(), p, imported)
	if p.themeNote != "Imported 4 theme settings." {
		t.Fatalf("the page says %q", p.themeNote)
	}
	if got := own(t, u, "dark.accent"); got != "#123456" {
		t.Errorf("this device's dark.accent = %q, want the import's", got)
	}
	for _, key := range []string{"mode", "dark.text", "people.@a:x"} {
		if got := own(t, u, key); got != "" {
			t.Errorf("this device's file got %s = %q", key, got)
		}
	}
	for key, want := range map[string]string{"mode": "cobalt", "dark.text": "#654321", "people.@a:x": "#ff0000", "light.text": "#0f0f0f", "dark.accent": ""} {
		if got := k.shared(key); got != want {
			t.Errorf("every device's %s = %q, want %q", key, got, want)
		}
	}
	if !k.raced {
		t.Fatal("the other writer never wrote")
	}
	if _, ok := everythingIn([]byte("base = \"dark\"\naccent = \"#ffffff\"\n")); ok {
		t.Error("a theme file was read as an Export everything file")
	}
	if _, ok := everythingIn([]byte("not toml at all [")); ok {
		t.Error("garbage was read as an Export everything file")
	}
}
