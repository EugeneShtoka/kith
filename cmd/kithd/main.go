// Command kithd is kith's daemon: the sole owner of the networks' sessions (Matrix
// /sync and E2EE crypto store, WhatsApp linked devices) and the cache, served to
// clients over a unix socket. It runs without a terminal so notifications keep
// working, and with nothing logged in so `kith login` can reach it.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/buildinfo"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/db"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/local"
	"github.com/EugeneShtoka/kith/internal/logging"
	"github.com/EugeneShtoka/kith/internal/matrix"
	"github.com/EugeneShtoka/kith/internal/mediaarchive"
	"github.com/EugeneShtoka/kith/internal/mesh"
	"github.com/EugeneShtoka/kith/internal/modelsetup"
	"github.com/EugeneShtoka/kith/internal/preview"
	"github.com/EugeneShtoka/kith/internal/route"
	"github.com/EugeneShtoka/kith/internal/schedule"
	"github.com/EugeneShtoka/kith/internal/session"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// agentScopeTimeout bounds the startup warning's cache reads.
const agentScopeTimeout = 3 * time.Second

func main() {
	if len(os.Args) > 1 {
		if run, ok := subcommands[os.Args[1]]; ok {
			if err := run(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, "kith:", err)
				os.Exit(1)
			}
			return
		}
	}
	showVersion := flag.Bool("version", false, "print version information and exit")
	configPath := flag.String("config", "", "path to config file (default: XDG config dir)")
	logLevel := flag.String("log-level", "", "how much to log ("+logging.Levels+"); overrides $"+logging.EnvLevel+" and `[log] level`")
	verbose := flag.Bool("v", false, "log at debug level (same as --log-level debug)")
	logTarget := flag.String("log-target", "", "where to log when not a systemd unit ("+logging.Targets+"); overrides $"+logging.EnvTarget+" and `[log] target`. A unit always logs to its stderr, which is the journal")
	logFile := flag.String(strings.TrimPrefix(daemon.LogFlag, "--"), "", "log to this `file` (rotated at 1 MB, one old copy kept) when there is no journal, or always with --log-target file; what kith passes when it starts the daemon without systemd")
	flag.Parse()

	if *showVersion {
		fmt.Println(buildinfo.String("kithd"))
		return
	}
	if *verbose && *logLevel == "" {
		*logLevel = "debug"
	}
	// Settled once the config is read; until then the flag or env rules.
	level := &slog.LevelVar{}
	if parsed, err := logging.Resolve(*logLevel, ""); err == nil {
		level.Set(parsed)
	}
	// Read first: `[log] target` says where even its own failure is logged.
	cfg, path, err := loadConfig(*configPath)
	log, closeLog := newLogger(daemonLog{
		flagTarget:    *logTarget,
		configured:    cfg.Log.Target,
		file:          *logFile,
		identifier:    "kithd",
		level:         level,
		underJournald: logging.UnderJournald(),
		journal:       logging.SystemJournal,
	})
	slog.SetDefault(log)
	var storage domain.Storage
	if err == nil {
		storage, err = setup.StorageFor(cfg, path)
	}
	if err == nil {
		err = run(log, level, *logLevel, cfg, configFile{path: path}, storage)
	}
	if err != nil {
		log.Error("kithd stopped", "err", err)
	}
	closeLog()
	if err != nil {
		os.Exit(1)
	}
}

type daemonLog struct {
	flagTarget, configured string // --log-target and `[log] target`
	file                   string // --log-file
	identifier             string // SYSLOG_IDENTIFIER: kithd
	level                  slog.Leveler
	underJournald          bool // stderr is the journal (a systemd unit)
	journal                logging.Journal
}

// newLogger picks the daemon's log. A systemd unit logs to stderr, which journald
// already captures (writing the journal too would double every line). A daemon kith
// started (--log-file) logs to the journal if any, else that file, per `[log] target`.
// In a terminal without --log-file it logs to the terminal unless target is journal.
// Anything that cannot open falls back to stderr, saying so.
func newLogger(d daemonLog) (*slog.Logger, func()) {
	stderr := logging.New(os.Stderr, logging.Options{Level: d.level, NoTime: d.underJournald})
	target, terr := logging.ResolveTarget(d.flagTarget, d.configured)
	if terr != nil {
		stderr.Warn("log target unknown; using auto", "err", terr)
		target = logging.TargetAuto
	}
	if (d.underJournald && target != logging.TargetFile) || (d.file == "" && target != logging.TargetJournal) {
		return stderr, func() {}
	}
	sink, err := logging.Open(logging.Destination{
		Target: target, Identifier: d.identifier, File: d.file, Level: d.level, Journal: &d.journal,
	})
	if err != nil {
		stderr.Warn("cannot open the log; logging to stderr", "target", string(target), "path", d.file, "err", err)
		return stderr, func() {}
	}
	return sink.Logger, func() {
		if cerr := sink.Close(); cerr != nil {
			fmt.Fprintln(os.Stderr, "kithd: close log file:", cerr)
		}
	}
}

