package clientstore_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/clientstore"
)

// pictured is a message of room !r carrying image ("" none), its bytes naming both,
// so what the store holds of a message says the picture it carries now.
func pictured(event string, at int, image string) clientstore.Message {
	return clientstore.Message{
		Event: event, At: time.UnixMilli(int64(at)), Image: image,
		Message: fmt.Appendf(nil, "%-100s", event+"|"+image),
	}
}

// previewOf is the preview the bridge makes of event's picture image.
func previewOf(event, image string) string { return event + "/" + image }

// previewWorld is a store holding !r in Home, the pictures' previews fetched by the
// test as kith-proxy fetches them.
type previewWorld struct {
	t      *testing.T
	s      *clientstore.Store
	path   string
	key    []byte
	asked  clientstore.Asked // before every op: a page asked then is older than all they write
	change int64
	posts  int
}

func (w *previewWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *previewWorld) stream(msgs ...clientstore.Message) {
	w.t.Helper()
	w.change++
	w.must(w.s.PutStream(w.t.Context(), "!r", msgs, "messages", "e", w.change))
}

// fetch fetches every picture the store lists, a page at a time, trimming to the
// preview bound after each, as kith-proxy's fetcher does; it fails unless the store
// comes to list none.
func (w *previewWorld) fetch() {
	w.t.Helper()
	ctx := w.t.Context()
	for range 20 {
		pics, err := w.s.Pictures(ctx, 2)
		w.must(err)
		if len(pics) == 0 {
			return
		}
		for _, p := range pics {
			w.must(w.s.PutPreview(ctx, p, []byte(previewOf(p.Event, p.Image))))
		}
		w.must(w.s.TrimPreviews(ctx))
	}
	w.t.Fatal("the store never ran out of pictures to preview: it lists what the bound trims")
}

// held is every message the store holds of !r, by event, with the picture it carries.
func (w *previewWorld) held() map[string]string {
	w.t.Helper()
	rows, err := w.s.Timeline(w.t.Context(), "!r", 1000)
	w.must(err)
	out := map[string]string{}
	for _, b := range rows {
		event, image, _ := strings.Cut(strings.TrimSpace(string(b)), "|")
		out[event] = image
	}
	return out
}

// check fails unless every preview the store serves is of a message it holds, made of
// the picture that message carries now, and every picture it lists to fetch is held,
// as carried now, with no preview served. It is the bytes of the previews served.
func (w *previewWorld) check(after string) int64 {
	w.t.Helper()
	ctx := w.t.Context()
	held := w.held()
	var served int64
	for _, event := range []string{"$1", "$2", "$3", "$p1", "$p2", "$p3", "$gone"} {
		data, ok, err := w.s.Preview(ctx, "!r", event)
		w.must(err)
		image, isHeld := held[event]
		switch {
		case !ok:
		case !isHeld:
			w.t.Errorf("after %s: a preview of %s, which the store no longer holds", after, event)
		case string(data) != previewOf(event, image):
			w.t.Errorf("after %s: %s's preview is %q, but it carries %q now", after, event, data, image)
		}
		served += int64(len(data))
	}
	pics, err := w.s.Pictures(ctx, 100)
	w.must(err)
	for _, p := range pics {
		if image, ok := held[p.Event]; !ok || image != p.Image || image == "" {
			w.t.Errorf("after %s: listed %s's picture %q to fetch; the store holds it as %q (held %v)", after, p.Event, p.Image, image, ok)
		}
		if _, ok, _ := w.s.Preview(ctx, p.Room, p.Event); ok {
			w.t.Errorf("after %s: listed %s to fetch, whose preview is served", after, p.Event)
		}
	}
	return served
}

