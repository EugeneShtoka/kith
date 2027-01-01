// Command kith is a terminal chat client for Matrix, WhatsApp, Telegram and Slack.
//
// It holds no session and runs no sync: the kithd daemon does, over a unix socket (see
// ARCHITECTURE.md). There is no in-process fallback, since two processes sharing a
// device's olm/megolm state corrupt it.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/EugeneShtoka/kith/internal/api"
	"github.com/EugeneShtoka/kith/internal/buildinfo"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/logging"
	"github.com/EugeneShtoka/kith/internal/setup"
	"github.com/EugeneShtoka/kith/internal/tui"
)

// readyTimeout covers a login and a first /sync against a possibly slow homeserver.
const readyTimeout = 60 * time.Second

// subcommands are `kith <name> …`, each with its own flags.
var subcommands = map[string]func([]string) error{
	"login":    runLogin,
	"import":   runImport,
	"export":   runExport,
	"backup":   runBackup,
	"restore":  runRestore,
	"ignore":   runIgnore,
	"unignore": runUnignore,
	"ignored":  runIgnored,
	"devices":  runDevices,
	"sessions": runSessions,
	"pair":     runPair,
	"join":     runJoin,
	"mesh":     runMesh,
	"status":   runStatus,
	"mailbox":  runMailbox,
	"config":   runConfig,
	"send":     runSend,
}

func firstArg() string {
	if len(os.Args) > 1 {
		return os.Args[1]
	}
	return ""
}

func main() {
	if run, ok := subcommands[firstArg()]; ok {
		exitOn(run(os.Args[2:]))
		return
	}

	showVersion := flag.Bool("version", false, "print version information and exit")
	configPath := flag.String("config", "", "path to config file (default: XDG config dir)")
	clearCache := flag.Bool("clear-cache", false, "ask the daemon to empty the local cache and re-fetch from the server")
	restoreKeys := flag.Bool("restore-keys", false, "restore room keys from the server backup (prompts for the recovery key/passphrase) before starting")
	bootstrapKeys := flag.Bool("bootstrap-keys", false, "set this account up for room-key backup (prompts for the account password), print the recovery key and exit")
	exportKeys := flag.String("export-keys", "", "write this device's room keys to `file`, encrypted with a passphrase, and exit")
	importKeys := flag.String("import-keys", "", "add the room keys in `file` (a Matrix key export) before starting")
	printConfig, printDevice := flag.Bool("print-config", false, "print the fully-documented default configuration and exit"),
		flag.Bool("print-device-config", false, "print the fully-documented default device settings (device.toml) and exit")
	addDict := flag.String("add-dictionary", "", "install a spelling dictionary by `tag` (\"list\" to see them) and exit")
	addFreq := flag.String("add-frequencies", "", "install word counts for a language by dictionary `tag` (\"list\" to see them) and exit; what `[spell] flag_rare_words` reads")
	addModelTag := flag.String("add-model", "", "install the local completion model by `tag` (\"list\" to see them) and exit; what `[complete.model]` reads")
	setModelKeyRef := flag.String("set-model-key", "", "store the language model's API key in the OS keyring under `ref` (what `[assist] key_ref` names) and exit; an empty answer removes it")
	agentLog := flag.Bool("agent-log", false, "print what an assistant has written on your behalf through kith-mcp — sent, queued, left as a draft, or refused — and exit")
	open := flag.String("open", "", "hand a matrix: or matrix.to, tg:, whatsapp:, sgnl: or kith: `uri` to the running client — starting a terminal for it if none is running — and exit. A kith: link names a room by kith's ID, kith:<room>[?event=<event>], each escaped. This is what the desktop's link handlers call")
	logLevel, logTarget := flag.String("log-level", "", "how much to log ("+logging.Levels+"); overrides $"+logging.EnvLevel+" and `[log] level`"),
		flag.String("log-target", "", "where to log ("+logging.Targets+"): the journal, $XDG_STATE_HOME/kith/"+logging.FileName+", or the journal when there is one; overrides $"+logging.EnvTarget+" and `[log] target`")
	follow := flag.String("follow", "", "start the client and go to this matrix `uri` once it knows where it is. Used by --open when it has to start a terminal")
	profile := flag.String("profile", "", "run in this `[[profile]]`: its rooms, unread and search (default: the config's first)")
	flag.Parse()

	// Local one-shot operations run before anything needs a session: a machine with no
	// dictionaries is one still being set up.
	switch {
	case *showVersion:
		fmt.Println(buildinfo.String("kith"))
	case *printConfig, *printDevice:
		fmt.Print(annotated(*printDevice))
	case *addDict != "":
		exitOn(addDictionary(sharedStorage(*configPath).DataDir, *addDict))
	case *addFreq != "":
		exitOn(addFrequencies(sharedStorage(*configPath).DataDir, *addFreq))
	case *addModelTag != "":
		exitOn(addModel(sharedStorage(*configPath).DataDir, *addModelTag))
	case *setModelKeyRef != "":
		exitOn(setModelKey(sharedStorage(*configPath).KeyringService, *setModelKeyRef))
	case *agentLog:
		exitOn(showAgentLog(*configPath))
	case *open != "":
		exitOn(runOpen(*configPath, *open))
	default:
		exitOn(run(*configPath, startup{
			follow:        *follow,
			profile:       *profile,
			logLevel:      *logLevel,
			logTarget:     *logTarget,
			clearCache:    *clearCache,
			restoreKeys:   *restoreKeys,
			bootstrapKeys: *bootstrapKeys,
			exportKeys:    *exportKeys,
			importKeys:    *importKeys,
		}))
	}
}