// run takes the single-instance lock, resumes stored sessions and serves until
// SIGINT/SIGTERM.
func run(log *slog.Logger, level *slog.LevelVar, flagLevel string, cfg config.Config, file configFile, storage domain.Storage) error {
	if warning := config.ModeWarning(file.path); warning != "" {
		log.Warn(warning)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The first signal starts shutdown; restoring the default lets a second end a stuck one.
	context.AfterFunc(ctx, stop)

	relevel, err := settleLevel(log, level, flagLevel, cfg.Log.Level)
	if err != nil {
		return err
	}

	lock, held, err := daemon.Acquire(storage)
	if err != nil {
		return fmt.Errorf("acquire single-instance lock: %w", err)
	}
	if !held {
		// Another daemon won a spawn race, which is what the caller wanted.
		return nil
	}
	// Set when Serve gave up on live handlers: the stores and the lock are then left for
	// process exit to release. Releasing the lock here would let a respawned daemon open
	// the stores while those handlers still write.
	var handlersLive bool
	defer func() {
		if !handlersLive {
			releaseLock(log, lock)
		}
	}()

	if derr := makeStorageDirs(storage); derr != nil {
		return derr
	}
	uploads, err := daemon.NewUploads(storage.UploadsDir())
	if err != nil {
		return fmt.Errorf("uploads: %w", err)
	}

	cache, err := openCache(ctx, log, lock, storage)
	if err != nil || cache == nil {
		return err // nil: stopped while waiting for the cache
	}
	backend := newServed(ctx, cache, log, cfg, storage)
	// Registered before configure, so what it starts is stopped on every return.
	defer func() {
		if !handlersLive {
			backend.Stop()
			backend.Close(log)
			closeCache(log, cache)
		}
	}()
	// Networks check their own sections, so only once built; nothing has started yet.
	if cerr := backend.checkConfig(ctx, cfg); cerr != nil {
		return cerr
	}
	configure(log, backend, cfg, storage)

	warnAboutAgentScope(ctx, log, backend, cfg)
	warnAboutDanglingTags(log, cfg)

	err = serve(ctx, log, relevel, lock, backend, uploads, cfg, file)
	if handlersLive = errors.Is(err, daemon.ErrHandlersRunning); handlersLive {
		log.Error("leaving the stores open: handlers were still running at exit", "err", err)
	}
	return err
}

// releaseLock gives up the single-instance lock, logging a failure.
func releaseLock(log *slog.Logger, lock *daemon.Lock) {
	if err := lock.Release(); err != nil {
		log.Warn("release single-instance lock failed", "err", err)
	}
}

// closeCache closes the cache (nil: none), logging a failure.
func closeCache(log *slog.Logger, cache *db.Cache) {
	if cache == nil {
		return
	}
	if err := cache.Close(); err != nil {
		log.Warn("close cache failed", "err", err)
	}
}

// settleLevel applies the config's level (the flag and $KITH_LOG_LEVEL still win) and
// returns what a reload calls to apply a changed one.
func settleLevel(log *slog.Logger, level *slog.LevelVar, flagLevel, configured string) (func(string), error) {
	resolved, err := logging.Resolve(flagLevel, configured)
	if err != nil {
		return nil, fmt.Errorf("log level: %w", err)
	}
	level.Set(resolved)
	return func(configured string) {
		if next, lerr := logging.Resolve(flagLevel, configured); lerr != nil {
			log.Warn("reload: log level unchanged", "err", lerr)
		} else {
			level.Set(next)
		}
	}, nil
}

// warnAboutAgentScope logs the `[agent.write]` entries `[agent.read]` rules out. Never fatal.
func warnAboutAgentScope(ctx context.Context, log *slog.Logger, places setup.AgentPlaces, cfg config.Config) {
	ctx, cancel := context.WithTimeout(ctx, agentScopeTimeout)
	defer cancel()
	for _, warning := range setup.AgentWarnings(ctx, places, setup.PlacesOf(cfg), cfg.Agent) {
		log.Warn("agent scope: " + warning)
	}
}

// warnAboutDanglingTags logs each setting naming a tag the config does not have: it
// matches no room. Never fatal.
func warnAboutDanglingTags(log *slog.Logger, cfg config.Config) {
	for _, warning := range setup.DanglingTags(config.Settings{Bridge: cfg}) {
		log.Warn(warning + " (it matches no room)")
	}
}

// served is the daemon's api.Backend: one router for everything reaching a network and
// the local service for cache and engine answers. A method both offered would be
// ambiguous and fail to compile. matrix is the Matrix adapter itself, for kithd-only
// uses (sync callbacks, key backup), built whether or not the config names an account.
type served struct {
	*route.Router
	*local.Service
	matrix *matrix.Adapter
	// schedulePath is this instance's ([storage]); storage is all of it, for the daily
	// backup.
	schedulePath string
	storage      domain.Storage
	// networks is every network built, Matrix among them when there.
	networks []network
	// stores are the networks' own stores, closed with the backend.
	stores []store
	// mesh is the mesh store, which keeps the roster, closed with the backend.
	mesh *meshFile
	// cache is the cache every network writes; it learns how much of each room to keep
	// once the notifications' place index exists (newWorkers).
	cache *db.Cache
	// defaults is each network's default account, for Accounts.
	defaults *accountDefaults
	// people keeps whom each profile hides, from the config and the phonebook.
	people *daemon.ProfilePeople
	// archive keeps a copy of every attachment; nil without a cache.
	archive *mediaarchive.Archive
}

var _ api.Backend = served{}

// newServed builds the networks, the router over them and the service over one cache,
// the service hearing what each network caches.
func newServed(ctx context.Context, cache *db.Cache, log *slog.Logger, cfg config.Config, storage domain.Storage) served {
	networks, mx, stores := openNetworks(ctx, cache, log, cfg, storage)
	adapters := make(map[domain.Protocol]route.Adapter, len(networks))
	for _, n := range networks {
		adapters[n.Network()] = n
	}
	router := route.New(adapters)
	// Every network but Matrix keeps its filters' moves here.
	router.UseVerdicts(cache)
	// Before any network writes: whose reactions a trim keeps.
	cache.UseSelves(router.Me)
	if marked, muted, groups, err := setup.HiddenInputs(cfg); err == nil {
		if err := cache.UseHidden(ctx, marked, muted, groups); err != nil {
			log.Warn("find the hidden people's messages", "err", err)
		}
	}
	people := daemon.NewProfilePeople(cache.UseProfileHidden, log)
	if profiles, err := setup.Profiles(cfg); err == nil {
		if err := people.Use(ctx, profiles, setup.PhonebookDir(cfg)); err != nil {
			log.Warn("find the people each profile hides", "err", err)
		}
	}
	service := local.New(cache, router)
	service.UseLogger(log)
	for _, n := range networks {
		if w, ok := n.(cacheWriter); ok {
			w.OnCached(service.MessageCached, service.RoomChanged)
		}
	}
	defaults := &accountDefaults{}
	defaults.use(cfg)
	var archive *mediaarchive.Archive
	if cache != nil {
		archive = mediaarchive.New(storage.MediaArchiveDir(), cache, router.LoadImage, mediaSealer(log, storage), log)
	}
	return served{
		Router: router, Service: service, matrix: mx, networks: networks, stores: stores,
		schedulePath: storage.SchedulePath(), storage: storage, cache: cache, defaults: defaults,
		people: people, mesh: &meshFile{storage: storage}, archive: archive,
	}
}

// mediaSealer seals the media archive's copies under a key the cache's makes; nil,
// keeping every copy plain, when the keyring does not give it.
func mediaSealer(log *slog.Logger, storage domain.Storage) *mediaarchive.Sealer {
	key, err := cacheKey(storage)
	if err == nil {
		var sealer *mediaarchive.Sealer
		if sealer, err = mediaarchive.NewSealer(key); err == nil {
			return sealer
		}
	}
	log.Warn("archived attachments stay unencrypted: no key", "err", err)
	return nil
}

// LoadImage is an attachment's bytes, from the media archive when it holds them.
func (s served) LoadImage(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error) {
	load := s.Router.LoadImage
	if s.archive != nil {
		load = s.archive.Load
	}
	data, err := load(ctx, roomID, eventID)
	if err != nil {
		return nil, fmt.Errorf("served: %w", err)
	}
	return data, nil
}

// ChatCache is the cache chat imports go into; false without one.
func (s served) ChatCache() (daemon.ChatCache, bool) { return s.cache, s.cache != nil }

// useHidden tells the cache who cfg's muted tags hide, and whom each profile hides.
func (s served) useHidden(ctx context.Context, cfg config.Config) error {
	if s.cache == nil {
		return nil
	}
	marked, muted, groups, err := setup.HiddenInputs(cfg)
	if err != nil {
		return err
	}
	if err = s.cache.UseHidden(ctx, marked, muted, groups); err != nil {
		return fmt.Errorf("find the hidden people's messages: %w", err)
	}
	if s.people == nil {
		return nil
	}
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return fmt.Errorf("read the profiles: %w", err)
	}
	if err := s.people.Use(ctx, profiles, setup.PhonebookDir(cfg)); err != nil {
		return fmt.Errorf("find the people each profile hides: %w", err)
	}
	return nil
}

