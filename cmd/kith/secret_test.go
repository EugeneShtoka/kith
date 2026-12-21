package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// A secret is read from a raw terminal: typed keys up to Enter, and a paste whole, its
// line breaks and length kept (a "Copy as cURL" of Google's cookies is several lines
// and over 4095 bytes).
func TestASecretPromptTakesTypedKeysAndWholePastes(t *testing.T) {
	long := strings.Repeat("x", 6000)
	paste := func(s string) string { return "\x1b[200~" + s + "\x1b[201~" }
	for _, c := range []struct {
		name, keys, want string
	}{
		{"typed", "hunter2\r", "hunter2"},
		{"typed, Backspace", "abx\x7fc\r", "abc"},
		{"typed, Backspace over a two-byte letter", "pä\x7f\r", "p"},
		{"typed, Ctrl-U starts over", "wrong\x15right\r", "right"},
		{"typed, an arrow key is ignored", "a\x1b[Db\r", "ab"},
		{"empty", "\r", ""},
		{"pasted, then Enter", paste("SID=1; OSID=2") + "\r", "SID=1; OSID=2"},
		{"pasted over 4095 bytes", paste(long) + "\r", long},
		{
			"pasted cURL, its line breaks kept and not taken for Enter",
			paste("curl 'https://messages.google.com/web/' \\\r  -b 'SID=1' \\\r\n  -H 'dnt: 1'\r") + "\r",
			"curl 'https://messages.google.com/web/' \\\n  -b 'SID=1' \\\n  -H 'dnt: 1'",
		},
		{"typed around a paste", "a" + paste("b") + "c\r", "abc"},
	} {
		got, err := readHidden(strings.NewReader(c.keys))
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestASecretPromptEndsOnCtrlCAndCtrlD(t *testing.T) {
	if _, err := readHidden(strings.NewReader("abc\x03")); !errors.Is(err, errCanceled) {
		t.Errorf("Ctrl-C: got %v, want errCanceled", err)
	}
	if _, err := readHidden(strings.NewReader("\x04")); !errors.Is(err, io.EOF) {
		t.Errorf("Ctrl-D on an empty answer: got %v, want io.EOF", err)
	}
	if got, err := readHidden(strings.NewReader("ab\x04c\r")); err != nil || got != "abc" {
		t.Errorf("Ctrl-D after typing: got %q, %v; want it ignored", got, err)
	}
	if _, err := readHidden(strings.NewReader("no Enter")); !errors.Is(err, io.EOF) {
		t.Errorf("input ending before Enter: got %v, want io.EOF", err)
	}
}