// annotated is the documented default config, or the device file's.
func annotated(device bool) string {
	if device {
		return config.AnnotatedDevice()
	}
	return config.Annotated()
}

// startup is the one-off work flags ask for around the session.
type startup struct {
	follow        string // a matrix URI to open first
	profile       string // the [[profile]] to run in; empty is the first
	logLevel      string // --log-level; empty defers to $KITH_LOG_LEVEL and the config
	logTarget     string // --log-target; empty defers to $KITH_LOG_TARGET and the config
	clearCache    bool
	restoreKeys   bool
	bootstrapKeys bool
	// Client-side paths: the daemon runs under ProtectHome=read-only.
	exportKeys string
	importKeys string
}

// attached is a config's attached daemon: the config, this device's settings, its
// storage and the client.
type attached struct {
	path    string // the config file kithd reads; "" for a bridge elsewhere
	cfg     config.Config
	device  string // the device file
	dev     config.Device
	storage domain.Storage
	launch  daemon.Launch // how its daemon is started and restarted
	backend *daemon.Remote
	note    string

	// remote is a bridge elsewhere, dialed over TLS, and revision its config's, read
	// through it.
	remote   bool
	revision string
}

// attach loads the config and this device's settings and attaches to (or starts) the
// daemon whatever is logged in; logged-out networks show in the daemon's status.
// backend is nil when a first-run default config was just written.
func attach(ctx context.Context, configPath string, timeout time.Duration) (attached, error) {
	if at, joined, err := viaBridge(ctx, configPath, timeout); joined || err != nil {
		return at, err
	}
	path, cfg, ready, err := loadConfig(configPath)
	if err != nil || !ready {
		return attached{cfg: cfg}, err
	}
	device, dev, err := loadDevice(path)
	if err != nil {
		return attached{cfg: cfg}, err
	}
	storage, err := storageFor(cfg, path)
	if err != nil {
		return attached{cfg: cfg}, err
	}
	if dev.Display.Media.CacheDir == "" {
		dev.Display.Media.CacheDir = storage.MediaDir() // [storage] cache_dir
	}
	at, err := reach(ctx, path, cfg, storage, timeout)
	at.device, at.dev = device, dev
	return at, err
}