// Ignore, Unignore and Ignored are Matrix-only (m.ignored_user_list is a Matrix
// account-data event, not a kith-wide concept): they go straight to the Matrix
// adapter rather than through the router. A kithd that configured no Matrix account
// still has the adapter built (newServed always makes one), so a client that calls
// in before login gets Matrix's own "not signed in" style error.
func (s served) Ignore(ctx context.Context, mxid string) error {
	if err := s.matrix.Ignore(ctx, mxid); err != nil {
		return fmt.Errorf("served: %w", err)
	}
	return nil
}

func (s served) Unignore(ctx context.Context, mxid string) error {
	if err := s.matrix.Unignore(ctx, mxid); err != nil {
		return fmt.Errorf("served: %w", err)
	}
	return nil
}

// Ignored reads the mirror rather than the homeserver: the sync keeps it in
// step and a client should not wait on an account-data GET to list what it
// already has. It is every account's list as one, as ignoring applies to all. A
// fresh install (empty cache) answers empty, as it would from the server.
func (s served) Ignored(ctx context.Context) ([]string, error) {
	ids, err := s.cache.MatrixIgnored(ctx)
	if err != nil {
		return nil, fmt.Errorf("served: %w", err)
	}
	return ids, nil
}

// FetchEventSource is Matrix-only (nothing on the other networks exposes a
// comparable raw event): it goes straight to the Matrix adapter rather than
// through the router.
func (s served) FetchEventSource(ctx context.Context, roomID domain.RoomID, eventID domain.EventID) ([]byte, error) {
	src, err := s.matrix.FetchEventSource(ctx, roomID, eventID)
	if err != nil {
		return nil, fmt.Errorf("served: %w", err)
	}
	return src, nil
}

// PublicRooms lists the Matrix public rooms directory. Matrix only; the other
// networks have no equivalent (invite-only, workspace-scoped, phone-contact-
// scoped).
func (s served) PublicRooms(ctx context.Context, on domain.RoomOwner, server, since string) (domain.PublicRoomsPage, error) {
	page, err := s.matrix.PublicRooms(ctx, on, server, since)
	if err != nil {
		return domain.PublicRoomsPage{}, fmt.Errorf("served: %w", err)
	}
	return page, nil
}

// KnockRoom asks to join a knock-only Matrix room; a moderator decides. Matrix
// only (no other adapter has a comparable half-joined state).
func (s served) KnockRoom(ctx context.Context, roomIDOrAlias, reason string, via []string) (domain.RoomID, error) {
	id, err := s.matrix.KnockRoom(ctx, roomIDOrAlias, reason, via)
	if err != nil {
		return "", fmt.Errorf("served: %w", err)
	}
	return id, nil
}

func (s served) loginLeaders() []api.LoginLeader {
	leaders := make([]api.LoginLeader, 0, len(s.networks))
	for _, n := range s.networks {
		leaders = append(leaders, n)
	}
	return leaders
}

// logins runs the networks' logins until ctx ends, logging each, and has languages
// remember each account one set up, by its network's login name.
func (s served) logins(ctx context.Context, log *slog.Logger, languages *daemon.Languages) *daemon.Logins {
	protocols := make(map[string]domain.Protocol, len(s.networks))
	for _, n := range s.networks {
		protocols[n.LoginNetwork().Network] = n.Network()
	}
	logins := daemon.NewLogins(ctx, s.loginLeaders)
	logins.LogTo(log)
	logins.OnAdded(func(network, account string) { languages.Added(protocols[network], account) })
	return logins
}

