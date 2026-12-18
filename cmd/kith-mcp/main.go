// Command kith-mcp exposes this account's chat history to an AI assistant over the
// Model Context Protocol, as a client of kithd: no network code, decrypted rooms from
// the daemon's cache, never a key.
//
// Writing: send_message sends only to rooms `[agent.write] send` names; other writable
// rooms get a composer draft. The model cannot choose. A per-room cooldown and a ledger
// (internal/agent; `kith --agent-log`) apply.
//
// Scope: `[agent.read]` is least privilege; `[agent.write]` reads empty as "every
// readable room". send ⊆ write ⊆ read.
//
//	                        [agent.read]             [agent.write]
//	rooms non-empty         those, minus except      only those
//	rooms empty, except set nothing                  every readable room but those
//	both empty              nothing                  every readable room
//	encrypted = false       ...never an encrypted one ...never an encrypted one
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/EugeneShtoka/kith/internal/agent"
	"github.com/EugeneShtoka/kith/internal/buildinfo"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/logging"
	"github.com/EugeneShtoka/kith/internal/phonebook"
	"github.com/EugeneShtoka/kith/internal/setup"
)

func main() {
	showVersion := flag.Bool("version", false, "print version information and exit")
	configPath := flag.String("config", "", "path to config file (default: XDG config dir)")
	logLevel := flag.String("log-level", "", "how much to log to stderr ("+logging.Levels+"); overrides $"+logging.EnvLevel+" and `[log] level`")
	flag.Parse()

	if *showVersion {
		fmt.Println(buildinfo.String("kith-mcp"))
		return
	}
	// stderr, never stdout: stdout is the protocol.
	level := &slog.LevelVar{}
	if parsed, err := logging.Resolve(*logLevel, ""); err == nil {
		level.Set(parsed)
	}
	log := logging.New(os.Stderr, logging.Options{Level: level, NoTime: logging.UnderJournald()})
	slog.SetDefault(log)
	if err := run(log, level, *logLevel, *configPath); err != nil {
		log.Error("kith-mcp stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, level *slog.LevelVar, flagLevel, configPath string) error {
	cfg, storage, backend, err := loadAccount(log, configPath)
	if err != nil {
		return err
	}
	resolved, err := logging.Resolve(flagLevel, cfg.Log.Level)
	if err != nil {
		return fmt.Errorf("log level: %w", err)
	}
	level.Set(resolved)
	cooldown, err := setup.AgentCooldown(cfg.Agent)
	if err != nil {
		return err
	}
	queueLimit, err := setup.AgentQueueLimit(cfg.Agent)
	if err != nil {
		return err
	}
	hours, err := setup.AgentHours(cfg.Agent)
	if err != nil {
		return err
	}
	kithLinks, err := setup.AgentKithLinks(cfg.Agent)
	if err != nil {
		return err
	}
	marked, muted, groups, err := setup.HiddenInputs(cfg)
	if err != nil {
		return err
	}
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return err
	}
	server := &server{
		marked: marked,
		muted:  muted,
		groups: groups,
		// kith-mcp names no profile, so it runs in the first, as kithd answers it.
		excludes:   profiles[0].People,
		cardsDir:   setup.PhonebookDir(cfg),
		places:     setup.PlacesOf(cfg),
		backend:    backend,
		scope:      setup.AgentReadScope(cfg.Agent),
		write:      setup.AgentWriteScope(cfg.Agent),
		send:       cfg.Agent.Write.Send,
		aliases:    setup.Aliases(cfg.Display.Identities),
		cooldown:   cooldown,
		queueLimit: queueLimit,
		hours:      hours,
		kithLinks:  kithLinks,
		files:      storage.AgentFilesDir(),
		book:       phonebookFor(cfg),
		log:        log,
	}
	// Without a ledger the read tools still work; send_message refuses.
	if ledger, openErr := agent.Open(storage.LedgerPath()); openErr == nil {
		server.ledger = ledger
	} else {
		log.Error("no agent ledger; send_message will refuse", "err", openErr)
	}
	// Concurrently, so the handshake does not wait on cache reads.
	go warnAboutScope(log, server.backend, cfg)
	return server.serve(os.Stdin, os.Stdout)
}

// phonebookFor is the phonebook an assistant may read fields from; nil unless
// [agent.read] people allows it.
func phonebookFor(cfg config.Config) *phonebook.Book {
	if !cfg.Agent.Read.People {
		return nil
	}
	return phonebook.New(setup.PhonebookDir(cfg))
}

// warnAboutScope logs which `[agent.write]` entries `[agent.read]` rules out.
func warnAboutScope(log *slog.Logger, places setup.AgentPlaces, cfg config.Config) {
	ctx, cancel := context.WithTimeout(context.Background(), scopeCheckTimeout)
	defer cancel()
	for _, warning := range setup.AgentWarnings(ctx, places, setup.PlacesOf(cfg), cfg.Agent) {
		log.Warn("agent scope: " + warning)
	}
}

// scopeCheckTimeout bounds the startup warning's three cache reads.
const scopeCheckTimeout = 5 * time.Second

// loadAccount loads and validates the config.
func loadAccount(log *slog.Logger, configPath string) (config.Config, domain.Storage, *daemon.Remote, error) {
	path := configPath
	if path == "" {
		resolved, err := config.Path()
		if err != nil {
			return config.Config{}, domain.Storage{}, nil, fmt.Errorf("finding the config: %w", err)
		}
		path = resolved
	}
	b, joined, jerr := setup.JoinedBridge(path)
	if jerr != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("finding the bridge: %w", jerr)
	}
	if joined {
		return loadBridged(path, b)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if warning := config.ModeWarning(path); warning != "" {
		log.Warn(warning)
	}
	if err = setup.Validate(cfg); err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("reading %s: %w", path, err)
	}
	storage, err := setup.StorageFor(cfg, path)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, err
	}
	if rerr := setup.RememberInstance(cfg, path); rerr != nil {
		log.Debug("storage.instance not recorded; it is derived from the config's path", "err", rerr)
	}
	socket, err := daemon.SocketPath(storage)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("finding the daemon's socket: %w", err)
	}
	return cfg, storage, daemon.NewRemote(socket), nil
}