// loadDevice reads this device's settings beside the config at path, writing the
// documented default on its first run, and checks them.
func loadDevice(path string) (string, config.Device, error) {
	device := config.DevicePath(path)
	if _, err := config.WriteDeviceDefaultIfMissing(device); err != nil {
		return "", config.Device{}, fmt.Errorf("write default device settings: %w", err)
	}
	dev, err := config.LoadDevice(device)
	if err != nil {
		return "", config.Device{}, fmt.Errorf("load device settings: %w", err)
	}
	if err := setup.ValidateDevice(dev); err != nil {
		return "", config.Device{}, fmt.Errorf("load device settings %s: %w", device, err)
	}
	return device, dev, nil
}

// storageFor is where the config keeps its files, recording its instance in the config
// when it names none. An unwritable (system-managed) config is left alone; its instance
// derives from its path.
func storageFor(cfg config.Config, path string) (domain.Storage, error) {
	storage, err := setup.StorageFor(cfg, path)
	if err != nil {
		return domain.Storage{}, err
	}
	if rerr := setup.RememberInstance(cfg, path); rerr != nil &&
		!errors.Is(rerr, fs.ErrPermission) && !errors.Is(rerr, syscall.EROFS) {
		fmt.Fprintln(os.Stderr, "kith:", rerr, "(the instance is derived from the file's path meanwhile)")
	}
	return storage, nil
}

// loggedOutNotice names the logged-out accounts and how to log them in; "" when none.
func loggedOutNotice(rows []daemon.NetworkStatus) string {
	var out []string
	for i := range rows {
		row := &rows[i]
		if row.Phase == daemon.PhaseLoggedOut && !row.Standby { // standby: let go on purpose
			out = append(out, fmt.Sprintf("%s %s is logged out: %s", row.Network, row.Account, row.Detail))
		}
	}
	return strings.Join(out, " · ")
}

// reach attaches to (or starts) the daemon for a loaded config, logged in or not, as
// the login commands need.
func reach(ctx context.Context, path string, cfg config.Config, storage domain.Storage, timeout time.Duration) (attached, error) {
	// The packaged units serve only the default config in the default directories; any
	// other gets its own unit.
	launch := daemon.Launch{ConfigPath: path, OwnConfig: !isDefaultConfig(path) || !inDefaultDirs(storage)}
	if err := askBridgeKey(storage, cfg.AllowTokenFile, false, terminalAsk(), os.Stderr); err != nil {
		return attached{cfg: cfg, storage: storage}, fmt.Errorf("kithd's device key: %w", err)
	}
	backend, note, err := daemon.Ensure(ctx, storage, launch, timeout)
	if err != nil {
		return attached{cfg: cfg, storage: storage}, fmt.Errorf("attach to kithd: %w", err)
	}
	// kith-notify shows kithd's notifications here; one already running keeps them.
	if nerr := daemon.StartNotifier(ctx, storage, launch); nerr != nil {
		note = strings.TrimSpace(note + "\nDesktop notifications are off: kith-notify did not start: " + nerr.Error())
	}
	return attached{path: path, cfg: cfg, storage: storage, launch: launch, backend: backend, note: note}, nil
}

// reachForLogin loads the config and reaches its daemon; backend is nil when a
// first-run default config was just written.
func reachForLogin(ctx context.Context, configPath string) (attached, error) {
	if at, joined, err := viaBridge(ctx, configPath, readyTimeout); joined || err != nil {
		return at, err
	}
	return reachHere(ctx, configPath)
}

// reachHere attaches to this machine's own kithd, as reachForLogin does once no bridge
// is joined: what `kith join --bridge` asks, whatever bridge this machine dials as a
// client.
func reachHere(ctx context.Context, configPath string) (attached, error) {
	path, cfg, ready, err := loadConfig(configPath)
	if err != nil || !ready {
		return attached{cfg: cfg}, err
	}
	storage, err := storageFor(cfg, path)
	if err != nil {
		return attached{cfg: cfg}, err
	}
	return reach(ctx, path, cfg, storage, readyTimeout)
}

