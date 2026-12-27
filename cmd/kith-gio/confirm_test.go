//go:build gio

package main

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/EugeneShtoka/kith/internal/config"
)

// A question over the composer has Yes and No, for a phone without keys: Yes does it
// and No drops it, each once, and the question goes.
func TestAQuestionIsAnsweredByItsButtons(t *testing.T) {
	u, _, _ := phoneUI(t)
	u.keymap = newKeymap(config.Keys{}, nil)
	var r input.Router
	frame := func() []string {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Constraints{Max: image.Pt(360, 100)}, Source: r.Source()}
		u.layoutStatus(gtx, &u.composer)
		r.Frame(gtx.Ops)
		var labels []string
		for _, n := range r.AppendSemantics(nil) {
			labels = append(labels, n.Desc.Label)
		}
		return labels
	}
	done := 0
	for _, answer := range []string{"Yes", "No"} {
		u.ask("Delete this message for everyone?", func() { done++ })
		if labels := frame(); !slices.Contains(labels, "Yes") || !slices.Contains(labels, "No") {
			t.Fatalf("the question offers %q", labels)
		}
		if answer == "Yes" {
			u.confirm.ok.Click()
		} else {
			u.confirm.no.Click()
		}
		frame()
		if u.confirm != nil {
			t.Errorf("%s left the question open", answer)
		}
	}
	if done != 1 {
		t.Errorf("Yes then No did it %d times, want once", done)
	}
}
