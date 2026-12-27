//go:build gio

package main

import (
	"testing"
	"time"
)

// The banner says what the desktop's does, most pressing first: kithd waiting, the
// streams stopped, kithd lost, still connecting, answers from the store, then accounts
// served by other bridges; nothing once all is well.
func TestBannerSaysTheLinksState(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		name string
		link kithdLink
		want string
		kind bannerKind
	}{
		{"connecting", kithdLink{}, "Connecting to kithd…", bannerNote},
		{"connecting to a bridge", kithdLink{bridge: "elitedesk"}, "Connecting to kithd on bridge elitedesk…", bannerNote},
		{"well", kithdLink{read: true}, "", bannerNote},
		{"detached", kithdLink{read: true, detached: true}, "kithd is not reachable. Trying again.", bannerLost},
		{"a read failed", kithdLink{read: true, lost: "connection refused"}, "kithd is not reachable (connection refused). Trying again.", bannerLost},
		{"lost before any read", kithdLink{bridge: "elitedesk", lost: "timeout"}, "kithd on bridge elitedesk is not reachable (timeout). Trying again.", bannerLost},
		{"ended", kithdLink{read: true, detached: true, ended: true}, "Stopped following kithd: restart the window.", bannerLost},
		{"waiting outranks lost", kithdLink{waiting: "the cache is locked", detached: true, ended: true}, "kithd is waiting: the cache is locked", bannerWaiting},
		{"held today", kithdLink{read: true, held: now.Add(-time.Hour)}, "Offline: showing what this device held at 13:00.", bannerWaiting},
		{"held another day", kithdLink{read: true, held: time.Date(2026, 12, 17, 9, 5, 0, 0, time.Local)}, "Offline: showing what this device held at Dec 17, 09:05.", bannerWaiting},
		{"held last year", kithdLink{read: true, held: time.Date(2025, 12, 31, 23, 0, 0, 0, time.Local)}, "Offline: showing what this device held at Dec 31 2025, 23:00.", bannerWaiting},
		{"lost outranks held", kithdLink{read: true, detached: true, held: now}, "kithd is not reachable. Trying again.", bannerLost},
		{"served by the joined bridge", kithdLink{bridge: "elitedesk", read: true, via: []string{"elitedesk"}}, "", bannerNote},
		{"served by another bridge", kithdLink{bridge: "elitedesk", read: true, via: []string{"laptop"}}, "Accounts served via bridge laptop.", bannerNote},
		{"served by two", kithdLink{bridge: "elitedesk", read: true, via: []string{"elitedesk", "laptop"}}, "Accounts served via bridge elitedesk, laptop.", bannerNote},
		{"held outranks failed over", kithdLink{bridge: "elitedesk", read: true, held: now, via: []string{"laptop"}}, "Offline: showing what this device held at 14:00.", bannerWaiting},
	} {
		got, kind := tc.link.line(now)
		if got != tc.want || kind != tc.kind {
			t.Errorf("%s: %q (%d), want %q (%d)", tc.name, got, kind, tc.want, tc.kind)
		}
	}
}

// Within linkGrace of start the window is still connecting, whatever the store or a
// first failed read says; once it has passed, offline and lost show. Waiting and ended
// are said at once.
func TestBannerSaysConnectingUntilTheGraceHasPassed(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 27, 9, 0, 0, 0, time.Local)
	early, late := start.Add(linkGrace-time.Millisecond), start.Add(linkGrace)
	for _, tc := range []struct {
		name string
		link kithdLink
		at   time.Time
		want string
	}{
		{"held early", kithdLink{start: start, read: true, held: start}, early, "Connecting to kithd…"},
		{"held late", kithdLink{start: start, read: true, held: start}, late, "Offline: showing what this device held at 09:00."},
		{"detached early", kithdLink{start: start, read: true, detached: true}, early, "Connecting to kithd…"},
		{"lost early", kithdLink{start: start, bridge: "elitedesk", lost: "timeout"}, early, "Connecting to kithd on bridge elitedesk…"},
		{"lost late", kithdLink{start: start, lost: "timeout"}, late, "kithd is not reachable (timeout). Trying again."},
		{"well early", kithdLink{start: start, read: true}, early, ""},
		{"ended early", kithdLink{start: start, read: true, ended: true}, early, "Stopped following kithd: restart the window."},
		{"waiting early", kithdLink{start: start, waiting: "the cache is locked"}, early, "kithd is waiting: the cache is locked"},
	} {
		if got, _ := tc.link.line(tc.at); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