// isDefaultConfig reports whether path is kith's default config, the one the systemd
// units start kithd with.
func isDefaultConfig(path string) bool {
	def, err := config.Path()
	if err != nil {
		return false
	}
	a, aerr := filepath.Abs(path)
	b, berr := filepath.Abs(def)
	return aerr == nil && berr == nil && a == b
}

// inDefaultDirs reports whether storage uses the default directories, the only ones the
// packaged units let the daemon write.
func inDefaultDirs(storage domain.Storage) bool {
	def, err := setup.StorageDirs(config.Config{})
	return err == nil && storage.DataDir == def.DataDir && storage.StateDir == def.StateDir &&
		storage.CacheDir == def.CacheDir && storage.RuntimeDir == def.RuntimeDir
}

// sharedStorage is where the config's shared files go (dictionaries, models, API keys),
// read writing nothing; the defaults without a config.
func sharedStorage(configPath string) domain.Storage {
	cfg := config.Config{}
	path := configPath
	if path == "" {
		path, _ = config.Path()
	}
	if loaded, err := config.Load(path); err == nil {
		cfg = loaded
	}
	storage, err := setup.StorageDirs(cfg)
	if err != nil {
		storage, _ = setup.StorageDirs(config.Config{})
	}
	return storage
}

// runKeyJobs runs the key flags before the interface opens, reporting whether the run
// ends. Bootstrap and export end it: the TUI would scroll away a once-printed recovery
// key, and an export needs nothing more.
func runKeyJobs(ctx context.Context, backend *daemon.Remote, matrix config.Matrix, jobs startup) (bool, error) {
	if !jobs.bootstrapKeys && !jobs.restoreKeys && jobs.exportKeys == "" && jobs.importKeys == "" {
		return false, nil
	}
	acc, err := matrixAccount(ctx, backend)
	if err != nil {
		return true, err
	}
	// Prompts name the account by its Matrix ID, as the homeserver knows it.
	on, user := acc.On, acc.Name
	if i := slices.IndexFunc(matrix.Accounts, func(a config.MatrixAccount) bool { return a.Name == acc.Name }); i >= 0 {
		user = matrix.Accounts[i].User
	}
	if jobs.bootstrapKeys {
		return true, bootstrapKeyBackup(ctx, backend, on, user)
	}
	if jobs.restoreKeys {
		if err := restoreKeyBackup(ctx, backend, on, user); err != nil {
			return true, err
		}
	}
	if jobs.exportKeys != "" {
		return true, exportRoomKeys(ctx, backend, on, user, jobs.exportKeys)
	}
	if jobs.importKeys != "" {
		if err := importRoomKeys(ctx, backend, on, jobs.importKeys); err != nil {
			return true, err
		}
	}
	return false, nil
}

// matrixAccount is the Matrix account the key jobs act on, by the rule calls naming no
// account follow (domain.PickAccount); where it would ask, the jobs refuse instead.
func matrixAccount(ctx context.Context, backend api.Accounts) (domain.Account, error) {
	accounts, err := backend.Accounts(ctx)
	if err != nil {
		return domain.Account{}, fmt.Errorf("list the accounts: %w", err)
	}
	picked, ask := domain.PickAccount(accounts, domain.ProtocolMatrix, nil)
	switch {
	case picked.On != "":
		return picked, nil
	case len(ask) == 0:
		return domain.Account{}, errors.New("no Matrix account is logged in")
	}
	names := make([]string, 0, len(ask))
	for _, a := range ask {
		names = append(names, a.Name)
	}
	return domain.Account{}, fmt.Errorf("several Matrix accounts are logged in (%s) and none is the default", strings.Join(names, ", "))
}