// Close stops the local engines and closes the networks' stores (after Stop
// disconnected their accounts), logging a failure.
func (s served) Close(log *slog.Logger) {
	s.Service.Close()
	for _, st := range s.stores {
		if err := st.Close(); err != nil {
			log.Warn("close a network's store failed", "network", st.name, "err", err)
		}
	}
	s.mesh.close(log)
}

// configure applies the config to the backend; internal/local reads no config itself.
func configure(log *slog.Logger, backend served, cfg config.Config, storage domain.Storage) {
	backend.UseSpell(local.SpellSettings{
		Enabled:      cfg.Spell.SpellEnabled(),
		Command:      cfg.Spell.EngineOrDefault(),
		Dictionaries: cfg.Spell.Dictionaries,
		FlagRare:     cfg.Spell.FlagRareWords,
		RareRatio:    cfg.Spell.RareRatio,
	})
	backend.UseDataDir(storage.DataDir)
	backend.UseModel(modelSettings(log, cfg, storage.KeyringService))
	backend.UseCompletionModel(modelsetup.CompletionModel(cfg.Complete.Model, storage.DataDir))
	backend.UsePlaces(setup.PlacesOf(cfg))
	backend.UseFaces(setup.FacesOf(cfg.Display.Identities))
}

// modelSettings translates `[assist]` and `[complete.model]` and reads the API key.
func modelSettings(log *slog.Logger, cfg config.Config, keyring string) local.ModelSettings {
	assist, completion := cfg.Assist, cfg.Complete.Model
	key, kerr := session.Secret(keyring, assist.KeyRef)
	if kerr != nil && assist.KeyRef != "" {
		// Not fatal (the endpoint's refusal reaches the composer), but say why here.
		log.Warn("read the language model's API key failed", "key_ref", assist.KeyRef, "err", kerr)
	}
	// Already checked by setup.Validate; fall back to defaults defensively.
	pick, err := setup.CompletionPick(completion)
	if err != nil {
		log.Error("[complete.model] pick is invalid; using the default", "err", err)
		pick, _ = setup.CompletionPick(config.CompleteModel{}) // the zero section always parses
	}
	return local.ModelSettings{
		Endpoint: assist.Endpoint,
		Model:    assist.Model,
		Key:      key,
		Scope: domain.ModelScope{
			Only:      assist.Rooms,
			Except:    assist.Except,
			Encrypted: assist.Encrypted,
		},
		Budget:    assist.BudgetOrDefault(),
		Budgets:   setup.ModelBudgets(assist, completion),
		Pick:      pick,
		Options:   setup.CompletionCount(completion),
		TodoRooms: setup.TodoRooms(assist),
		PerMinute: assist.RateOrDefault(),
		Timeout:   assist.TimeoutOrDefault(),
		Tasks:     modelsetup.ModelTasks(assist),
	}
}

// connectAndSync runs every network. SyncFault drops errors caused by our own shutdown,
// so a clean stop exits 0.
func connectAndSync(ctx context.Context, router *route.Router) error {
	if err := domain.SyncFault(ctx, router.Start(ctx)); err != nil {
		return fmt.Errorf("networks: %w", err)
	}
	return nil
}

// serve runs the workers and the socket, returning only after every worker exited: the
// caller closes the crypto store and cache next.
func serve(
	parent context.Context,
	log *slog.Logger,
	relevel func(configured string),
	lock *daemon.Lock,
	backend served,
	uploads *daemon.Uploads,
	cfg config.Config,
	file configFile,
) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ln, err := lock.Listen(ctx)
	if err != nil {
		return fmt.Errorf("open socket: %w", err)
	}
	defer func() { _ = ln.Close() }() // Serve's shutdown already closed it
	w, err := newWorkers(log, cfg, backend)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	var syncErr error
	// Before Serve answers: a client polling Status must not see a daemon waiting for
	// nothing yet.
	w.standby.UseConfig(ctx, cfg) // before the networks start: nothing a higher bridge holds connects
	w.state.Expect(expected(ctx, log, backend)...)
	w.run(ctx, &wg, log, backend, file)
	wg.Go(func() {
		syncErr = connectAndSync(ctx, backend.Router)
		if syncErr != nil {
			// Clients see this as daemon state; the journal needs it now, not at exit.
			log.Error("sync stopped", "err", syncErr)
		}
		w.state.Failed(syncErr)
	})

	scheduler, cutoff := startScheduler(ctx, log, cfg, backend, backend.schedulePath)
	defer scheduler.Stop()
	logins := backend.logins(ctx, log, w.languages)
	log.Info("serving", "socket", lock.Socket(), "version", buildinfo.String("kithd"))
	reload := reloader(log, file, relevel, cutoff, backend, w.state, w.streams, w.notifications, w.names, w.paired, w.backupWarning, w.standby)
	cfgFile := watchConfig(ctx, log, file, w.paired, w.notifications.ConfigSays, backend.checkConfig, reload)
	err = daemon.Serve(ctx, ln, &daemon.Daemon{
		Backend:       backend,
		Streams:       w.streams,
		Names:         w.names,
		MessageLog:    backend.cache,
		State:         w.state,
		Notifications: w.notifications,
		Scheduler:     scheduler,
		Logins:        logins,
		Languages:     w.languages,
		BackupWarning: w.backupWarning,
		Uploads:       uploads,
		Log:           log,
		Reload:        reload,
		CheckConfig:   backend.checkConfig,
		Config:        cfgFile,
		Paired:        w.paired,
		Version:       buildinfo.Short(),
		Preview:       preview.Scale,
	})
	// Cancel (not backend.Stop) and join: a sync still decrypting needs the store, and
	// when Serve failed the parent ctx is still live.
	cancel()
	wg.Wait()
	return errors.Join(err, syncErr)
}

