//go:build gio

// Command kith-gio is kith's desktop window drawn by Gio, to replace the Electron one. It
// attaches to the local kithd as the terminal client does (daemon.Remote). It links Gio
// (cgo), so it builds only with the gio tag: `make build-gio`.
package main

import (
	"context"
	"flag"
	"fmt"
	"image"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/op"
	"gioui.org/unit"
	"github.com/adrg/xdg"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/devicekey"
	"github.com/EugeneShtoka/kith/internal/domain"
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
	setRuntimeDir()
	xdg.Reload()
	useLocalZone()

	go func() {
		w := new(app.Window)
		w.Option(app.Title("kith (gio)"), app.Size(unit.Dp(1100), unit.Dp(760)))
		backend, local, pal, dev, devicePath, cmds, menu, err := attachJoining(w, *configPath, *profile)
		if err != nil {
			log.Fatal(err)
		}
		if err := run(w, backend, local, pal, dev, *configPath, devicePath, cmds, menu, *measure, domain.RoomID(*room), domain.EventID(*play)); err != nil {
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
// [display]), read from devicePath; cmds is the commands folder; menu the config's
// profiles, picking when there are several and neither -profile nor the device names one.
// attachJoining is attach, once joinFirst has joined a bridge where the window must.
func attachJoining(w *app.Window, configPath, profile string) (*daemon.Remote, bool, palette, config.Device, string, commandsAt, profileMenu, error) {
	path := configPath
	if path == "" {
		var err error
		if path, err = config.Path(); err != nil {
			return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, fmt.Errorf("finding the config: %w", err)
		}
	}
	if err := joinFirst(w, path); err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, err
	}
	startProxy(path)
	return attach(path, profile)
}

func attach(path, profile string) (backend *daemon.Remote, local bool, pal palette, dev config.Device, devicePath string, cmds commandsAt, menu profileMenu, err error) {
	var cfg config.Config
	var storage domain.Storage
	b, joined, err := setup.JoinedBridge(path)
	if err == nil && joined {
		cfg, storage, backend, err = attachBridge(path, b)
	} else if err == nil {
		cfg, storage, backend, err = attachHere(path)
	}
	if err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, err
	}
	source, err := setup.UnreadSource(cfg.Display.Unread)
	if err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, err
	}
	devicePath = config.DevicePath(path)
	dev, derr := readDevice(devicePath)
	if derr != nil {
		dev = config.Device{} // as an unreadable file: none of its settings taken
		log.Printf("the device file: %v (the config's first profile, the shared theme)", derr)
	}
	if profile == "" {
		profile = dev.ProfileInUse
	}
	profiles, err := setup.Profiles(cfg)
	if err != nil {
		return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, err
	}
	for _, p := range profiles {
		menu.names = append(menu.names, p.Name)
	}
	switch {
	case profile != "":
		i := slices.IndexFunc(profiles, func(p domain.Profile) bool { return strings.EqualFold(p.Name, strings.TrimSpace(profile)) })
		if i < 0 {
			return nil, false, palette{}, config.Device{}, "", commandsAt{}, profileMenu{}, fmt.Errorf("no [[profile]] %q in %s", profile, path)
		}
		backend.UseProfile(profiles[i].Name)
		menu.current = profiles[i].Name
	case len(profiles) > 1:
		menu.picking = true
	default:
		menu.current = profiles[0].Name
	}
	dev.Keys.FillDefaults() // a device file that failed to load is all defaults
	cmds = commandsAt{dir: commandsDir(cfg.Commands.Dir, devicePath), keyring: storage.KeyringService}
	return backend, source != config.UnreadNotifications, themeFrom(cfg.GUI.Theme, dev.GUI.Theme, readThemes(context.Background(), backend, nil), schemeUnknown), dev, devicePath, cmds, menu, nil
}