func run(configPath string, jobs startup) error {
	// SIGTERM and SIGHUP (terminal closing) act like an interrupt, so drafts are written on
	// the way out and a playing voice note stops.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	at, err := attachOrWait(ctx, configPath)
	if err != nil || at.backend == nil {
		return err
	}
	path, cfg, backend := at.path, at.cfg, at.backend
	defer backend.Stop()
	if at.note != "" {
		fmt.Fprintln(os.Stderr, "kith:", at.note)
	}
	profile, serr := chooseProfile(ctx, backend, cfg, jobs, at.dev.ProfileInUse)
	if serr != nil {
		return serr
	}

	if jobs.clearCache {
		if cerr := backend.ClearCache(ctx); cerr != nil {
			return fmt.Errorf("clear cache: %w", cerr)
		}
	}
	if done, kerr := runKeyJobs(ctx, backend, cfg.Matrix, jobs); done || kerr != nil {
		return kerr
	}
	log, closeLog, err := openLog(jobs, cfg.Log, at.storage)
	if err != nil {
		return err
	}
	defer closeLog()
	log.Info("kith started", "version", buildinfo.String("kith"))
	notice := ""
	if rows, nerr := backend.Networks(ctx); nerr == nil {
		notice = loggedOutNotice(rows)
		if len(rows) == 0 {
			notice = "no account yet — :login sets one up"
		}
	} else {
		log.Warn("read which networks are logged in failed", "err", nerr)
	}
	if err := tui.Run(ctx, tui.RunOptions{
		Backend: backend, Notifications: backend, Schedules: backend,
		Config: cfg, ConfigPath: path, ConfigRevision: at.revision, Device: at.dev, DevicePath: at.device,
		Log: log, Follow: jobs.follow, Notice: notice,
		RestartDaemon: at.restarter(),
		Secrets:       commandSecrets{service: at.storage.KeyringService},
		Profiles:      backend, Profile: profile, Presence: backend,
	}); err != nil {
		log.Error("kith stopped", "err", err)
		return fmt.Errorf("run tui: %w", err)
	}
	return nil
}

// chooseProfile names the profile this window runs in ("" the first), warning about
// the assistant's scope: --profile for this run, else the one the device remembers
// (profile_in_use) while the config still has it.
func chooseProfile(ctx context.Context, backend *daemon.Remote, cfg config.Config, jobs startup, remembered string) (string, error) {
	profile, err := useProfile(backend, cfg, jobs.profile)
	if err != nil {
		return "", err
	}
	if jobs.profile == "" {
		profile = rememberedProfile(backend, cfg, remembered)
	}
	warnAboutAgentScope(ctx, backend, cfg)
	return profile, nil
}

// useProfile names the profile every request runs in, as the config spells it ("" the
// first), refusing one the config lacks before the daemon would.
func useProfile(backend *daemon.Remote, cfg config.Config, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return "", err
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		if strings.EqualFold(p.Name, strings.TrimSpace(name)) {
			backend.UseProfile(p.Name)
			return p.Name, nil
		}
		names[i] = p.Name
	}
	return "", fmt.Errorf("--profile %q: the config has %s", name, strings.Join(names, ", "))
}

// rememberedProfile names the profile the device remembers, as the config spells it; ""
// when the config no longer has it, which is as good as none.
func rememberedProfile(backend *daemon.Remote, cfg config.Config, name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	profile, err := useProfile(backend, cfg, name)
	if err != nil {
		return ""
	}
	return profile
}

// openLog opens the client's log, the journal (SYSLOG_IDENTIFIER kith) or
// $XDG_STATE_HOME/kith/kith.log (1 MB, one old copy), per `[log]
// target`. It becomes slog's default so no library writes to stderr over the TUI.
func openLog(jobs startup, configured config.Log, storage domain.Storage) (*slog.Logger, func(), error) {
	level, err := logging.Resolve(jobs.logLevel, configured.Level)
	if err != nil {
		return nil, nil, fmt.Errorf("log level: %w", err)
	}
	target, err := logging.ResolveTarget(jobs.logTarget, configured.Target)
	if err != nil {
		return nil, nil, fmt.Errorf("log target: %w", err)
	}
	log, closeLog := openLogTo(logging.Destination{
		Target:     target,
		Identifier: "kith",
		File:       filepath.Join(storage.StateDir, logging.FileName),
		Level:      level,
	})
	return log, closeLog, nil
}

