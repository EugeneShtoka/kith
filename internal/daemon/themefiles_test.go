package daemon_test

import (
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// ThemeFiles serves the shipped themes and the files beside the config, one of those
// taking a shipped one's place, to every profile; a file the window could not draw
// refuses them all, as the desktop's relay does.
func TestThemeFilesServesTheShippedAndTheConfigsOwn(t *testing.T) {
	w := settingsServed(t, config.Config{})
	dir := config.GUIThemesDir(w.path)
	remote := daemon.NewRemote(w.h.path)

	themes, err := remote.ThemeFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"light", "dark", "cobalt"} {
		if _, ok := themes[name]; !ok {
			t.Fatalf("with no themes folder, %s is not served: %v", name, themes)
		}
	}

	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if werr := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	write("dusk.toml", "base = \"dark\"\naccent = \"#ff8800\"\ntext = \"#eeeeee\"\n")
	write("cobalt.toml", "base = \"light\"\n")
	themes, err = remote.ThemeFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dusk := themes["dusk"]
	if dusk.Base != "dark" || dusk.Role("accent") != "#ff8800" || dusk.Role("text") != "#eeeeee" || dusk.Role("link") != "" {
		t.Fatalf("dusk is served as %+v", dusk)
	}
	if c := themes["cobalt"]; c.Base != "light" || c.Role("accent") != "" {
		t.Fatalf("the folder's cobalt did not take the shipped one's place: %+v", c)
	}
	res, err := w.c.ThemeFiles(t.Context(), inProfile("work", &v1.ThemeFilesRequest{}))
	if err != nil || len(res.Msg.GetThemes()) != len(themes) {
		t.Fatalf("a profile is served %v, %v; want the %d themes", res, err, len(themes))
	}

	write("bad.toml", "base = \"grey\"\n")
	if _, err := w.c.ThemeFiles(t.Context(), connect.NewRequest(&v1.ThemeFilesRequest{})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("a theme with base grey: %v", err)
	}
	if _, err := remote.ThemeFiles(t.Context()); err == nil {
		t.Fatal("the remote read a folder holding a bad theme")
	}
}