// readDevice reads the device file at path, refusing one that does not check.
func readDevice(path string) (config.Device, error) {
	dev, err := config.LoadDevice(path)
	if err == nil {
		err = setup.ValidateDevice(dev)
	}
	return dev, err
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
	key, err := clientKey(storage, allowFile)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: this machine's device key: %w", b.Name, err)
	}
	cert, err := devicekey.Certificate(key)
	if err != nil {
		return config.Config{}, domain.Storage{}, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
	}
	if !daemon.ProxyAnswers(ctx, storage) { // the proxy follows the bridge's new key itself
		if b, err = daemon.FollowRotation(ctx, cert, config.DevicePath(path), b); err != nil {
			return config.Config{}, domain.Storage{}, nil, fmt.Errorf("following bridge %s's new key: %w", b.Name, err)
		}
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

// run draws the window until it closes, in one profile after another: menu says which
// to start in, or that the person is asked first. The link to kithd, its streams and the
// tray outlive a move; everything else the window holds is the profile's, and starts
// over in a new ui.
func run(w *app.Window, backend *daemon.Remote, local bool, pal palette, dev config.Device, configPath, devicePath string, cmds commandsAt, menu profileMenu, measure bool, room domain.RoomID, play domain.EventID) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var tray *tray
	scale := loadScale(scalePath())
	var shown atomic.Pointer[ui] // the ui the streams' end is told to
	var ended atomic.Bool
	pal = themeFrom(pal.shared, pal.own, pal.themes, schemeFor(ctx, &shown))
	streaming := false
	var left *ui // the ui of the profile moved from
	for {
		ui := newUI(w, backend, local, pal, dev, devicePath)
		ui.cmds, ui.profiles, ui.scale, ui.configPath = cmds, menu, scale, configPath
		if left != nil {
			left.handOn(ui)
			left = nil
		}
		shown.Store(ui)
		inProfile, leave := context.WithCancel(ctx)
		followed := make(chan struct{})
		if menu.picking {
			close(followed) // nothing runs until a profile is chosen
		} else {
			if tray == nil {
				tray = ui.startTray(ctx)
			}
			ui.tray = tray
			go ui.loadRooms(inProfile, room, play)
			go ui.readLink(inProfile)
			go ui.readInvites(inProfile)
			go func() {
				ui.follow(inProfile)
				close(followed)
			}()
			go ui.presenting(inProfile)
			go ui.notifyHere(inProfile)
			if !streaming {
				streaming = true
				go func() {
					_ = backend.Start(ctx)
					ended.Store(true)
					shown.Load().streamsEnded()
				}()
			}
			if ended.Load() {
				ui.streamsEnded()
			}
		}
		moved := make(chan config.Device, 1)
		ui.profiles.move = func(name string) {
			if next, ok := ui.moveTo(inProfile, name, leave, followed); ok {
				moved <- next
				w.Invalidate()
			}
		}
		next, done, err := ui.loop(inProfile, w, moved, measure)
		leave()
		if done {
			return err
		}
		left = ui
		dev, room, play = next, "", ""
		menu.current, menu.picking, menu.switching = next.ProfileInUse, false, ""
	}
}

// handOn gives the next profile's ui what of u's is the window's: whether it has the
// focus, its X11 ID, the sends that failed, and what the config says as of the last change
// (the theme, the unread counts, the profiles).
func (u *ui) handOn(next *ui) {
	u.mu.Lock()
	defer u.mu.Unlock()
	next.focused, next.view, next.local, next.profiles.names = u.focused, u.view, u.local, u.profiles.names
	next.useSettings(u.pal, next.device)
	for _, s := range u.unsent {
		// shortcut: one being sent again stays with the ui left, its answer with it.
		if !s.busy {
			next.unsent = append(next.unsent, &unsent{room: s.room, draft: s.draft, file: s.file, err: s.err})
		}
	}
}

// loop handles the window's events for ui until the window closes (done, with its
// error) or ui has moved to another profile, which leaves the device's settings on moved.
func (u *ui) loop(ctx context.Context, w *app.Window, moved <-chan config.Device, measure bool) (config.Device, bool, error) {
	var ops op.Ops
	first := true
	for {
		ev := w.Event()
		u.takeView(ev)
		switch e := ev.(type) {
		case app.ConfigEvent:
			u.focusChanged(ctx, e.Config.Focused)
		case app.DestroyEvent:
			u.closing(ctx)
			return config.Device{}, true, e.Err
		case app.FrameEvent:
			e.Insets = u.insets(e.Insets)
			gtx := app.NewContext(&ops, e)
			u.inset = image.Pt(e.Metric.Dp(e.Insets.Left), e.Metric.Dp(e.Insets.Top))
			u.layout(ctx, gtx)
			e.Frame(gtx.Ops)
			if first {
				first = false
				u.mark("first frame")
			}
			if measure && u.drawnTimeline() {
				u.mark("first room's timeline drawn")
				u.printMeasured()
				return config.Device{}, true, nil
			}
		}
		select {
		case dev := <-moved:
			u.mu.Lock()
			u.stopLocked()
			u.mu.Unlock()
			return dev, false, nil
		default:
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
		u.kithd.returned(time.Now())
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
