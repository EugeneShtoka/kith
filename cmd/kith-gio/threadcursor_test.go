//go:build gio

package main

import (
	"context"
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// The open thread is a pane of its own, as on the desktop: tab reaches it after the
// timeline (and skips it with no thread open), the keys move its own cursor, and a reply
// or a correction from it is written in the thread's composer, the room's left as it
// was. Back closes it, and the main timeline's cursor never moved meanwhile.
func TestTheThreadHasACursorOfItsOwn(t *testing.T) {
	ctx := context.Background()
	u := &ui{
		drafts: newDrafts(),
		selves: map[string]bool{"@me": true},
		timeline: timeline{
			msgs: []domain.Message{
				{ID: "$a", Sender: "@x", Body: "a"},
				{ID: "$root", Sender: "@x", Body: "root"},
				{ID: "$r1", Sender: "@me", Body: "mine", ThreadRoot: "$root"},
				{ID: "$b", Sender: "@x", Body: "b"},
				{ID: "$r2", Sender: "@x", Body: "theirs", ThreadRoot: "$root"},
			},
			shown:  []int{0, 1, 3},
			thread: "$root",
			sel:    "$a",
		},
	}
	u.composer.SetText("the room's words")
	u.threadComposer.SetText("the thread's words")
	do := func(path string) {
		t.Helper()
		if !u.do(ctx, C{}, path, 0) {
			t.Fatalf("%s did nothing", path)
		}
	}

	u.pane = paneTimeline
	do("focus_next")
	if u.pane != paneThread || u.timeline.threadSel != "$r2" {
		t.Fatalf("tab from the timeline: pane %v, thread cursor %q; want the thread, on its newest", u.pane, u.timeline.threadSel)
	}
	do("nav.up")
	if u.timeline.threadSel != "$r1" {
		t.Errorf("up in the thread: on %q, want $r1", u.timeline.threadSel)
	}

	do("timeline.edit")
	if u.focus != &u.threadComposer || u.threadAim.editing != "$r1" || u.threadComposer.Text() != "mine" ||
		u.threadAim.editSaved != "the thread's words" {
		t.Errorf("edit from the thread: focus %p (thread's %p), aim %+v, words %q", u.focus, &u.threadComposer, u.threadAim, u.threadComposer.Text())
	}

	u.pane = paneThread
	do("nav.up")
	do("timeline.reply")
	if u.threadAim.replyTo != "$root" || u.threadAim.editing != "" || u.focus != &u.threadComposer {
		t.Errorf("reply from the thread: aim %+v", u.threadAim)
	}
	if u.aim != (aim{}) || u.composer.Text() != "the room's words" || u.timeline.sel != "$a" {
		t.Errorf("the room's composer or cursor moved: aim %+v, words %q, cursor %q", u.aim, u.composer.Text(), u.timeline.sel)
	}

	u.pane = paneThread
	do("focus_next")
	if u.pane != paneComposer {
		t.Errorf("tab from the thread: pane %v, want a composer", u.pane)
	}

	u.pane = paneThread
	do("nav.back")
	if u.timeline.thread != "" || u.timeline.threadSel != "" || u.pane != paneTimeline {
		t.Errorf("back from the thread: thread %q, cursor %q, pane %v", u.timeline.thread, u.timeline.threadSel, u.pane)
	}
	do("focus_next")
	if u.pane != paneComposer {
		t.Errorf("tab with no thread open: pane %v, want past the thread to a composer", u.pane)
	}

	u.pane = paneTimeline
	do("timeline.reply")
	if u.aim.replyTo != "$a" || u.focus != &u.composer {
		t.Errorf("reply from the timeline: aim %+v", u.aim)
	}
}
