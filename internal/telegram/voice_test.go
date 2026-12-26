package telegram

import (
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

// A recording goes as a voice message: an Ogg document marked voice, its length in
// whole seconds (rounded, at least one).
func TestARecordingIsSentAsAVoiceMessage(t *testing.T) {
	for _, tc := range []struct {
		length time.Duration
		want   int
	}{{300 * time.Millisecond, 1}, {2500 * time.Millisecond, 3}, {61 * time.Second, 61}} {
		doc, ok := voiceMedia(&tg.InputFile{}, tc.length).(*tg.InputMediaUploadedDocument)
		if !ok || doc.MimeType != "audio/ogg" || len(doc.Attributes) != 1 {
			t.Fatalf("%v: sent as %+v", tc.length, doc)
		}
		audio, ok := doc.Attributes[0].(*tg.DocumentAttributeAudio)
		if !ok || !audio.Voice || audio.Duration != tc.want {
			t.Errorf("%v: attribute %+v", tc.length, doc.Attributes[0])
		}
	}
}
