//go:build gio

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget/material"
	"golang.org/x/exp/shiny/materialdesign/icons"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A voice note is recorded from Send's menu (Voice note) until Send, which sends it, or
// ✕, which drops it. One shorter than shortest is dropped as a slip.
const shortest = 500 * time.Millisecond

var dropIcon = mustIcon(icons.NavigationClose)

// voiceRec is a voice note being recorded: into path, for room, since at.
type voiceRec struct {
	r    *recorder
	path string
	room domain.RoomID
	at   time.Time
}

// startVoice starts recording; without the microphone allowed it is asked for, and
// nothing records.
func (u *ui) startVoice(ctx context.Context, gtx C) {
	if u.voice != nil || u.current == "" {
		return
	}
	if !u.micAllowed() {
		u.note, u.noteAt = "Allow kith the microphone, then choose Voice note again", gtx.Now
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
	u.voice = &voiceRec{r: r, path: path, room: u.current, at: gtx.Now}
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
				u.say("Too short to send: choose Voice note, speak, then Send")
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

// layoutRecording is the composer's row while recording: how long so far, ✕ to drop
// it and Send to send it.
func (u *ui) layoutRecording(gtx C) D {
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(250 * time.Millisecond)}) // the clock
	secs := int(gtx.Now.Sub(u.voice.at) / time.Second)
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			l := material.Body2(u.th, fmt.Sprintf("● %d:%02d", secs/60, secs%60))
			l.Color = u.pal.mention
			return layout.Inset{Left: unit.Dp(6), Right: unit.Dp(12)}.Layout(gtx, l.Layout)
		}),
		layout.Flexed(1, func(gtx C) D {
			l := material.Body2(u.th, "Recording a voice note")
			l.Color, l.MaxLines = u.pal.muted, 1
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx C) D { return u.footIcon(gtx, &u.voiceDrop, dropIcon, "Drop the voice note", false) }),
		layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
		layout.Rigid(u.layoutSend))
}