// watchConfig picks a hand edit to config.toml up without a restart: the watcher runs
// the same reload the RPC does (the edit read into the mesh's shared config first), and
// logs the outcome. It returns the config file, shared with paired's mesh.
func watchConfig(ctx context.Context, log *slog.Logger, file configFile, paired *daemon.Devices, say func(string),
	check daemon.CheckConfig, reload daemon.Reload,
) *daemon.ConfigFile {
	cfg := daemon.NewConfigFile(file.path)
	cfg.Share(paired, say, log)
	settle := func(ctx context.Context) error {
		if _, serr := cfg.Settle(ctx, check, reload, true); serr != nil {
			return fmt.Errorf("settle the config: %w", serr)
		}
		return nil
	}
	if werr := daemon.WatchConfig(ctx, file.path, settle, log); werr != nil {
		log.Warn("config hot reload is off; edits need a restart or `kith config reload`", "err", werr)
	}
	return cfg
}

// deviceIdentity is kithd's TLS certificate, made from its device key (made on first
// use, in the keyring or, with allow_token_file, a 0600 file).
func deviceIdentity(storage domain.Storage, allowFile bool) func() (tls.Certificate, error) {
	return func() (tls.Certificate, error) {
		key, err := keystore.LoadOrCreateDeviceKey(keystore.DeviceStore(storage, "device"), allowFile)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("its device key: %w", err)
		}
		cert, err := devicekey.Certificate(key)
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("its certificate: %w", err)
		}
		return cert, nil
	}
}

// pairedDevices is the roster of devices paired with kithd, listening where cfg says
// from when Serve runs, its key kept through a rotation.
func pairedDevices(backend served, cfg config.Config, log *slog.Logger) *daemon.Devices {
	paired := daemon.NewDevices(backend.storage.DevicesPath(), backend.mesh.open, deviceIdentity(backend.storage, cfg.AllowTokenFile), log)
	paired.Rotates(deviceKeys{storage: backend.storage, allowFile: cfg.AllowTokenFile})
	paired.Listen(cfg.Remote.Listen)
	return paired
}

// deviceKeys keeps kithd's device key through a rotation: the key in "device", the one
// it rotated from, with when, in "device-rotated".
type deviceKeys struct {
	storage   domain.Storage
	allowFile bool
}

func (k deviceKeys) Rotated() (*ecdsa.PrivateKey, time.Time, error) {
	key, at, err := keystore.FindRotatedKey(keystore.DeviceStore(k.storage, "device-rotated"), k.allowFile)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("the key kithd rotated from: %w", err)
	}
	return key, at, nil
}

func (k deviceKeys) Rotate(next *ecdsa.PrivateKey, at time.Time) error {
	current := keystore.DeviceStore(k.storage, "device")
	key, err := keystore.FindDeviceKey(current, k.allowFile)
	if err != nil {
		return fmt.Errorf("its device key: %w", err)
	}
	if key != nil {
		if err := keystore.KeepRotatedKey(keystore.DeviceStore(k.storage, "device-rotated"), k.allowFile, key, at); err != nil {
			return fmt.Errorf("keep the key kithd rotates from: %w", err)
		}
	}
	if err := keystore.KeepDeviceKey(current, k.allowFile, next); err != nil {
		return fmt.Errorf("keep kithd's new device key: %w", err)
	}
	return nil
}

// meshFile is the instance's mesh store, sealed under the cache's key: opened when the
// roster is first read, and again after a failure (a store that does not open keeps
// kithd from listening, as a roster that does not read does), closed at exit.
type meshFile struct {
	storage domain.Storage

	mu    sync.Mutex
	store *mesh.Store
}

func (m *meshFile) open() (daemon.RosterStore, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store != nil {
		return m.store, nil
	}
	key, err := cacheKey(m.storage)
	if err != nil {
		return nil, err
	}
	store, err := mesh.Open(context.Background(), m.storage.MeshPath(), key)
	if err != nil {
		return nil, fmt.Errorf("open the mesh store: %w", err)
	}
	m.store = store
	return store, nil
}

// close closes the store, if it was opened, logging a failure.
func (m *meshFile) close(log *slog.Logger) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store == nil {
		return
	}
	if err := m.store.Close(); err != nil {
		log.Warn("close the mesh store failed", "err", err)
	}
	m.store = nil
}

// reloader re-reads the file the daemon was started with, never a client payload.
func reloader(
	log *slog.Logger,
	file configFile,
	relevel func(string),
	cutoff *atomic.Int64,
	backend served,
	state *daemon.State,
	streams *daemon.Streams,
	notifications *daemon.Notifications,
	names *daemon.Names,
	paired *daemon.Devices,
	backupWarning *daemon.BackupWarning,
	standby *daemon.Standby,
) daemon.Reload {
	// One reload at a time: interleaved ones would mix both files' settings.
	var one sync.Mutex
	return func(ctx context.Context) error {
		one.Lock()
		defer one.Unlock()
		reloaded, lerr := file.read()
		if lerr != nil {
			return fmt.Errorf("load config: %w", lerr)
		}
		// All or nothing: a config kithd would not start with changes nothing.
		if err := backend.checkConfig(ctx, reloaded); err != nil {
			return err
		}
		warnAboutDanglingTags(log, reloaded)
		relevel(reloaded.Log.Level)
		cutoff.Store(int64(reloaded.Schedule.Cutoff()))
		configure(log, backend, reloaded, backend.storage) // as at start: [spell], [assist], …
		backend.defaults.use(reloaded)
		if state.UseConfig(reloaded) { // a removed account's row goes before its runner stops
			streams.AccountsChanged()
		}
		standby.UseConfig(ctx, reloaded) // each network, less the accounts on standby
		paired.Listen(reloaded.Remote.Listen)
		backupWarning.Use(backupFolders(backend.storage, reloaded))
		if err := notifications.Reload(reloaded); err != nil {
			return fmt.Errorf("reload notifications: %w", err)
		}
		names.Use(ctx, reloaded) // clients told if anyone is named differently
		if backend.archive != nil {
			backend.archive.Arrived("", time.Time{}) // copies now to be kept, or sealed
		}
		// Last: everything else is in force even if the cache cannot be read.
		return backend.useHidden(ctx, reloaded)
	}
}

