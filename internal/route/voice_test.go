package route

import (
	"context"
	"testing"
	"time"

	"github.com/EugeneShtoka/kith/internal/domain"
)

// voiced is a network with voice messages, keeping each one's length.
type voiced struct {
	*fake
	lengths []time.Duration
}

func (v *voiced) SendVoice(_ context.Context, room domain.RoomID, _ string, length time.Duration, _ string) (domain.EventID, error) {
	v.lengths = append(v.lengths, length)
	return "", v.touch(room)
}

// filing is a network without them, keeping each file's name.
type filing struct {
	*fake
	names []string
}

func (f *filing) SendFile(_ context.Context, room domain.RoomID, _, name, _, _ string) (domain.EventID, error) {
	f.names = append(f.names, name)
	return "", f.touch(room)
}

// A recording goes to its room's network as a voice message where the network has
// them, and as an audio file named as voice notes are where it has not.
func TestARecordingIsAVoiceMessageWhereTheNetworkHasThem(t *testing.T) {
	t.Parallel()
	wa := &voiced{fake: newFake("whatsapp")}
	sl := &filing{fake: newFake("slack")}
	r := routed(newFakeMatrix(), map[domain.Protocol]Adapter{domain.ProtocolWhatsApp: wa, domain.ProtocolSlack: sl})
	if _, err := r.SendVoice(t.Context(), whatsappRoomID, "/rec.ogg", 3*time.Second, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SendVoice(t.Context(), "slack:T1/C1", "/rec.ogg", 3*time.Second, ""); err != nil {
		t.Fatal(err)
	}
	if len(wa.lengths) != 1 || wa.lengths[0] != 3*time.Second {
		t.Errorf("WhatsApp was sent voice messages %v, want one of 3s", wa.lengths)
	}
	if len(sl.names) != 1 || sl.names[0] != domain.VoiceMessage+".ogg" {
		t.Errorf("Slack was sent files %q, want one named %q", sl.names, domain.VoiceMessage+".ogg")
	}
}
