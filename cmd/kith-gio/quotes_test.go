//go:build gio

package main

import (
	"testing"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A message not loaded is asked for once, shown once read, and a loaded copy wins.
func TestAQuoteNotLoadedIsReadOnceAndALoadedCopyWins(t *testing.T) {
	tl := &timeline{msgs: []domain.Message{{ID: "$here", Body: "loaded"}}}
	if m, ok, ask := tl.quote("$here"); !ok || ask || m.Body != "loaded" {
		t.Fatalf("loaded: %q %v %v", m.Body, ok, ask)
	}
	if _, ok, ask := tl.quote("$gone"); ok || !ask {
		t.Fatalf("first want: ok %v ask %v, want a read", ok, ask)
	}
	if _, ok, ask := tl.quote("$gone"); ok || ask {
		t.Fatalf("while read: ok %v ask %v, want neither", ok, ask)
	}
	tl.fetchedQuote(domain.Message{ID: "$gone", Body: "read"})
	if m, ok, ask := tl.quote("$gone"); !ok || ask || m.Body != "read" {
		t.Fatalf("read: %q %v %v", m.Body, ok, ask)
	}
	tl.msgs = append(tl.msgs, domain.Message{ID: "$gone", Body: "edited, loaded"})
	if m, _, _ := tl.quote("$gone"); m.Body != "edited, loaded" {
		t.Fatalf("loaded later: %q, want the loaded copy", m.Body)
	}
}

// An answer for a timeline that did not ask (the room reopened meanwhile) is dropped, so
// the new timeline asks itself.
func TestAQuoteReadForAnEarlierOpeningIsDropped(t *testing.T) {
	tl := &timeline{}
	tl.quote("$other") // this opening asked for another
	tl.fetchedQuote(domain.Message{ID: "$gone", Body: "read"})
	if _, ok, ask := tl.quote("$gone"); ok || !ask {
		t.Fatalf("ok %v ask %v, want the answer dropped and a read asked", ok, ask)
	}
}