// workers is everything the daemon runs beside the socket, wired into the backend's
// callbacks before anything starts.
type workers struct {
	notifications *daemon.Notifications
	refresher     *daemon.Refresher
	state         *daemon.State
	streams       *daemon.Streams
	names         *daemon.Names
	backups       *daemon.KeyBackup
	// paired listens for paired devices on [remote] listen.
	paired *daemon.Devices
	// languages owes the dictionary offer once a new account's history arrived.
	languages *daemon.Languages
	// backupWarning warns about a scheduled backups folder that does not keep them.
	backupWarning *daemon.BackupWarning
	// standby hands the networks the config without the accounts a higher bridge
	// holds (design-failover.md, step 6).
	standby *daemon.Standby
	// maintenance is held by the cache's vacuum and the daily backup, so they never
	// run at once: the vacuum would put itself off while the backup reads the cache.
	maintenance sync.Mutex
}

// run starts the workers on wg; each runs until ctx ends.
func (w *workers) run(ctx context.Context, wg *sync.WaitGroup, log *slog.Logger, backend served, file configFile) {
	wg.Go(func() { w.streams.Run(ctx, backend) })
	wg.Go(func() { w.notifications.Run(ctx, w.streams) })
	wg.Go(func() { w.names.Run(ctx) })
	wg.Go(func() { w.refresher.Run(ctx) })
	wg.Go(func() { w.backups.Run(ctx) })
	wg.Go(func() { w.languages.Run(ctx) })
	wg.Go(func() { w.standby.Run(ctx) })
	wg.Go(func() { vacuumCache(ctx, log, backend.cache, &w.maintenance) })
	if backend.archive != nil {
		wg.Go(func() { backend.archive.Run(ctx) })
	}
	daily := dailyBackups{log: log, file: file, storage: backend.storage, say: w.notifications.BackupsSay, maintenance: &w.maintenance}
	wg.Go(func() { daily.run(ctx) })
	media := daily
	media.media, media.say = true, w.notifications.MediaSay
	wg.Go(func() { media.run(ctx) })
}

// newWorkers builds the workers and registers their backend callbacks; serve starts them.
func newWorkers(log *slog.Logger, cfg config.Config, backend served) (*workers, error) {
	notifications, err := daemon.NewNotifications(cfg, backend)
	if err != nil {
		return nil, fmt.Errorf("notifications: %w", err)
	}
	notifications.UseLogger(log)
	notifications.UseSelves(backend.Me)
	notifications.UseDirectory(backend.Directory)
	// push_archive hands diffs back to the Router's SetRoomArchived, which forwards
	// to the room's network. A network without an archive (Slack, LinkedIn, Matrix)
	// refuses with ErrNotOnNetwork — the reconciler keeps silent on that error.
	notifications.UseArchiver(backend.SetRoomArchived)
	streams := daemon.NewStreams()
	languages := daemon.NewLanguages(backend.storage.LanguagesPath(), streams.LanguagesOwed, log)
	names := daemon.NewNames(backend, cfg, streams.NamesChanged)
	names.UseLogger(log)
	notifications.UseNames(names)
	if backend.cache != nil {
		useCache(backend, notifications, languages, streams)
		// Before any network writes: clients' message streams read each change, and a
		// write that may name someone differently builds the names again.
		backend.cache.OnChanged(streams.MessagesChanged)
		backend.cache.OnPeopleChange(names.Changed)
		names.UseMemberNames(backend.cache.RoomMemberName)
	}
	refresher := daemon.NewRefresher(backend, notifications.InvalidateScope)
	refresher.UseLogger(log)
	// Readiness is "what the daemon started with has synced", not "socket open": a cold
	// cache looks like no rooms.
	state := heartbeat(log, backend, streams, notifications)
	state.UseConfig(cfg)
	paired := pairedDevices(backend, cfg, log)
	standby := standbyFor(log, backend, state, streams, paired)
	for _, n := range backend.networks {
		n.OnStatus(func(s domain.AccountStatus) {
			backend.ForgetMe() // who you are on it may have changed with it
			notifications.AccountChanged(s, state.Report(daemon.StatusOf(s), time.Now()))
			languages.Status(s)
			streams.AccountsChanged() // attached clients reread the account states
			standby.Changed()
		})
		// A network rewriting its own rooms needs the scope reread and clients told; one whose
		// rooms went stale needs the refresher, which refreshes every network (not for the
		// first kind: its own refresh would retrigger it).
		if r, ok := n.(roomsRewriter); ok {
			r.OnRoomsChanged(func() {
				notifications.InvalidateScope()
				streams.RoomsChanged() // attached clients reread their room list
			})
		}
		if r, ok := n.(roomsStaler); ok {
			r.OnRoomsStale(refresher.Changed)
		}
	}
	m := backend.matrix
	backups := daemon.NewKeyBackup(m, func(level slog.Level, account, line string) {
		log.Log(context.Background(), level, "key backup: "+line, "op", "key backup", "account", account)
	})
	// Logged in after the startup refresh: refresh again with Matrix, and back up what the
	// startup sweep missed.
	m.OnLoggedIn(func() {
		refresher.Changed()
		backups.Soon()
	})
	return &workers{
		notifications: notifications,
		refresher:     refresher,
		state:         state,
		streams:       streams,
		names:         names,
		backups:       backups,
		paired:        paired,
		languages:     languages,
		backupWarning: warnAboutBackups(log, backend.storage, cfg, streams),
		standby:       standby,
	}, nil
}

