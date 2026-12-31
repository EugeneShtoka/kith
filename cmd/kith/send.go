package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/setup"
)

const sendUsage = `usage: kith send [--config path] [--id id] --room room ["text"] (without text, it is read from stdin)`

// sendTimeout bounds finding the room and sending, once kithd answers.
const sendTimeout = 60 * time.Second

// exitNotAuthorized is the exit status of a send [send] does not allow; 2 is a bad flag.
const exitNotAuthorized = 3

// errNotAuthorized is a room outside [send] rooms.
var errNotAuthorized = errors.New("not authorized")

// sendBackend is what `kith send` asks of the daemon.
type sendBackend interface {
	UseProfile(name string)
	Rooms(ctx context.Context) ([]domain.Room, error)
	Spaces(ctx context.Context) ([]domain.Space, error)
	TagVerdicts(ctx context.Context) ([]domain.TagVerdict, error)
	Send(ctx context.Context, roomID domain.RoomID, draft domain.Draft) (domain.EventID, error)
}

// runSend is `kith send`: one message from a script, to a room [send] rooms lists.
func runSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file (default: XDG config dir)")
	room := fs.String("room", "", "the `room` to send to: its ID, or its whole name as kith shows it")
	id := fs.String("id", "", "an `id` for this message: sent again to the same room with the same id, it goes out once")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse send flags: %w", err)
	}
	if strings.TrimSpace(*room) == "" || fs.NArg() > 1 {
		return errors.New(sendUsage)
	}
	idGiven := false
	fs.Visit(func(f *flag.Flag) { idGiven = idGiven || f.Name == "id" })
	if idGiven && *id == "" {
		return errors.New("--id is empty, so a repeated send could not be told from a new one")
	}
	text, err := textToSend(fs.Args(), os.Stdin)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	at, err := reachForLogin(ctx, *configPath)
	if err != nil {
		return err
	}
	if at.backend == nil {
		return errors.New("nothing was sent: kith is not set up yet")
	}
	defer at.backend.Stop()
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return sendFromScript(ctx, at.backend, at.cfg, sendIDs{at.storage.SendIDsPath()}, *room, *id, text, os.Stderr)
}

// textToSend is the message: the argument, else stdin without its last line breaks.
func textToSend(args []string, stdin io.Reader) (string, error) {
	var text string
	if len(args) > 0 {
		text = args[0]
	} else {
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return "", fmt.Errorf("read the text from stdin: %w", err)
		}
		text = strings.TrimRight(string(raw), "\r\n")
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("there is no text to send")
	}
	return text, nil
}

// sendFromScript sends text to the room want names, if [send] rooms lists it, once per id
// (empty: every time). Notes go to out.
func sendFromScript(ctx context.Context, b sendBackend, cfg config.Config, ids sendIDs, want, id, text string, out io.Writer) error {
	facts, err := roomToSend(ctx, b, cfg, want)
	if err != nil {
		return err
	}
	if !domain.AllowSend(cfg.Send.Rooms, facts) {
		return fmt.Errorf("%w: %s is not in [send] rooms", errNotAuthorized, want)
	}
	room := domain.RoomID(facts.ID)
	send := func(txn string) error {
		if _, serr := b.Send(ctx, room, domain.Draft{Body: text, TxnID: txn}); serr != nil {
			return fmt.Errorf("send to %s: %w", want, serr)
		}
		return nil
	}
	if id == "" {
		return send(domain.NewTxnID())
	}
	again, err := ids.once(ctx, room, id, send)
	if errors.Is(err, errNotRecorded) {
		// It went out: failing would have the script send it again.
		_, _ = fmt.Fprintln(out, "kith:", err)
		return nil
	}
	if again {
		_, _ = fmt.Fprintf(out, "kith: already sent to %s with --id %s; not sent again\n", want, id)
	}
	return err
}

// roomToSend is the one room want names, by ID or by the whole name kith shows, among
// every profile's rooms.
func roomToSend(ctx context.Context, b sendBackend, cfg config.Config, want string) (domain.RoomFacts, error) {
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return domain.RoomFacts{}, err
	}
	want = strings.TrimSpace(want)
	places := setup.PlacesOf(cfg)
	named := map[string]domain.RoomFacts{} // by ID: profiles may share a room
	for _, p := range profiles {
		b.UseProfile(p.Name)
		rooms, err := roomsFacts(ctx, b, places)
		if err != nil {
			return domain.RoomFacts{}, err
		}
		for i := range rooms {
			if rooms[i].ID == want {
				return rooms[i], nil
			}
			if strings.EqualFold(strings.TrimSpace(rooms[i].Name), want) {
				named[rooms[i].ID] = rooms[i]
			}
		}
	}
	ids := slices.Sorted(maps.Keys(named))
	switch len(ids) {
	case 0:
		return domain.RoomFacts{}, fmt.Errorf("no room is called %q or has that ID; --room takes the whole name kith shows, or the ID", want)
	case 1:
		return named[ids[0]], nil
	}
	return domain.RoomFacts{}, fmt.Errorf("%d rooms are called %q; say which by ID: %s", len(ids), want, strings.Join(ids, ", "))
}

// roomsFacts is the profile's rooms as [send] rooms reads them. Without the spaces or
// tags it fails rather than judge a room by what is left: a bridged room would pass for a
// Matrix one.
func roomsFacts(ctx context.Context, b sendBackend, places domain.Places) ([]domain.RoomFacts, error) {
	rooms, err := b.Rooms(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the rooms: %w", err)
	}
	spaces, err := b.Spaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the spaces rooms are in: %w", err)
	}
	verdicts, err := b.TagVerdicts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the tags rooms are in: %w", err)
	}
	places.Caught = map[domain.RoomID][]string{}
	for _, v := range verdicts {
		if v.In() {
			places.Caught[v.Room] = append(places.Caught[v.Room], v.Tag)
		}
	}
	facts := make([]domain.RoomFacts, len(rooms))
	for i := range rooms {
		facts[i] = places.Facts(rooms[i], domain.HoldersOf(rooms[i].ID, spaces))
	}
	return facts, nil
}