// openLogTo opens d and makes it slog's default. A failure is reported before the TUI
// starts, and the run goes on without a log.
func openLogTo(d logging.Destination) (*slog.Logger, func()) {
	sink, err := logging.Open(d)
	if err != nil {
		fmt.Fprintln(os.Stderr, "kith: no log:", err)
		log := logging.Discard()
		slog.SetDefault(log)
		return log, func() {}
	}
	slog.SetDefault(sink.Logger)
	return sink.Logger, func() {
		if cerr := sink.Close(); cerr != nil {
			fmt.Fprintln(os.Stderr, "kith: close log file:", cerr)
		}
	}
}

// loadConfig resolves, loads and validates the config. On first run it writes a
// documented default and returns ready=false.
func loadConfig(configPath string) (path string, cfg config.Config, ready bool, err error) {
	path = configPath
	if path == "" {
		if path, err = config.Path(); err != nil {
			return "", config.Config{}, false, fmt.Errorf("resolve config path: %w", err)
		}
	}
	if created, cerr := config.WriteDefaultIfMissing(path); cerr != nil {
		return "", config.Config{}, false, fmt.Errorf("write default config: %w", cerr)
	} else if created {
		fmt.Printf("kith: wrote a default config to %s; set an account up inside kith with :login.\n", path)
	}
	cfg, err = config.Load(path)
	if err != nil {
		return "", config.Config{}, false, fmt.Errorf("load config: %w", err)
	}
	if warning := config.ModeWarning(path); warning != "" {
		fmt.Fprintln(os.Stderr, "kith:", warning)
	}
	if err := setup.Validate(cfg); err != nil {
		return "", config.Config{}, false, fmt.Errorf("load config: %w", err)
	}
	return path, cfg, true, nil
}

// restoreKeyBackup imports the server-side room-key backup. The secret is read here
// (only a terminal can) and crosses the 0600 socket to the daemon, which owns the
// crypto store.
func restoreKeyBackup(ctx context.Context, backend api.Keys, on domain.RoomOwner, user string) error {
	secret, err := readSecret(fmt.Sprintf("Recovery key or passphrase for %s", user))
	if err != nil {
		return err
	}
	count, err := backend.RestoreKeyBackup(ctx, on, secret)
	switch {
	case errors.Is(err, api.ErrNoEncryption):
		return errors.New("encryption is not enabled for this device, so there is nowhere to import keys to")
	case errors.Is(err, api.ErrNoKeyBackup):
		return errors.New("this account has no room-key backup on the server to restore from")
	case errors.Is(err, api.ErrBadRecoveryKey):
		return errors.New("that recovery key or passphrase is not correct")
	case err != nil:
		return fmt.Errorf("restore keys: %w", err)
	}
	fmt.Fprintf(os.Stderr, "kith: restored %d room keys from backup; reopen rooms to see decrypted history\n", count)
	return nil
}

