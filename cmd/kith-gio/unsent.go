//go:build gio

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// unsent is a send that failed, kept in its room until sent again or dismissed, as the
// desktop's: sent again as it was, under its transaction ID, so it goes out once.
type unsent struct {
	room  domain.RoomID
	draft domain.Draft  // a message; for a file its TxnID only
	file  string        // the path of a file sent, "" for a message
	voice time.Duration // a voice note's length: the file is its recording
	err   string
	// busy: sent again, the answer not back yet.
	busy             bool
	again, dismissed widget.Clickable
}

// what is the failed send as its line names it: the message's first line, or the file.
func (s *unsent) what() string {
	if s.voice > 0 {
		return "Voice note"
	}
	if s.file != "" {
		return filepath.Base(s.file)
	}
	first, _, _ := strings.Cut(s.draft.Body, "\n")
	return first
}

// send sends draft into room under a transaction ID of its own; a failure is kept to be
// sent again under the same one.
func (u *ui) send(ctx context.Context, room domain.RoomID, draft domain.Draft) {
	if draft.TxnID == "" {
		draft.TxnID = domain.NewTxnID()
	}
	_, err := u.backend.Send(ctx, room, draft)
	u.failedSend(&unsent{room: room, draft: draft}, err)
}

// sendFile sends the file at path into room under its own name, kept as send does.
func (u *ui) sendFile(ctx context.Context, room domain.RoomID, path string) {
	s := &unsent{room: room, file: path, draft: domain.Draft{TxnID: domain.NewTxnID()}}
	_, err := u.backend.SendFile(ctx, room, path, filepath.Base(path), "", s.draft.TxnID)
	u.failedSend(s, err)
}

// sendVoice sends the recording at path as a voice note length long, and removes it
// once sent; a failure keeps it to be sent again.
// shortcut: a failed note dismissed leaves its recording in the media folder (a desktop's
// runtime dir, the phone's cache), which the system clears; remove it there if they pile up.
func (u *ui) sendVoice(ctx context.Context, room domain.RoomID, path string, length time.Duration) {
	s := &unsent{room: room, file: path, voice: length, draft: domain.Draft{TxnID: domain.NewTxnID()}}
	_, err := u.backend.SendVoice(ctx, room, path, length, s.draft.TxnID)
	if err == nil {
		_ = os.Remove(path)
	}
	u.failedSend(s, err)
}

// failedSend keeps s when err says it was not sent.
func (u *ui) failedSend(s *unsent, err error) {
	if err == nil {
		return
	}
	s.err = err.Error()
	u.mu.Lock()
	u.unsent = append(u.unsent, s)
	u.mu.Unlock()
	u.w.Invalidate()
}

// sendAgain sends s again as it was; it goes once kithd takes it, else says why again.
func (u *ui) sendAgain(ctx context.Context, s *unsent) {
	s.busy = true
	go func() {
		var err error
		switch {
		case s.voice > 0:
			if _, err = u.backend.SendVoice(ctx, s.room, s.file, s.voice, s.draft.TxnID); err == nil {
				_ = os.Remove(s.file)
			}
		case s.file != "":
			_, err = u.backend.SendFile(ctx, s.room, s.file, filepath.Base(s.file), "", s.draft.TxnID)
		default:
			_, err = u.backend.Send(ctx, s.room, s.draft)
		}
		u.mu.Lock()
		s.busy = false
		if err != nil {
			s.err = err.Error()
		} else {
			u.unsent = slices.DeleteFunc(u.unsent, func(x *unsent) bool { return x == s })
		}
		u.mu.Unlock()
		u.w.Invalidate()
	}()
}

// layoutUnsent is the open room's failed sends, each with Send again and Dismiss.
func (u *ui) layoutUnsent(ctx context.Context, gtx C) D {
	var rows []layout.FlexChild
	for _, s := range u.unsent {
		if s.room != u.current {
			continue
		}
		if !s.busy && s.again.Clicked(gtx) {
			u.sendAgain(ctx, s)
		}
		if !s.busy && s.dismissed.Clicked(gtx) {
			u.unsent = slices.DeleteFunc(u.unsent, func(x *unsent) bool { return x == s })
			continue
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: unit.Dp(16), Right: unit.Dp(12), Top: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						l := material.Body2(u.th, "Not sent: "+s.what()+" ("+s.err+")")
						l.Color, l.MaxLines = u.pal.lost, 2
						return l.Layout(gtx)
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &s.again, "Send again", !s.busy, false) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &s.dismissed, "Dismiss", !s.busy, false) }),
				)
			})
		}))
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
}
