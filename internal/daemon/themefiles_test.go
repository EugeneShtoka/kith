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

// SaveThemeFile writes a theme beside the config, as written, in the place of one of
// its name, and tells the clients; one that does not check, or a name that would leave
// the folder, writes nothing.
func TestSaveThemeFileWritesItAndTellsTheClients(t *testing.T) {
	w := settingsServed(t, config.Config{})
	dir := config.GUIThemesDir(w.path)
	remote := daemon.NewRemote(w.h.path)
	changes, err := w.c.Changed(t.Context(), connect.NewRequest(&v1.ChangedRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = changes.Close() })
	_ = changes.ResponseHeader() // subscribed once the headers come

	text := "# Dusk: warm on dark.\nbase = \"dark\"\naccent = \"#ff8800\"\n"
	if err = remote.SaveThemeFile(t.Context(), "dusk", []byte(text)); err != nil {
		t.Fatal(err)
	}
	if !changes.Receive() || changes.Msg().GetChange() != v1.Change_CHANGE_THEME_FILES {
		t.Fatalf("the clients were told %v, %v", changes.Msg(), changes.Err())
	}
	if got, rerr := os.ReadFile(filepath.Join(dir, "dusk.toml")); rerr != nil || string(got) != text {
		t.Fatalf("dusk.toml holds %q, %v; want it as written", got, rerr)
	}
	if err = remote.SaveThemeFile(t.Context(), "dusk", []byte("base = \"light\"\n")); err != nil {
		t.Fatal(err)
	}
	themes, err := remote.ThemeFiles(t.Context())
	if err != nil || themes["dusk"].Base != "light" {
		t.Fatalf("dusk saved again is served as %+v, %v", themes["dusk"], err)
	}

	for _, bad := range []struct{ name, text string }{
		{"grey", "base = \"grey\"\n"},
		{"loud", "base = \"dark\"\naccent = \"red\"\n"},
		{"extra", "base = \"dark\"\nsparkle = \"#ffffff\"\n"},
		{"../escape", "base = \"dark\"\n"},
		{"Upper", "base = \"dark\"\n"},
		{"", "base = \"dark\"\n"},
	} {
		_, err := w.c.SaveThemeFile(t.Context(), connect.NewRequest(&v1.SaveThemeFileRequest{Name: bad.name, Text: bad.text}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%q: %v, want invalid argument", bad.name, err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(w.path), "*", "*"))
	escaped, _ := filepath.Glob(filepath.Join(filepath.Dir(w.path), "*.toml"))
	// Only dusk.toml in the themes folder, and only the config beside it.
	if len(files) != 1 || len(escaped) != 1 {
		t.Fatalf("after the refusals the folders hold %v and %v", files, escaped)
	}
}
