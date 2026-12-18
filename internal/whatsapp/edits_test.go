package whatsapp

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types/events"
	"go.mau.fi/whatsmeow/util/gcmutil"
	"go.mau.fi/whatsmeow/util/hkdfutil"
	"google.golang.org/protobuf/proto"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// danaChanges is Dana's edit, deletion or reaction.
func danaChanges(id string, m *waE2E.Message) *events.Message {
	e := danaWrites(id, "")
	e.Message = m
	e.Info.Timestamp = time.Now().Add(time.Second)
	return e
}

func key(id string) *waCommon.MessageKey { return &waCommon.MessageKey{ID: new(id)} }

// An edit folds onto its message; earlier versions are kept only under
// [display.deleted] keep.
func TestAnEditFoldsOntoItsMessage(t *testing.T) {
	t.Parallel()
	for _, keep := range []bool{false, true} {
		ctx := context.Background()
		account := Account{Name: "home", Digits: ownDigits}
		a, cache, store := offline(t, account)
		a.keepDeletedIf(keep)
		client := linkedClient(t, store, ownDigits)
		a.onMessage(ctx, account, client, danaWrites("3EB0E", "the plna"))
		a.onMessage(ctx, account, client, danaChanges("3EB0E2", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key("3EB0E"),
			EditedMessage: &waE2E.Message{Conversation: new("the plan")},
		}}))
		msgs, _ := cache.Messages(ctx, danaChat, 10)
		if len(msgs) != 1 || msgs[0].Body != "the plan" || !msgs[0].Edited {
			t.Fatalf("keep=%v: messages = %+v, want the one, edited", keep, msgs)
		}
		versions, _, _ := a.MessageHistory(ctx, danaChat, "whatsapp:"+ownDigits+"/3EB0E")
		if keep && len(versions) < 2 {
			t.Errorf("keep=true: versions = %+v, want the original kept", versions)
		}
	}
}

// danaEditsSecretly is Dana's edit of her message id as WhatsApp's apps send it now:
// payload encrypted with the message's secret, which the client already keeps.
func danaEditsSecretly(t *testing.T, client *whatsmeow.Client, editID, id string, payload *waE2E.Message) *events.Message {
	t.Helper()
	ctx := context.Background()
	secret := make([]byte, 32)
	secret[0] = 7
	if err := client.Store.MsgSecrets.PutMessageSecret(ctx, lid(danaLID), lid(danaLID), id, secret); err != nil {
		t.Fatal(err)
	}
	plain, err := proto.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	dana := lid(danaLID).String()
	encKey := hkdfutil.SHA256(secret, nil, []byte(id+dana+dana+string(whatsmeow.EncSecretMessageEdit)), 32)
	iv := make([]byte, 12)
	sealed, err := gcmutil.Encrypt(encKey, iv, plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	return danaChanges(editID, &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{
		TargetMessageKey: &waCommon.MessageKey{RemoteJID: new(dana), ID: new(id)},
		EncPayload:       sealed, EncIV: iv,
		SecretEncType: waE2E.SecretEncryptedMessage_MESSAGE_EDIT.Enum(),
	}})
}

// An edit sent encrypted with its message's secret folds onto that message, whether
// it decrypts to an edit or to the new text alone.
func TestASecretEditFoldsOntoItsMessage(t *testing.T) {
	t.Parallel()
	payloads := map[string]*waE2E.Message{
		"an edit": {EditedMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key("3EB0E"),
			EditedMessage: &waE2E.Message{Conversation: new("the plan")},
		}}}},
		"the new text": {Conversation: new("the plan")},
	}
	for name, payload := range payloads {
		ctx := context.Background()
		account := Account{Name: "home", Digits: ownDigits}
		a, cache, store := offline(t, account)
		client := linkedClient(t, store, ownDigits)
		a.onMessage(ctx, account, client, danaWrites("3EB0E", "the plna"))
		a.onMessage(ctx, account, client, danaEditsSecretly(t, client, "3EB0E2", "3EB0E", payload))
		msgs, _ := cache.Messages(ctx, danaChat, 10)
		if len(msgs) != 1 || msgs[0].Body != "the plan" || !msgs[0].Edited {
			t.Errorf("%s: messages = %+v, want the one, edited", name, msgs)
		}
	}
}