// previewOps is every event the store's previews read, each as the proxy meets it.
var previewOps = []struct {
	name string
	do   func(w *previewWorld)
}{
	{"a new picture", func(w *previewWorld) {
		w.posts++
		w.stream(pictured(fmt.Sprintf("$p%d", w.posts), 5000+w.posts*1000, fmt.Sprintf("P%d", w.posts)))
	}},
	{"a new picture the bridge has no preview of", func(w *previewWorld) {
		w.posts++
		p := clientstore.Picture{Room: "!r", Event: fmt.Sprintf("$p%d", w.posts), Image: "none"}
		w.stream(pictured(p.Event, 5000+w.posts*1000, p.Image))
		w.must(w.s.PutPreview(w.t.Context(), p, nil))
	}},
	{"the fetch", func(w *previewWorld) { w.fetch() }},
	{"an edit replacing $1's picture", func(w *previewWorld) { w.stream(pictured("$1", 1000, "B")) }},
	{"$1 deleted", func(w *previewWorld) {
		m := pictured("$1", 1000, "")
		m.Redacted = true
		w.stream(m)
	}},
	{"a fetch of $1 begun before its edit", func(w *previewWorld) {
		w.must(w.s.PutPreview(w.t.Context(), clientstore.Picture{Room: "!r", Event: "$1", Image: "A"}, []byte(previewOf("$1", "A"))))
	}},
	{"the text bound trimming", func(w *previewWorld) {
		w.must(w.s.SetBound(w.t.Context(), 250))
		w.must(w.s.Trim(w.t.Context()))
	}},
	{"the preview bound trimming", func(w *previewWorld) {
		w.must(w.s.SetPreviewBound(w.t.Context(), 8))
		w.must(w.s.TrimPreviews(w.t.Context()))
		if served := w.check("the preview bound trimming"); served > 8 {
			w.t.Errorf("previews of %d bytes served past a bound of 8", served)
		}
	}},
	{"!r leaving every profile and coming back", func(w *previewWorld) {
		w.must(w.s.SetRooms(w.t.Context(), "Home", nil))
		w.must(w.s.SetRooms(w.t.Context(), "Home", []string{"!r"}))
	}},
	{"a restart", func(w *previewWorld) {
		w.must(w.s.Close())
		s, err := clientstore.Open(w.t.Context(), w.path, w.key)
		w.must(err)
		w.s = s
	}},
	{"a page asked before them all", func(w *previewWorld) {
		w.must(w.s.PutPage(w.t.Context(), "!r", []clientstore.Message{pictured("$1", 1000, "A")}, w.asked, false))
	}},
}

// Caches a derived result: whatever happens to the messages, the bounds and the file
// between any two, in every order three at a time from a store fetched or not, a
// preview served is always the picture its message carries now, the pictures listed to
// fetch are exactly what is held and lacks one, the preview bound holds, the fetch
// comes to rest, and the bytes counted are the bytes held.
func TestAPreviewIsAlwaysOfThePictureCarriedNow(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"none fetched", "all fetched"} {
		for _, a := range previewOps {
			for _, b := range previewOps {
				for _, c := range previewOps {
					name := strings.Join([]string{start, a.name, b.name, c.name}, ", then ")
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						w := &previewWorld{t: t, path: filepath.Join(t.TempDir(), "proxy.db"), key: newKey(t)}
						s, err := clientstore.Open(t.Context(), w.path, w.key)
						w.must(err)
						w.s = s
						t.Cleanup(func() { _ = w.s.Close() })
						ctx := t.Context()
						w.must(s.SetRooms(ctx, "Home", []string{"!r"}))
						w.must(s.SetBound(ctx, 1<<20))
						w.must(s.SetPreviewBound(ctx, 1<<20))
						w.stream(pictured("$1", 1000, "A"), pictured("$2", 2000, "C"), pictured("$3", 3000, ""))
						asked, err := s.Ask(ctx)
						w.must(err)
						w.asked = asked
						if start == "all fetched" {
							w.fetch()
						}
						for _, op := range []string{a.name, b.name, c.name} {
							for _, o := range previewOps {
								if o.name == op {
									o.do(w)
								}
							}
							w.check(op)
						}
						w.fetch()
						served := w.check("the fetch at rest")
						// The bytes counted are the bytes held: a bound of exactly them trims nothing.
						if served > 0 {
							w.must(w.s.SetPreviewBound(ctx, served))
							w.must(w.s.TrimPreviews(ctx))
							if after := w.check("a trim to the bytes held"); after != served {
								t.Errorf("a trim to the %d bytes of previews held left %d: it counts bytes no longer held", served, after)
							}
						}
					})
				}
			}
		}
	}
}