// standbyFor is kithd's standby (design-failover.md, step 6): it hands each network
// the config without the accounts a bridge of higher priority holds, and hears the
// other bridges' beats through paired's mesh loop.
func standbyFor(log *slog.Logger, backend served, state *daemon.State, streams *daemon.Streams, paired *daemon.Devices) *daemon.Standby {
	standby := daemon.NewStandby(log, state, paired.Self, backend.storage.StandbyPath(), streams.AccountsChanged,
		func(ctx context.Context, network string, cfg config.Config) {
			for _, n := range backend.networks {
				if string(n.Network()) == network {
					n.UseConfig(ctx, cfg)
				}
			}
		},
		func(network, account string) {
			for _, n := range backend.networks {
				if t, ok := n.(interface{ TakeBack(account string) }); ok && string(n.Network()) == network {
					t.TakeBack(account)
				}
			}
		}, backend.Accounts)
	paired.UseStandby(standby)
	return standby
}

// heartbeat is the daemon's State with each network's evidence of being alive wired
// in; a change that held reads sends the beat at once.
func heartbeat(log *slog.Logger, backend served, streams *daemon.Streams, notifications *daemon.Notifications) *daemon.State {
	state := daemon.NewState()
	state.UseLogger(log)
	heard := func(h domain.Heard) {
		if state.Heard(h) {
			streams.AccountsChanged() // the beat goes out at once
		}
	}
	for _, n := range backend.networks {
		if h, ok := n.(hearer); ok {
			h.OnHeard(heard)
		}
	}
	m := backend.matrix
	// A sync means the account is online as of the sync's time, and is the catch-up
	// notifications wait for. It is also Matrix's heartbeat: alive as of it, and caught
	// up, since the first sync after connecting is the catch-up.
	m.OnSynced(func(on domain.RoomOwner, t time.Time) {
		online := m.Online(on)
		state.Report(daemon.StatusOf(online), t)
		heard(domain.Heard{Network: domain.ProtocolMatrix, Account: online.Account, Kind: domain.HeardAlive, At: t})
		heard(domain.Heard{Network: domain.ProtocolMatrix, Account: online.Account, Kind: domain.HeardCaughtUp, At: t})
		notifications.Synced(on, t)
	})
	state.UseKeys(m.KeysReady)
	return state
}

// useCache wires notifications and the cache together, before any network writes:
// retention follows [storage] by room place, and reloads; what is cached unannounced
// is judged by the filters too, and history arriving puts off the owed dictionary offer.
// Clients hear whom a profile hides and the stars changed, for the search they keep.
func useCache(backend served, notifications *daemon.Notifications, languages *daemon.Languages, streams *daemon.Streams) {
	notifications.UseMemberNames(backend.cache.RoomMemberName)
	notifications.UseHidden(backend.cache.Hides)
	// After the first list: nothing is counted yet. Later changes recount the rooms
	// the newly hidden or shown wrote in, and move their direct messages.
	backend.cache.OnHiddenChange(func(ctx context.Context, rooms []domain.RoomID) {
		backend.RecountUnread(ctx, rooms)
		notifications.MoveWithHidden(ctx, rooms)
		streams.HiddenChanged()
	})
	// A profile's own hiding changes only its counts: the rooms are counted again and
	// each profile's stream takes its people out (ProfileUnread). Nothing is moved.
	backend.cache.OnProfileHiddenChange(func(ctx context.Context, rooms []domain.RoomID) {
		backend.RecountUnread(ctx, rooms)
		streams.HiddenChanged()
	})
	backend.cache.OnStarredChange(streams.StarredChanged)
	backend.cache.UseKeep(notifications.MessagesKept)
	backend.cache.OnArrived(func(room domain.RoomID, since time.Time) {
		notifications.Arrived(room, since)
		backend.archive.Arrived(room, since)
		languages.Arrived(room, since)
	})
	backend.archive.Use(notifications.MediaArchived, notifications.MediaEncrypted, notifications.DisappearingArchived, notifications.ArchiveWarnBytes, notifications.MediaSay)
}

// expected is every account the daemon starts with a session, for State.Expect. A
// network whose sessions cannot be read is not waited for.
func expected(ctx context.Context, log *slog.Logger, backend served) []daemon.NetworkStatus {
	var out []daemon.NetworkStatus
	for _, n := range backend.networks {
		accounts, err := n.SavedSessions(ctx)
		if err != nil {
			log.Warn("read which accounts are logged in failed", "network", n.Network(), "err", err)
		}
		for _, account := range accounts {
			out = append(out, daemon.StatusOf(domain.AccountStatus{Network: n.Network(), Account: account, Phase: daemon.PhaseConnecting}))
		}
	}
	return out
}

// configFile is the config kithd serves: its path.
type configFile struct{ path string }

// read re-reads the file, so a reload sees what a start does.
func (f configFile) read() (config.Config, error) {
	cfg, err := config.Load(f.path)
	if err != nil {
		return config.Config{}, fmt.Errorf("load config: %w", err)
	}
	return cfg, nil
}

// loadConfig reads and validates the config to serve, returning its path for reloads.
func loadConfig(configPath string) (config.Config, string, error) {
	path := configPath
	if path == "" {
		resolved, err := config.Path()
		if err != nil {
			return config.Config{}, "", fmt.Errorf("resolve config path: %w", err)
		}
		path = resolved
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, "", fmt.Errorf("load config: %w", err)
	}
	if err := setup.Validate(cfg); err != nil {
		return config.Config{}, "", err
	}
	return cfg, path, nil
}