// bridgeWait bounds the wait for a bridge elsewhere to answer at start: an assistant
// starting this server is waiting.
const bridgeWait = 20 * time.Second

// loadBridged is loadAccount for a device that joined the bridge b: this machine's
// storage and device key, and the bridge's config, read through it.
func loadBridged(path string, b config.Bridge) (config.Config, domain.Storage, *daemon.Remote, error) {
	storage, allowFile, err := setup.ClientStorage(path)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, err
	}
	cert, err := keystore.ClientCertificate(storage, allowFile)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
	}
	ctx := context.Background()
	if b, err = daemon.FollowRotation(ctx, cert, config.DevicePath(path), b); err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("following bridge %s's new key: %w", b.Name, err)
	}
	r, err := daemon.AttachBridge(ctx, storage, cert, b, bridgeWait)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
	}
	snap, err := r.GetConfig(ctx)
	if err != nil {
		r.Stop()
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("reading the config of bridge %s: %w", b.Name, err)
	}
	if err := setup.Validate(snap.Config); err != nil {
		r.Stop()
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("the config of bridge %s: %w", b.Name, err)
	}
	return snap.Config, storage, r, nil
}

// reader is the read half of what this server asks the daemon.
type reader interface {
	Rooms(ctx context.Context) ([]domain.Room, error)
	Spaces(ctx context.Context) ([]domain.Space, error)
	CachedUnread(ctx context.Context) ([]domain.Unread, error)
	CachedTimeline(ctx context.Context, roomID domain.RoomID) ([]domain.Message, error)
	SearchMessages(ctx context.Context, req domain.SearchRequest) ([]domain.SearchHit, error)
	SearchSenders(ctx context.Context, rooms domain.RoomSet, limit int) ([]domain.Member, error)
	MentionCandidates(ctx context.Context, roomID domain.RoomID, limit int) ([]domain.Member, error)
	RoomsWith(ctx context.Context, userIDs []string, rooms domain.RoomSet, limit int) ([]domain.Room, error)
	MessagesAround(ctx context.Context, roomID domain.RoomID, event domain.EventID, before, after int) ([]domain.Message, error)
	RoomEncryption(ctx context.Context, roomIDs []domain.RoomID) (map[domain.RoomID]bool, error)
	Selves(ctx context.Context) ([]string, error)
	Accounts(ctx context.Context) ([]domain.Account, error)
	Directory(ctx context.Context) (domain.Directory, error)
	PersonVerdicts(ctx context.Context) ([]domain.PersonVerdict, error)
	TagVerdicts(ctx context.Context) ([]domain.TagVerdict, error)
	LoadImage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error)
}

// writer is everything this binary can change: it adds, and edits the account's own
// messages; nothing here can delete.
type writer interface {
	Send(ctx context.Context, roomID domain.RoomID, draft domain.Draft) (domain.EventID, error)
	SendFile(ctx context.Context, roomID domain.RoomID, path, name, caption, txn string) (domain.EventID, error)
	Schedule(ctx context.Context, msg domain.ScheduledMessage) (string, error)
	ScheduleFile(ctx context.Context, msg domain.ScheduledMessage, path string) (string, error)
	Drafts(ctx context.Context) ([]domain.StoredDraft, error)
	ReplaceDraft(ctx context.Context, draft, over domain.StoredDraft) (bool, error)
}

