//go:build gio

// Command kith-gio is kith's desktop window drawn by Gio, to replace the Electron one. It
// attaches to the local kithd as the terminal client does (daemon.Remote). It links Gio
// (cgo), so it builds only with the gio tag: `make build-gio`.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/adrg/xdg"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/setup"
)

var started = time.Now()

func main() {
	configPath := flag.String("config", "", "kith's config (default: the usual one)")
	profile := flag.String("profile", "", "the [[profile]] to run in (default: the device's, else the config's first)")
	measure := flag.Bool("measure", false, "print timings and RSS once the first room is drawn, and exit")
	room := flag.String("room", "", "open this room instead of the most recent")
	play := flag.String("play", "", "and play this message's attachment in it")
	flag.Parse()
	// Android sets HOME and the XDG folders to the app's storage only as main starts,
	// after xdg read them.
	xdg.Reload()

	go func() {
		w := new(app.Window)
		w.Option(app.Title("kith (gio)"), app.Size(unit.Dp(1100), unit.Dp(760)))
		backend, local, pal, dev, devicePath, cmds, err := attachJoining(w, *configPath, *profile)
		if err != nil {
			log.Fatal(err)
		}
		if err := run(w, backend, local, pal, dev, devicePath, cmds, *measure, domain.RoomID(*room), domain.EventID(*play)); err != nil {
			log.Fatal(err)
		}
		os.Exit(0)
	}()
	for e := range app.Events { // app.Main, also yielding the links the app is asked to open
		if u, ok := e.(app.URLEvent); ok {
			askedToOpen(u.URL.String())
		}
	}
}

// attach reaches the local kithd's socket as kith-relay does, starting nothing, in
// profile: the one named, else the one the device remembers, else the config's first.
// local is whether badges count cached messages rather than notifications; pal is the
// desktop's theme, as [gui.theme] sets it; dev is the device's settings ([keys],
// [display]), read from devicePath; cmds is the commands folder.
// attachJoining is attach, once joinFirst has joined a bridge where the window must.
func attachJoining(w *app.Window, configPath, profile string) (*daemon.Remote, bool, palette, config.Device, string, commandsAt, error) {
	path := configPath
	if path == "" {
		var err error
		if path, err = config.Path(); err != nil {
			return nil, false, palette{}, config.Device{}, "", commandsAt{}, fmt.Errorf("finding the config: %w", err)
		}
	}
	if err := joinFirst(w, path); err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, err
	}
	return attach(path, profile)
}

func attach(path, profile string) (backend *daemon.Remote, local bool, pal palette, dev config.Device, devicePath string, cmds commandsAt, err error) {
	var cfg config.Config
	var storage domain.Storage
	b, joined, err := setup.JoinedBridge(path)
	if err == nil && joined {
		cfg, storage, backend, err = attachBridge(path, b)
	} else if err == nil {
		cfg, storage, backend, err = attachHere(path)
	}
	if err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, err
	}
	source, err := setup.UnreadSource(cfg.Display.Unread)
	if err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, err
	}
	devicePath = config.DevicePath(path)
	dev, derr := config.LoadDevice(devicePath)
	if derr == nil {
		derr = setup.ValidateDevice(dev)
	}
	if derr != nil {
		dev = config.Device{} // as an unreadable file: none of its settings taken
		log.Printf("the device file: %v (the config's first profile, the shared theme)", derr)
	}
	if profile == "" {
		profile = dev.ProfileInUse
	}
	if profile != "" {
		profiles, perr := setup.Profiles(cfg)
		if perr != nil {
			return nil, false, palette{}, config.Device{}, "", commandsAt{}, perr
		}
		i := slices.IndexFunc(profiles, func(p domain.Profile) bool { return strings.EqualFold(p.Name, strings.TrimSpace(profile)) })
		if i < 0 {
			return nil, false, palette{}, config.Device{}, "", commandsAt{}, fmt.Errorf("no [[profile]] %q in %s", profile, path)
		}
		backend.UseProfile(profiles[i].Name)
	}
	dev.Keys.FillDefaults() // a device file that failed to load is all defaults
	cmds = commandsAt{dir: commandsDir(cfg.Commands.Dir, devicePath), keyring: storage.KeyringService}
	return backend, source != config.UnreadNotifications, themeOf(cfg, dev), dev, devicePath, cmds, nil
}