// bootstrapKeyBackup sets up room-key backup and prints the recovery key. It refuses
// when setup exists: a second run would mint a new cross-signing identity and orphan
// the first recovery key.
func bootstrapKeyBackup(ctx context.Context, backend api.Keys, on domain.RoomOwner, user string) error {
	fmt.Fprintln(os.Stderr,
		"kith: this sets this account's encryption up for the first time: cross-signing,\n"+
			"secret storage and a room-key backup, with a recovery key printed once at the end.\n"+
			"If the account already has any of that, nothing is changed and this will say so.")
	password, err := readSecret(fmt.Sprintf("Account password for %s", user))
	if err != nil {
		return err
	}
	made, err := backend.BootstrapKeyBackup(ctx, on, password)
	switch {
	case errors.Is(err, api.ErrNoEncryption):
		return errors.New("encryption is not enabled for this device, so there is nothing to set up")
	case errors.Is(err, api.ErrKeyBackupExists):
		return errors.New("this account already has secret storage or a key backup; " +
			"use --restore-keys with the existing recovery key instead. " +
			"Setting up again would replace the account's cross-signing identity and its recovery key")
	case errors.Is(err, api.ErrBadPassword):
		return errors.New("that account password is not correct")
	case err != nil:
		return fmt.Errorf("bootstrap key backup: %w", err)
	}
	printRecoveryKey(made)
	return nil
}

// printRecoveryKey shows the only copy of the recovery key first, before any
// partial-failure note: the failure can be retried, the key cannot be recovered.
func printRecoveryKey(made domain.KeyBackup) {
	fmt.Fprintln(os.Stderr, "\nkith: your recovery key — write it down now. "+
		"It is shown once, stored nowhere, and is the only way back into this account's\n"+
		"encrypted history if this device is lost:")
	fmt.Fprintf(os.Stderr, "\n    %s\n\n", made.RecoveryKey)
	if made.Incomplete != "" {
		fmt.Fprintf(os.Stderr,
			"kith: cross-signing and secret storage are set up, but the key backup is not finished: %s\n"+
				"The recovery key above is still the one that unlocks this account.\n", made.Incomplete)
		return
	}
	fmt.Fprintf(os.Stderr, "kith: key backup version %s created; %d room keys uploaded. "+
		"The daemon backs up the rest as they arrive.\n", made.Version, made.Uploaded)
}

// readSecret reads one hidden line from an interactive terminal.
func readSecret(prompt string) (string, error) {
	secret, err := readSecretOrEmpty(prompt)
	if err == nil && secret == "" {
		return "", errors.New("empty input")
	}
	return secret, err
}

// readSecretOrEmpty is readSecret accepting an empty answer. The terminal is read raw,
// with bracketed paste: a line-mode read stops at a paste's first line break (a "Copy
// as cURL" has several) and stalls past 4095 bytes.
func readSecretOrEmpty(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("stdin is not a terminal; run kith interactively to enter secrets")
	}
	fmt.Fprintf(os.Stderr, "%s: ", prompt)
	old, err := term.MakeRaw(fd)
	if err != nil {
		return "", fmt.Errorf("read secret: %w", err)
	}
	fmt.Fprint(os.Stderr, "\x1b[?2004h")
	secret, err := readHidden(os.Stdin)
	fmt.Fprint(os.Stderr, "\x1b[?2004l")
	if rerr := term.Restore(fd, old); rerr != nil && err == nil {
		err = rerr
	}
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read secret: %w", err)
	}
	return secret, nil
}

// errCanceled is Ctrl-C at a secret prompt: raw mode turns it into a key.
var errCanceled = errors.New("canceled")

// readHidden reads one answer from a raw terminal without echo: typed keys up to
// Enter (Backspace and Ctrl-U edit them), and pastes whole, line breaks included.
func readHidden(r io.Reader) (string, error) {
	in := bufio.NewReader(r)
	var got []byte
	pasting := false
	for {
		b, err := in.ReadByte()
		if err != nil {
			return "", fmt.Errorf("read the terminal: %w", err)
		}
		switch {
		case b == 0x1b:
			switch escape(in) {
			case "[200~":
				pasting = true
			case "[201~":
				pasting = false
			}
		case pasting:
			got = append(got, b)
		case b == '\r' || b == '\n':
			pasted := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(got))
			return strings.TrimRight(pasted, "\n"), nil
		case b == 0x03:
			return "", errCanceled
		case b == 0x04 && len(got) == 0:
			return "", io.EOF
		case b == 0x7f || b == 0x08:
			if len(got) > 0 {
				_, size := utf8.DecodeLastRune(got)
				got = got[:len(got)-size]
			}
		case b == 0x15:
			got = got[:0]
		case b >= 0x20 || b == '\t':
			got = append(got, b)
		}
	}
}

