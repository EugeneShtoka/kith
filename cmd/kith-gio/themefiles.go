//go:build gio

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/widget"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/filedialog"
)

// The gallery is the public kith-themes repo: its themes/ folder as GitHub lists it, each
// file read from where GitHub serves it raw.
const (
	galleryList = "https://api.github.com/repos/EugeneShtoka/kith-themes/contents/themes"
	galleryRaw  = "https://raw.githubusercontent.com/EugeneShtoka/kith-themes/"
	// themeMax bounds what is read of a listing or a theme: both are small.
	themeMax = 1 << 20
)

// themeFiles is the Theme's import and gallery: the buttons, and the gallery once asked.
type themeFiles struct {
	importBtn, galleryBtn    widget.Clickable
	exportBtn, everythingBtn widget.Clickable
	gallery                  *themeGallery
}

// themeGallery is the gallery's listing: read is false until GitHub answers.
type themeGallery struct {
	read    bool
	entries []galleryEntry
}

// galleryEntry is one theme in the gallery: its name, where it is read from, and its Add.
type galleryEntry struct {
	name, url string
	add       widget.Clickable
}

var galleryClient = &http.Client{Timeout: 20 * time.Second}

// readThemeFiles reads the theme files again, as a saved one asks, and draws by them.
func (u *ui) readThemeFiles(ctx context.Context) {
	u.mu.Lock()
	had := u.pal.themes
	u.mu.Unlock()
	themes := readThemes(ctx, u.backend, had)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.useSettings(themeFrom(u.pal.shared, u.pal.own, themes, u.pal.scheme), u.device)
	u.w.Invalidate()
}

// importTheme asks for a theme file and has kithd keep it, named as the file is.
func (u *ui) importTheme(ctx context.Context, p *settingsPage) {
	go func() {
		path, err := chooseFile(ctx, "Import a theme file")
		if errors.Is(err, filedialog.ErrCanceled) {
			return
		}
		var text []byte
		if err == nil {
			text, err = readSmall(path)
		}
		name := strings.ToLower(strings.TrimSuffix(filepath.Base(path), ".toml"))
		if err == nil {
			err = u.backend.SaveThemeFile(ctx, name, text)
		}
		u.themeSaved(p, name, err)
	}()
}

// readGallery lists the gallery for g.
func (u *ui) readGallery(ctx context.Context, p *settingsPage, g *themeGallery) {
	entries, err := fetchGallery(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if err != nil {
		p.themeNote = "Could not read the gallery: " + err.Error()
		if p.themeFiles.gallery == g {
			p.themeFiles.gallery = nil
		}
		return
	}
	g.entries, g.read = entries, true
}

// addFromGallery reads e's theme and has kithd keep it.
func (u *ui) addFromGallery(ctx context.Context, p *settingsPage, e *galleryEntry) {
	name, url := e.name, e.url
	go func() {
		text, err := fetch(ctx, url)
		if err == nil {
			err = u.backend.SaveThemeFile(ctx, name, text)
		}
		u.themeSaved(p, name, err)
	}()
}

// themeSaved says on p how saving the theme name went.
func (u *ui) themeSaved(p *settingsPage, name string, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.w.Invalidate()
	if err != nil {
		p.themeNote = "Could not add the theme " + name + ": " + err.Error()
		return
	}
	p.themeNote = "Added the theme " + name + ": pick it in Mode."
}

// exportFile writes text as name where the person picks, and says how it went on p.
func (u *ui) exportFile(ctx context.Context, p *settingsPage, name, text string) {
	go func() {
		path, err := saveFile(ctx, name, []byte(text))
		if errors.Is(err, filedialog.ErrCanceled) {
			return
		}
		u.mu.Lock()
		defer u.mu.Unlock()
		defer u.w.Invalidate()
		if err != nil {
			p.themeNote = "Could not export: " + err.Error()
			return
		}
		p.themeNote = "Exported to " + path + "."
	}()
}

// themeExport is the theme pal draws as a theme file, and the name it is offered under:
// the theme the mode names, else "my-" and the mode drawn.
func themeExport(pal palette) (name, text string) {
	mode, _ := pal.own.Get("mode")
	if mode == "" {
		mode, _ = pal.shared.Get("mode")
	}
	name = mode
	if _, ok := pal.themes[mode]; !ok || mode == "light" || mode == "dark" {
		name = "my-" + pal.mode
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: the colors kith drew, exported.\nbase = %q\n", name, pal.mode)
	for _, role := range config.GUIThemeRoles() {
		if c, ok := pal.drawn[role]; ok {
			fmt.Fprintf(&b, "%s = %q\n", role, c)
		}
	}
	return name, b.String()
}

// everythingExport is the whole [gui.theme] pal is drawn from, as config tables: every
// device's, with this device's own over it, account and person colors too.
func everythingExport(pal palette) string {
	var merged config.GUITheme
	for _, key := range slices.Concat(pal.shared.Keys(), pal.own.Keys()) {
		v, _ := pal.shared.Get(key)
		if own, _ := pal.own.Get(key); own != "" {
			v = own
		}
		merged.Set(key, v)
	}
	return "# kith's [gui.theme], exported: every device's, with this device's own over it.\n\n" + config.EncodeGUITheme(merged)
}

// fetchGallery is the gallery's themes, from GitHub's listing of its folder.
func fetchGallery(ctx context.Context) ([]galleryEntry, error) {
	body, err := fetch(ctx, galleryList)
	if err != nil {
		return nil, err
	}
	return galleryEntries(body)
}

// galleryEntries reads GitHub's listing of the themes folder: its .toml files read from
// the gallery's raw files, nothing served from elsewhere.
func galleryEntries(listing []byte) ([]galleryEntry, error) {
	var files []struct {
		Name string `json:"name"`
		URL  string `json:"download_url"`
	}
	if err := json.Unmarshal(listing, &files); err != nil {
		return nil, fmt.Errorf("the listing: %w", err)
	}
	var out []galleryEntry
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name, ".toml")
		if !ok || !strings.HasPrefix(f.URL, galleryRaw) {
			continue
		}
		out = append(out, galleryEntry{name: name, url: f.URL})
	}
	return out, nil
}

// fetch reads url, at most themeMax of it.
func fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", url, err)
	}
	res, err := galleryClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", req.URL.Host, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, themeMax))
	if err != nil {
		return nil, fmt.Errorf("reading from %s: %w", req.URL.Host, err)
	}
	return body, nil
}

// readSmall reads the file at path, at most themeMax of it.
func readSmall(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the file the person picked
	if err != nil {
		return nil, fmt.Errorf("opening the theme file: %w", err)
	}
	defer func() { _ = f.Close() }()
	text, err := io.ReadAll(io.LimitReader(f, themeMax))
	if err != nil {
		return nil, fmt.Errorf("reading the theme file: %w", err)
	}
	return text, nil
}
