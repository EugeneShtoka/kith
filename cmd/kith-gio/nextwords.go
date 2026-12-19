//go:build gio

package main

import (
	"context"
	"image"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// Next words, as the desktop's (complete.ts Assist, compose.ts choose): at a word's end,
// three words in, the draft is asked of the completion model on this machine (ModelTask
// "complete") and the room's own messages say what usually follows (domain.Phrases).
// Two or more are drawn as a numbered row over the composer and [keys.insert] choose_N
// takes one (mid-word, the word being typed finished); the model's first, or the room's
// when it clearly leads, is the ghost. The ⌂ marker by Send names the model answering,
// or says it is not ready or failing.

const (
	modelMinWords = 3 // words a draft needs before the model is asked
	ladderSlots   = 1 // the room's share of the row once the model has answered
	phraseLeast   = 2 // uses a room's next word needs before it ghosts
)

// choosePaths are [keys.insert]'s picks by number.
var choosePaths = []string{"insert.choose_1", "insert.choose_2", "insert.choose_3", "insert.choose_4", "insert.choose_5"}

// modelAsk is one composer's ask of the model: the draft asked about, counted so an
// answer about a draft no longer written is dropped, and what the last answer said.
type modelAsk struct {
	text    string
	gen     int
	answer  *domain.ModelResult // of text; nil while asked
	name    string              // the model that last answered
	refused bool                // the last answer was a refusal (not configured, not ready)
	failure string              // the last ask failed
}

// nextOffer is what completion has on offer at the caret.
type nextOffer struct {
	ghost   string                 // drawn after the caret
	model   bool                   // the ghost is the model's: complete takes its first word, complete_all all of it
	words   []domain.WordCandidate // mid-word: the word being typed, finished
	options []string               // at a word's end: the next words
}

// phraseCache is the open room's next-word index, built again when its messages or who
// is me change.
type phraseCache struct {
	room    domain.RoomID
	n       int
	last    domain.EventID
	selves  int
	built   bool
	phrases domain.Phrases
}

// draftForModel is text when it is worth asking the next word about: the caret at its
// end, enough words, a space last.
func draftForModel(text string, caret int) string {
	if caret != utf8.RuneCountInString(text) || !strings.HasSuffix(text, " ") || len(strings.Fields(text)) < modelMinWords {
		return ""
	}
	return text
}

// sameAsk: two drafts are the same question (trailing blanks aside, so a held space asks once).
func sameAsk(a, b string) bool {
	return strings.TrimRight(a, " \t") == strings.TrimRight(b, " \t")
}

// merge is first then second, case-insensitively once each, at most a row.
func merge(first, second []string) []string {
	out := make([]string, 0, domain.MaxCompletionOptions)
	seen := map[string]bool{}
	for _, option := range slices.Concat(first, second) {
		if len(out) == domain.MaxCompletionOptions {
			break
		}
		if key := strings.ToLower(option); !seen[key] {
			seen[key] = true
			out = append(out, option)
		}
	}
	return out
}

// firstWord is a phrase's first word, with the blank after it.
func firstWord(phrase string) string {
	if i := strings.IndexFunc(phrase, unicode.IsSpace); i > 0 {
		_, size := utf8.DecodeRuneInString(phrase[i:])
		return phrase[:i+size]
	}
	return phrase
}

// followModel asks the model about ed's draft at a word's end, once per draft; quiet
// when nothing is to be asked (the walk or a popup open).
func (u *ui) followModel(ctx context.Context, s *spelling, text string, caret int, replyTo domain.EventID, quiet bool) {
	draft := ""
	if !quiet && u.completeConf.CompleteEnabled() && !u.completeConf.Model.Declined {
		draft = draftForModel(text, caret)
	}
	m := &s.model
	switch {
	case draft == "":
		if m.text != "" {
			m.text, m.answer = "", nil
			m.gen++
		}
	case !sameAsk(draft, m.text):
		m.gen++
		m.text, m.answer = draft, nil
		gen, req := m.gen, domain.ModelRequest{Task: domain.ModelComplete, RoomID: u.current, Draft: draft, ReplyTo: replyTo}
		go u.askModel(ctx, s, gen, req)
	}
}

// askModel files the model's answer about req's draft, while it is still the ask.
func (u *ui) askModel(ctx context.Context, s *spelling, gen int, req domain.ModelRequest) {
	res, err := u.backend.ModelTask(ctx, req)
	u.mu.Lock()
	defer u.mu.Unlock()
	if s.model.gen != gen {
		return
	}
	if err != nil {
		s.model.failure = err.Error() // kept: a wrong model otherwise looks like the feature is off
	} else {
		s.model.answer, s.model.name, s.model.refused, s.model.failure = &res, res.Model, !res.Asked(), ""
	}
	u.w.Invalidate()
}

// marker is what the ⌂ by Send says of s's model: its name while it answers, "not
// ready", "failing", or "".
func (u *ui) marker(s *spelling) string {
	switch {
	case s == nil || u.completeConf.Model.Declined:
		return ""
	case s.model.failure != "":
		return "failing"
	case s.model.refused:
		return "not ready"
	}
	return s.model.name
}

// phrasesOf is the open room's next-word index.
func (u *ui) phrasesOf() domain.Phrases {
	t, c := &u.timeline, &u.phrases
	var last domain.EventID
	if len(t.msgs) > 0 {
		last = t.msgs[len(t.msgs)-1].ID
	}
	if !c.built || c.room != t.room || c.n != len(t.msgs) || c.last != last || c.selves != len(u.selves) {
		*c = phraseCache{
			room: t.room, n: len(t.msgs), last: last, selves: len(u.selves), built: true,
			phrases: domain.PhrasesOf(t.msgs, slices.Collect(maps.Keys(u.selves))),
		}
	}
	return c.phrases
}

// offerAt is what is on offer for text, the caret at caret.
func (u *ui) offerAt(text string, caret int, s *spelling) nextOffer {
	if !u.completeConf.CompleteEnabled() {
		return nextOffer{}
	}
	ghosts := u.completeConf.GhostEnabled()
	if typed := wordBeingTyped([]rune(text), caret); typed != "" {
		if !strings.EqualFold(typed, s.prefix) {
			return nextOffer{}
		}
		o := nextOffer{words: offered(typed, s.words)}
		if ghosts {
			o.ghost = ghost(typed, s.words, u.completeConf.RatioOrDefault())
		}
		return o
	}
	draft := draftForModel(text, caret)
	if draft == "" {
		return nextOffer{}
	}
	var answer *domain.ModelResult
	if sameAsk(draft, s.model.text) {
		answer = s.model.answer
	}
	room := u.phrasesOf()
	var o nextOffer
	if answer == nil {
		o.options = room.NextWords(draft, domain.MaxCompletionOptions-1)
	} else {
		o.options = merge(answer.Options, room.NextWords(draft, ladderSlots))
	}
	switch first, second, ok := domain.PhraseContext(draft); {
	case !ghosts:
	case answer != nil && strings.TrimSpace(answer.Text) != "":
		o.ghost, o.model = strings.TrimSpace(answer.Text), true
	case ok:
		if next, ok := room.Next(first, second, u.completeConf.RatioOrDefault(), phraseLeast); ok {
			o.ghost = next + " "
		}
	}
	return o
}

// takeGhost takes the ghost: the word being typed finished, else the next words (the
// model's first word only unless all).
func (u *ui) takeGhost(ed *widget.Editor, o nextOffer, all bool) {
	if len(o.words) > 0 {
		text := ed.Text() + o.ghost
		ed.SetText(text)
		n := utf8.RuneCountInString(text)
		ed.SetCaret(n, n)
		return
	}
	g := o.ghost
	if o.model && !all {
		g = firstWord(g)
	}
	u.takePhrase(ed, g)
}

// chooseNext takes the n-th (from 0) on offer: the finished words mid-word, the next words
// at a word's end.
func (u *ui) chooseNext(ed *widget.Editor, o nextOffer, n int) {
	runes := []rune(ed.Text())
	caret, _ := ed.Selection()
	if len(o.words) > 0 {
		typed := wordBeingTyped(runes, caret)
		if n < len(o.words) && typed != "" && strings.HasPrefix(o.words[n].Word, typed) {
			u.put(ed, runes, caret-utf8.RuneCountInString(typed), caret, o.words[n].Word+" ")
		}
		return
	}
	if n < len(o.options) {
		u.takePhrase(ed, o.options[n])
	}
}

// takePhrase puts phrase after the draft, and a space unless it ends in punctuation.
func (u *ui) takePhrase(ed *widget.Editor, phrase string) {
	text := ed.Text()
	caret, _ := ed.Selection()
	if phrase == "" || draftForModel(text, caret) == "" {
		return
	}
	if r, _ := utf8.DecodeLastRuneInString(phrase); unicode.IsLetter(r) || unicode.IsNumber(r) {
		phrase += " "
	}
	runes := []rune(text)
	u.put(ed, runes, len(runes), len(runes), phrase)
}

// layoutNextWords is the next words as a numbered row over the composer, two or more;
// a click takes one.
func (u *ui) layoutNextWords(gtx C, ed *widget.Editor, s *spelling, o nextOffer) D {
	if len(o.options) < 2 {
		return D{}
	}
	for i := range o.options {
		if s.optionBtns[i].Clicked(gtx) {
			u.takePhrase(ed, o.options[i])
			gtx.Execute(key.FocusCmd{Tag: ed})
			return D{} // the draft moved on: the next frame offers again
		}
	}
	return layout.Inset{Left: unit.Dp(12), Right: unit.Dp(12), Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
		cells := make([]layout.FlexChild, 0, len(o.options))
		for i, option := range o.options {
			cells = append(cells, layout.Rigid(func(gtx C) D {
				return s.optionBtns[i].Layout(gtx, func(gtx C) D {
					m := op.Record(gtx.Ops)
					dims := layout.Inset{Left: unit.Dp(8), Right: unit.Dp(8), Top: unit.Dp(3), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								n := material.Caption(u.th, strconv.Itoa(i+1)+" ")
								n.Color = u.pal.muted
								return n.Layout(gtx)
							}),
							layout.Rigid(func(gtx C) D {
								l := material.Body1(u.th, option)
								l.MaxLines = 1
								return l.Layout(gtx)
							}))
					})
					call := m.Stop()
					if s.optionBtns[i].Hovered() {
						paint.FillShape(gtx.Ops, u.faint(0x18), clip.UniformRRect(image.Rectangle{Max: dims.Size}, gtx.Dp(6)).Op(gtx.Ops))
					}
					call.Add(gtx.Ops)
					return dims
				})
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cells...)
	})
}