// attachHere reads the config at path and dials this machine's kithd.
func attachHere(path string) (config.Config, domain.Storage, *daemon.Remote, error) {
	cfg, err := config.Load(path)
	if err == nil {
		err = setup.Validate(cfg)
	}
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("reading %s: %w", path, err)
	}
	storage, err := setup.StorageFor(cfg, path)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, err
	}
	socket, err := daemon.SocketPath(storage)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("finding kithd's socket: %w", err)
	}
	return cfg, storage, daemon.NewRemote(socket), nil
}

// attachBridge dials the bridge b this machine joined, as kith-notify does (through
// kith-proxy when it answers), and reads the bridge's config from it.
// shortcut: one try, so a bridge out of reach at start ends the window; the offline
// store and failover come with design-android.md steps 4 and 6.
func attachBridge(path string, b config.Bridge) (config.Config, domain.Storage, *daemon.Remote, error) {
	ctx := context.Background()
	storage, allowFile, err := setup.ClientStorage(path)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, err
	}
	cert, err := keystore.ClientCertificate(storage, allowFile || keyringless)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
	}
	if b, err = daemon.FollowRotation(ctx, cert, config.DevicePath(path), b); err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("following bridge %s's new key: %w", b.Name, err)
	}
	dial, err := daemon.BridgeDialer(ctx, storage, cert, b)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
	}
	backend := dial()
	snap, err := backend.GetConfig(ctx)
	if err == nil {
		err = setup.Validate(snap.Config)
	}
	if err != nil {
		backend.Stop()
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("the config of bridge %s: %w", b.Name, err)
	}
	return snap.Config, storage, backend, nil
}

func run(w *app.Window, backend *daemon.Remote, local bool, pal palette, dev config.Device, devicePath string, cmds commandsAt, measure bool, room domain.RoomID, play domain.EventID) error {
	ui := newUI(w, backend, local, pal, dev, devicePath)
	ui.cmds = cmds
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ui.tray = ui.startTray(ctx)
	go ui.loadRooms(ctx, room, play)
	go ui.readLink(ctx)
	go ui.readInvites(ctx)
	go func() {
		_ = backend.Start(ctx)
		ui.streamsEnded()
	}()
	go ui.follow(ctx)
	go ui.presenting(ctx)

	var ops op.Ops
	first := true
	for {
		ev := w.Event()
		ui.takeView(ev)
		switch e := ev.(type) {
		case app.ConfigEvent:
			ui.focusChanged(ctx, e.Config.Focused)
		case app.DestroyEvent:
			ui.mu.Lock()
			ui.stopLocked()
			ui.mu.Unlock()
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			ui.layout(ctx, gtx)
			e.Frame(gtx.Ops)
			if first {
				first = false
				ui.mark("first frame")
			}
			if measure && ui.drawnTimeline() {
				ui.mark("first room's timeline drawn")
				ui.printMeasured()
				return nil
			}
		}
	}
}

// focusChanged follows the window gaining or losing the focus: the open room is read
// while it has it, and on gaining it the window is the one in use (where a link goes)
// and reads the drafts written elsewhere meanwhile.
func (u *ui) focusChanged(ctx context.Context, focused bool) {
	u.mu.Lock()
	gained := focused && !u.focused
	u.focused = focused
	if gained {
		u.present(u.current)
	}
	u.mu.Unlock()
	u.markRead(ctx)
	if gained {
		go u.loadDrafts(ctx)
	}
}

// printMeasured prints -measure's timings and memory to stderr.
func (u *ui) printMeasured() {
	fmt.Fprintln(os.Stderr, strings.Join(u.marks, "\n"))
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	fmt.Fprintf(os.Stderr, "RSS: %s, Go heap in use %d MB, Go runtime total %d MB\n",
		rss(), mem.HeapInuse>>20, mem.Sys>>20)
	if f, err := os.ReadFile("/proc/self/smaps_rollup"); err == nil {
		fmt.Fprint(os.Stderr, string(f))
	}
}

// rss is this process's resident set, from /proc.
func rss() string {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err.Error()
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return "unknown"
}

// byRecent orders rooms newest first by their latest cached message; rooms with none
// go last, by name.
func byRecent(rooms []domain.Room, last map[domain.RoomID]time.Time) {
	slices.SortStableFunc(rooms, func(a, b domain.Room) int {
		if c := last[b.ID].Compare(last[a.ID]); c != 0 {
			return c
		}
		return strings.Compare(a.DisplayName(), b.DisplayName())
	})
}
