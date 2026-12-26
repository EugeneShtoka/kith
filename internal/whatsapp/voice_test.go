package whatsapp

import (
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// A recording goes as a voice message: Ogg Opus, marked PTT, its length in whole
// seconds (rounded, at least one), and read back as a voice message.
func TestARecordingIsSentAsAVoiceMessage(t *testing.T) {
	for _, tc := range []struct {
		length time.Duration
		want   uint32
	}{{300 * time.Millisecond, 1}, {2400 * time.Millisecond, 2}, {2500 * time.Millisecond, 3}, {61 * time.Second, 61}} {
		m := voiceMessage([]byte("OggS"), tc.length).GetAudioMessage()
		if !m.GetPTT() || m.GetMimetype() != "audio/ogg; codecs=opus" || m.GetSeconds() != tc.want || m.GetFileLength() != 4 {
			t.Errorf("%v: sent as %v", tc.length, m)
		}
	}
	media, _ := attachment(voiceMessage([]byte("OggS"), time.Second))
	if media == nil || media.Name != domain.VoiceMessage {
		t.Errorf("read back as %+v, want a voice message", media)
	}
}