// makeStorageDirs creates the instance's directories, private to this user: stores
// create files, not their directories. The runtime one holds the lock.
func makeStorageDirs(storage domain.Storage) error {
	for _, dir := range []string{storage.DataDir, storage.StateDir, storage.CacheDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return nil
}

// openCache opens the instance's cache, encrypted under its key in the keyring. There
// is no daemon without it: every network writes into it and every client reads from
// it. While the keyring is locked (a boot with no prompter) or its key does not open
// the cache, kithd waits (waitForCache) rather than exit or start an empty cache. A
// nil cache with no error is a daemon stopped while it waited.
func openCache(ctx context.Context, log *slog.Logger, lock *daemon.Lock, storage domain.Storage) (*db.Cache, error) {
	cache, err := tryCache(ctx, storage)
	if locked := (*cacheLocked)(nil); errors.As(err, &locked) {
		cache, err = waitForCache(ctx, log, lock, storage, locked)
	}
	if err != nil || cache == nil {
		return nil, err
	}
	cache.UseLogger(log)
	if asideErr := cache.AsideFailed(); asideErr != nil {
		log.Warn("the previous cache could not be kept", "err", asideErr)
	}
	return cache, nil
}

// cacheLocked is a cache the keyring does not let kithd open yet; why says what to do.
type cacheLocked struct {
	why string
	err error
}

func (e *cacheLocked) Error() string {
	if e.err == nil {
		return e.why
	}
	return e.why + " (" + e.err.Error() + ")"
}
func (e *cacheLocked) Unwrap() error { return e.err }

// cacheKey is the key storage's cache is encrypted under, in its keyring, made on
// first use.
func cacheKey(storage domain.Storage) ([]byte, error) {
	key, err := session.LoadOrCreateStoreKey(storage.KeyringService, storage.Instance, "cache")
	if err != nil {
		return nil, fmt.Errorf("the cache's key: %w", err)
	}
	return key, nil
}

// tryCache opens the cache under its key in the keyring. A keyring that cannot be
// read, or a key that does not open the cache, is cacheLocked.
func tryCache(ctx context.Context, storage domain.Storage) (*db.Cache, error) {
	// Only read whether the keyring is locked: reading the key asks it to unlock, and a
	// prompt with no display costs gnome-keyring a file descriptor every try, until it
	// stops answering (keystore.Locked).
	if locked, lerr := keystore.Locked(); lerr == nil && locked {
		return nil, &cacheLocked{why: "the cache is locked: unlock the keyring"}
	}
	key, err := cacheKey(storage)
	switch {
	case errors.Is(err, session.ErrKeyringNotAnswering):
		return nil, &cacheLocked{why: "the cache is locked: the keyring is not answering; unlock it", err: err}
	case err != nil:
		return nil, &cacheLocked{why: "the cache is locked: unlock the keyring", err: err}
	}
	cache, err := db.Open(ctx, storage.CachePath(), key)
	switch {
	case errors.Is(err, db.ErrWrongKey):
		return nil, &cacheLocked{
			why: "the keyring's key does not open the cache: restore the cache's key in the keyring, or move " +
				storage.CachePath() + " aside to start an empty one",
			err: err,
		}
	case err != nil:
		// A unit retries every few seconds, so fixing the cause is enough.
		return nil, fmt.Errorf("open the cache %s (free disk space or fix its permissions): %w", storage.CachePath(), err)
	}
	return cache, nil
}

// How long kithd waits between tries at a cache it cannot open yet: cacheRetry at
// first, growing to cacheRetryMax.
const (
	cacheRetry    = 2 * time.Second
	cacheRetryMax = 30 * time.Second
)

// waitForCache tries the cache until it opens, answering on the socket meanwhile as a
// daemon not ready, saying why (daemon.ServeWaiting), so unlocking the keyring is all
// it takes. Nothing else starts until it opens. Stopped while waiting, it returns nil.
func waitForCache(ctx context.Context, log *slog.Logger, lock *daemon.Lock, storage domain.Storage, locked *cacheLocked) (*db.Cache, error) {
	ln, err := lock.Listen(ctx)
	if err != nil {
		return nil, fmt.Errorf("open socket: %w", err)
	}
	var why atomic.Pointer[string]
	say := func(l *cacheLocked) {
		s := l.Error()
		why.Store(&s)
	}
	say(locked)
	waitCtx, stopWaiting := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() { served <- daemon.ServeWaiting(waitCtx, ln, func() string { return *why.Load() }) }()
	defer func() {
		stopWaiting()
		if serr := <-served; serr != nil {
			log.Warn("answering while waiting for the cache stopped", "err", serr)
		}
	}()
	log.Error("waiting for the cache", "err", locked)
	for delay := cacheRetry; ; delay = min(2*delay, cacheRetryMax) {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-time.After(delay):
		}
		cache, err := tryCache(ctx, storage)
		var still *cacheLocked
		if !errors.As(err, &still) {
			if err == nil {
				log.Info("the cache is open")
			}
			return cache, err
		}
		if still.Error() != *why.Load() {
			log.Error("waiting for the cache", "err", still)
		}
		say(still)
	}
}

// startScheduler starts the send-later queue before Serve, so overdue messages go out
// without a client. The returned atomic holds the overdue cutoff for reloads.
func startScheduler(ctx context.Context, log *slog.Logger, cfg config.Config, sender daemon.Sender, queuePath string) (*daemon.Scheduler, *atomic.Int64) {
	cutoff := &atomic.Int64{}
	cutoff.Store(int64(cfg.Schedule.Cutoff()))

	scheduler := daemon.NewScheduler(
		schedule.New(queuePath), sender,
		func() time.Duration { return time.Duration(cutoff.Load()) },
		func(level slog.Level, line string) {
			log.Log(context.Background(), level, "scheduler: "+line, "op", "scheduled send")
		},
	)
	scheduler.Start(ctx)
	return scheduler, cutoff
}