// escape reads the rest of an escape sequence after ESC: a CSI ("[200~", an arrow's
// "[A") up to its final byte, or the one byte of any other.
func escape(in *bufio.Reader) string {
	first, err := in.ReadByte()
	if err != nil || first != '[' {
		return ""
	}
	seq := []byte{first}
	for {
		b, err := in.ReadByte()
		if err != nil {
			return ""
		}
		seq = append(seq, b)
		if b >= 0x40 && b <= 0x7e {
			return string(seq)
		}
	}
}

// exportRoomKeys writes this device's room keys, passphrase-encrypted, to path. The
// daemon produces the ciphertext; this process writes it (the daemon cannot).
func exportRoomKeys(ctx context.Context, backend api.Keys, on domain.RoomOwner, user, path string) error {
	passphrase, err := readNewSecret(fmt.Sprintf("Passphrase to encrypt %s's room keys", user))
	if err != nil {
		return err
	}
	data, err := backend.ExportRoomKeys(ctx, on, passphrase)
	switch {
	case errors.Is(err, api.ErrNoEncryption):
		return errors.New("encryption is not enabled for this device, so it holds no room keys")
	case errors.Is(err, api.ErrNoRoomKeys):
		return errors.New("this device holds no room keys yet; nothing to export")
	case err != nil:
		return fmt.Errorf("export keys: %w", err)
	}
	// O_EXCL: never overwrite an existing file.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the export path this user typed at their own shell
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, werr := f.Write(data); werr != nil {
		_ = f.Close() // the write error is the report
		return fmt.Errorf("write %s: %w", path, werr)
	}
	if cerr := f.Close(); cerr != nil {
		return fmt.Errorf("write %s: %w", path, cerr)
	}
	fmt.Fprintf(os.Stderr, "kith: wrote %s (%d bytes, mode 0600). Keep it as safely as the passphrase.\n", path, len(data))
	return nil
}

// importRoomKeys adds the sessions in a Matrix key export to this device's store.
func importRoomKeys(ctx context.Context, backend api.Keys, on domain.RoomOwner, path string) error {
	data, err := os.ReadFile(path) // #nosec G304 -- the path is one this user typed at their own shell
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	passphrase, err := readSecret(fmt.Sprintf("Passphrase for %s", path))
	if err != nil {
		return err
	}
	imported, total, err := backend.ImportRoomKeys(ctx, on, passphrase, data)
	switch {
	case errors.Is(err, api.ErrNoEncryption):
		return errors.New("encryption is not enabled for this device, so there is nowhere to import keys to")
	case errors.Is(err, api.ErrBadKeyFile):
		return errors.New("could not read that export: wrong passphrase, or the file is not a Matrix key export")
	case err != nil:
		return fmt.Errorf("import keys: %w", err)
	}
	fmt.Fprintf(os.Stderr, "kith: imported %d of %d room keys; reopen rooms to see decrypted history\n", imported, total)
	return nil
}

// readNewSecret reads a passphrase twice: a mistyped export passphrase would only show
// when the keys are needed.
func readNewSecret(prompt string) (string, error) {
	first, err := readSecret(prompt)
	if err != nil {
		return "", err
	}
	again, err := readSecret("Again, to be sure")
	if err != nil {
		return "", err
	}
	if first != again {
		return "", errors.New("the two passphrases do not match; nothing was written")
	}
	return first, nil
}

// exitOn prints err and exits non-zero; nil is a no-op.
func exitOn(err error) {
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "kith:", err)
	os.Exit(exitCode(err))
}

// exitCode is the status err ends kith with: a room [send] does not list has its own.
func exitCode(err error) int {
	if errors.Is(err, errNotAuthorized) {
		return exitNotAuthorized
	}
	return 1
}