// daemonCalls is everything this server asks of the daemon, and nothing else.
type daemonCalls interface {
	reader
	writer
}

// server holds the daemon connection and the decisions the model does not make.
type server struct {
	backend daemonCalls
	// scope is `[agent.read]`, always asked as least privilege (see readScope).
	scope domain.ModelScope
	// write is `[agent.write]` rooms/except/encrypted, asked only inside scope.
	write domain.ModelScope
	// selves is every ID that is this person, asked per tool call (accounts may log in
	// meanwhile).
	selves []string
	// aliases are the person's names for people ([[display.identity]]), which link the
	// IDs sharing one to a card; dir is the directory, asked per call. People are named
	// as kithd names them (KnownAs). Assistants get whole names.
	aliases map[string]string
	dir     domain.Directory
	// marked and groups are who the muted tags list and the identity groups, and muted
	// the tags whose person verdicts hide people too; hidden is them over the verdicts
	// and the directory, asked per call, and hiddenErr why they could not be read.
	marked    []string
	muted     []string
	groups    [][]string
	hidden    domain.HiddenPeople
	hiddenErr error
	// excludes is the first profile's people.exclude, and excluded them over the
	// directory and the cards in cardsDir, asked per call: whom kith-mcp hides on top.
	// The cards are read to hide people only; their fields reach the assistant through
	// book alone.
	excludes domain.PeopleFilter
	excluded domain.HiddenPeople
	cardsDir string
	// kithLinks is `[agent] links = "kith"`: each message's link is kith's own, never
	// its network's.
	kithLinks bool
	// webs is each account's web address (Account.Web) by its rooms' owner, kept
	// (knowWebs).
	webs map[domain.RoomOwner]string
	// send is `[agent.write] send`: rooms posted to rather than drafted into.
	send []string
	// cooldown is how long a room rests after a message goes out to it.
	cooldown time.Duration
	// queueLimit is how many messages may wait to go out to one room.
	queueLimit int
	// hours are `[[agent.write.hours]]`: a send outside a room's waits for them to open.
	hours []domain.WorkingHours
	// ledger records every write and answers the cooldown; nil disables writing.
	ledger *agent.Ledger
	// crypto holds rooms known to be encrypted (never reverts); others are asked again on
	// each tool call.
	mu     sync.Mutex
	crypto map[domain.RoomID]bool
	// client is the assistant's name from initialize, recorded as the author.
	client string
	// places are the room names, space order and pins every scope reads a room with;
	// the tags filters moved rooms into are added per call (factsOf).
	places domain.Places
	// files is where get_attachment puts a file that is not an image.
	files string
	// book is the phonebook find_people reads fields from; nil unless [agent.read] people
	// allows it.
	book *phonebook.Book
	// log is stderr.
	log *slog.Logger
}

// callTimeout bounds one tool call against an unresponsive daemon.
const callTimeout = 20 * time.Second

// serve runs the protocol loop: one JSON-RPC object per line in and out.
func (s *server) serve(in io.Reader, out io.Writer) error {
	lines := bufio.NewReaderSize(in, maxLine)
	encoder := json.NewEncoder(out)
	for {
		line, err := readLine(lines)
		if errors.Is(err, errLineTooLong) {
			s.log.Warn("request line too long; skipped", "limit", maxLine)
			continue
		}
		if len(line) == 0 && err != nil {
			return nil //nolint:nilerr // EOF is the normal end of a stdio session
		}
		var req request
		if jsonErr := json.Unmarshal(line, &req); jsonErr != nil {
			// No id to answer to.
			s.log.Warn("unreadable request", "err", jsonErr)
			continue
		}
		resp, answer := s.handle(&req)
		if !answer {
			continue
		}
		if encErr := encoder.Encode(resp); encErr != nil {
			return fmt.Errorf("writing a reply: %w", encErr)
		}
		if err != nil {
			return nil //nolint:nilerr // same EOF, after the reply went out
		}
	}
}

// maxLine bounds one request line; it is the reader's buffer and never grows.
const maxLine = 1 << 20

// errLineTooLong is a request line over maxLine, already skipped.
var errLineTooLong = errors.New("request line longer than the limit")

// readLine reads one line of at most maxLine bytes. A longer one is discarded to its
// newline and reported as errLineTooLong, so it neither grows memory nor ends the
// session.
func readLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		// Copied: ReadSlice's bytes are overwritten by the next read.
		return append([]byte(nil), line...), err
	}
	for errors.Is(err, bufio.ErrBufferFull) {
		_, err = r.ReadSlice('\n')
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // io.EOF must reach the caller as it is
	}
	return nil, errLineTooLong
}
