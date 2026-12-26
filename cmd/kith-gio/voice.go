//go:build gio

package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A voice note is recorded while the mic, in Send's place while the composer is empty,
// is held: released, it is sent; slid cancelSlide to the left first, it is dropped. One
// shorter than shortest is dropped as a tap.
const (
	cancelSlide = 80 // dp
	shortest    = 500 * time.Millisecond
)

var micIcon = mustIcon(icons.AVMic)

// voiceRec is a voice note being recorded: into path, for room, since at, the finger
// down at from; away once it has slid far enough to cancel.
type voiceRec struct {
	r    *recorder
	path string
	room domain.RoomID
	at   time.Time
	from f32.Point
	away bool
}

// wantsMic is whether the main composer shows the mic in Send's place: while it is
// empty (not editing), or recording.
func (u *ui) wantsMic() bool {
	return u.voice != nil || strings.TrimSpace(u.composer.Text()) == "" && u.aim.editing == ""
}

// micEvents takes the mic's presses: down starts a recording, sliding left marks it to
// cancel, up sends or drops it.
func (u *ui) micEvents(ctx context.Context, gtx C) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &u.mic, Kinds: pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel})
		if !ok {
			return
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			if e.Source != pointer.Mouse || e.Buttons == pointer.ButtonPrimary {
				u.startVoice(ctx, gtx, e.Position)
			}
		case pointer.Drag:
			if v := u.voice; v != nil {
				v.away = e.Position.X < v.from.X-float32(gtx.Dp(cancelSlide))
			}
		case pointer.Release:
			u.endVoice(ctx, gtx.Now, u.voice != nil && !u.voice.away)
		case pointer.Cancel:
			u.endVoice(ctx, gtx.Now, false)
		case pointer.Move, pointer.Enter, pointer.Leave, pointer.Scroll: // not asked for
		}
	}
}

// startVoice starts recording, the finger down at from; without the microphone allowed
// it is asked for, and nothing records.
func (u *ui) startVoice(ctx context.Context, gtx C, from f32.Point) {
	if u.voice != nil || u.current == "" {
		return
	}
	if !u.micAllowed() {
		u.note, u.noteAt = "Allow kith the microphone, then hold the mic again", gtx.Now
		return
	}
	dir, err := mediaDir()
	if err != nil {
		u.note, u.noteAt = "No recording: "+err.Error(), gtx.Now
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("voice-%d.ogg", gtx.Now.UnixNano()))
	r, err := startRecording(ctx, path)
	if err != nil {
		u.note, u.noteAt = "No recording: "+err.Error(), gtx.Now
		return
	}
	u.voice = &voiceRec{r: r, path: path, room: u.current, at: gtx.Now, from: from}
}

// endVoice ends the recording at now, sending it when send and it is long enough,
// else dropping it.
func (u *ui) endVoice(ctx context.Context, now time.Time, send bool) {
	v := u.voice
	if v == nil {
		return
	}
	u.voice = nil
	length := now.Sub(v.at)
	go func() {
		if !send || length < shortest {
			v.r.cancel()
			if send {
				u.say("Hold the mic to record a voice note, and let go to send it")
			}
			return
		}
		if err := v.r.stop(); err != nil {
			_ = os.Remove(v.path)
			u.say("Voice note not recorded: " + err.Error())
			return
		}
		u.sendVoice(ctx, v.room, v.path, length)
	}()
}

// layoutRecording is the composer's row while recording: how long so far, and how to
// cancel, beside the mic.
func (u *ui) layoutRecording(gtx C) D {
	v := u.voice
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(250 * time.Millisecond)}) // the clock
	secs := int(gtx.Now.Sub(v.at) / time.Second)
	words, color := "‹ slide left to cancel", u.pal.muted
	if v.away {
		words, color = "Let go to cancel", u.pal.mention
	}
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			l := material.Body2(u.th, fmt.Sprintf("● %d:%02d", secs/60, secs%60))
			l.Color = u.pal.mention
			return layout.Inset{Left: unit.Dp(6), Right: unit.Dp(12)}.Layout(gtx, l.Layout)
		}),
		layout.Flexed(1, func(gtx C) D {
			l := material.Body2(u.th, words)
			l.Color, l.MaxLines = color, 1
			return l.Layout(gtx)
		}),
		layout.Rigid(u.layoutMic))
}

// layoutMic is the mic, in Send's place: the accent's circle, the mention's while
// recording.
func (u *ui) layoutMic(gtx C) D {
	size, pad := gtx.Dp(30), gtx.Dp(6)
	bg := u.pal.accent
	if u.voice != nil {
		bg = u.pal.mention
	}
	r := image.Rectangle{Max: image.Pt(size, size)}
	paint.FillShape(gtx.Ops, bg, clip.Ellipse(r).Op(gtx.Ops))
	at := op.Offset(image.Pt(pad, pad)).Push(gtx.Ops)
	icon := gtx
	icon.Constraints = layout.Exact(image.Pt(size-2*pad, size-2*pad))
	micIcon.Layout(icon, u.pal.focusText)
	at.Pop()
	area := clip.Ellipse(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &u.mic)
	pointer.CursorPointer.Add(gtx.Ops)
	semantic.LabelOp("Voice note").Add(gtx.Ops)
	area.Pop()
	return D{Size: r.Max}
}