// A deletion drops the text (kept under [display.deleted] keep) and records who deleted it.
func TestADeletionAsYouAskedItKept(t *testing.T) {
	t.Parallel()
	for _, keep := range []bool{false, true} {
		ctx := context.Background()
		account := Account{Name: "home", Digits: ownDigits}
		a, cache, store := offline(t, account)
		a.keepDeletedIf(keep)
		client := linkedClient(t, store, ownDigits)
		a.onMessage(ctx, account, client, danaWrites("3EB0D", "oops"))
		<-a.Messages()
		a.onMessage(ctx, account, client, danaChanges("3EB0D2", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key("3EB0D"),
		}}))
		msgs, _ := cache.Messages(ctx, danaChat, 10)
		if len(msgs) != 1 || !msgs[0].Redacted || (msgs[0].Body == "oops") != keep {
			t.Errorf("keep=%v: cached %+v", keep, msgs)
		}
		gone := <-a.Messages()
		if !gone.Redacted || gone.RedactedBy != "whatsapp:"+danaPhone+"@s.whatsapp.net" || (gone.Body == "oops") != keep {
			t.Errorf("keep=%v: streamed %+v", keep, gone)
		}
	}
}

// One reaction per person per message: a new one replaces, an empty one removes; each
// change streams a removal and an add.
func TestAReactionReplacesTheLast(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	account := Account{Name: "home", Digits: ownDigits}
	a, cache, store := offline(t, account)
	client := linkedClient(t, store, ownDigits)
	react := func(id, emoji string) {
		a.onMessage(ctx, account, client, danaChanges(id, &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key: key("3EB0T"), Text: new(emoji),
		}}))
	}
	updates := func() (out []domain.ReactionUpdate) {
		for {
			select {
			case u := <-a.Reactions():
				out = append(out, u)
			default:
				return out
			}
		}
	}
	react("3EB0R1", "👍")
	if got, _ := cache.Reactions(ctx, danaChat); len(got) != 1 || got[0].Key != "👍" || got[0].Target != "whatsapp:"+ownDigits+"/3EB0T" {
		t.Fatalf("reactions = %+v", got)
	}
	if u := updates(); len(u) != 1 || u[0].Removed {
		t.Errorf("streamed %+v", u)
	}
	react("3EB0R2", "❤️")
	if got, _ := cache.Reactions(ctx, danaChat); len(got) != 1 || got[0].Key != "❤️" {
		t.Errorf("after replacing, reactions = %+v, want only the new one", got)
	}
	if u := updates(); len(u) != 2 || !u[0].Removed || u[0].Reaction.Key != "👍" || u[1].Reaction.Key != "❤️" {
		t.Errorf("a replacement streamed %+v", u)
	}
	react("3EB0R3", "")
	if got, _ := cache.Reactions(ctx, danaChat); len(got) != 0 {
		t.Errorf("after taking it back, reactions = %+v", got)
	}
}

// Changing a message needs a connection; an uncached message cannot be fetched.
func TestChangesNeedAConnection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, cache, _ := offline(t, Account{Name: "home", Digits: ownDigits})
	msg := domain.EventID("whatsapp:" + ownDigits + "/3EB0X")
	for name, err := range map[string]error{
		"Redact":       a.Redact(ctx, danaChat, msg, ""),
		"SendReaction": a.SendReaction(ctx, danaChat, msg, "👍"),
		"edit":         func() error { _, err := a.Send(ctx, danaChat, domain.Draft{Body: "x", Edits: msg}); return err }(),
	} {
		if !errors.Is(err, api.ErrNetworkOff) {
			t.Errorf("%s with nothing connected = %v", name, err)
		}
	}
	if _, err := a.FetchEvent(ctx, danaChat, msg); !errors.Is(err, api.ErrNoSuchMessage) {
		t.Errorf("fetching what was never cached = %v", err)
	}
	if err := cache.SaveMessages(ctx, danaChat, []domain.Message{{ID: msg, RoomID: danaChat, Body: "here"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := a.FetchEvent(ctx, danaChat, msg); err != nil || got.Body != "here" {
		t.Errorf("fetching a cached message = (%+v, %v)", got, err)
	}
}
