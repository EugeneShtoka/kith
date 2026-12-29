//go:build gio

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"

	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/richtext"
)

// A click on a link opens it with only the frames the window draws for it: none need
// follow the release's. A finger's press has no buttons, as Android reports it.
func TestAClickOpensTheLink(t *testing.T) {
	for name, press := range map[string]pointer.Event{
		"mouse":  {Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary},
		"finger": {Kind: pointer.Press, Source: pointer.Touch},
	} {
		t.Run(name, func(t *testing.T) { clickOpensTheLink(t, press) })
	}
}

func clickOpensTheLink(t *testing.T, press pointer.Event) {
	t.Helper()
	const link = "https://example.org/page"
	dir := t.TempDir()
	out := filepath.Join(dir, "opened")
	script := "#!/bin/sh\nprintf %s \"$1\" > \"$OPENED.part\" && mv \"$OPENED.part\" \"$OPENED\"\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o700); err != nil { // #nosec G306 -- a script to run
		t.Fatal(err)
	}
	t.Setenv("OPENED", out)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	w := newSpanWindow(t, domain.Message{ID: "$a", Sender: "@ann:x", Body: link})
	at := w.in("$a", 20)
	press.Position = at
	w.r.WakeupTime()
	for _, e := range []pointer.Event{
		press,
		{Kind: pointer.Release, Source: press.Source, Position: at.Add(f32.Pt(1, 1))},
	} {
		w.r.Queue(e)
		for range 10 {
			if _, ok := w.r.WakeupTime(); !ok {
				break
			}
			w.frame()
		}
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if got, err := os.ReadFile(out); err == nil { // #nosec G304 -- the test's own file
			if string(got) != link {
				t.Fatalf("opened %q, want %q", got, link)
			}
			return
		}
	}
	t.Fatal("the click opened nothing")
}

// A URL written out in a formatted message is a link, as in a plain one; a link of the
// sender's keeps its own target.
func TestAFormattedMessagesBareURLIsALink(t *testing.T) {
	m := domain.Message{Format: richtext.FromMarkup(`<b>see</b> https://example.org/a <a href="https://example.net">https://shown.example</a>`)}
	_, spans := drawn(m, "")
	var got []string
	for _, s := range spans {
		if s.Link {
			got = append(got, s.Href)
		}
	}
	if len(got) != 2 || got[0] != "https://example.net" || got[1] != "https://example.org/a" {
		t.Fatalf("links = %q", got)
	}
}
