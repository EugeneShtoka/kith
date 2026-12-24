// Package proxy is the link every client on a machine that joined a bridge elsewhere
// has to it: kith, kith-mcp, kith-notify and the desktop's relay dial its socket when it
// answers, and it forwards BackendService to the bridges with this device's key, so a
// bridge sees one client per machine whatever runs. It hears every bridge of the device
// file's [[bridge]] list, which it keeps to the mesh's roster, and serves each network
// account from the bridge where it is active (planning/design-failover.md, step 5).
// kith-proxy runs it as a user service (design-android.md, step 4: a package the app
// runs too).
package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/config"
	"google.golang.org/protobuf/proto"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
	"github.com/EugeneShtoka/kith/internal/keystore"
	"github.com/EugeneShtoka/kith/internal/setup"
)

// readHeaderTimeout bounds a request's headers; bodies (streams) are unbounded.
const readHeaderTimeout = 30 * time.Second

// Keys are where the proxy finds this device's certificate, which it dials the bridges
// with, and its store's sealing key: in the keyring on a desktop (Keyring), and what
// Android keeps in Keystore and the app's own files on a phone.
type Keys struct {
	// Certificate is this device's, from its key, made on first use.
	Certificate func(storage domain.Storage, allowFile bool) (tls.Certificate, error)
	// StoreKey is the store's sealing key, made on first use.
	StoreKey func(storage domain.Storage) ([]byte, error)
}

// Keyring keeps the device key and the store's key in the system keyring.
var Keyring = Keys{Certificate: keystore.ClientCertificate, StoreKey: keyringStoreKey}

// Run serves the machine's clients until ctx ends, with keys. It returns nil at once when there is
// nothing for it to do: no bridge joined, or another kith-proxy serving.
func Run(ctx context.Context, log *slog.Logger, configPath string, keys Keys) error {
	path := configPath
	if path == "" {
		resolved, err := config.Path()
		if err != nil {
			return fmt.Errorf("finding the config: %w", err)
		}
		path = resolved
	}
	_, joined, err := setup.JoinedBridge(path)
	if err != nil {
		return err
	}
	storage, allowFile, err := setup.ClientStorage(path)
	if err != nil {
		return err
	}
	if !joined {
		// A machine that left its bridge keeps nothing it read from it (decision 8).
		if rerr := clientstore.Remove(storage.ProxyStorePath()); rerr != nil {
			return rerr
		}
		log.Info("this machine joined no bridge: kith-proxy has nothing to forward")
		return nil
	}
	lock, held, err := daemon.AcquireProxy(storage)
	if err != nil {
		return fmt.Errorf("kith-proxy's lock: %w", err)
	}
	if !held {
		log.Info("another kith-proxy serves this machine")
		return nil
	}
	defer func() {
		if rerr := lock.Release(); rerr != nil {
			log.Warn("releasing kith-proxy's lock", "err", rerr)
		}
	}()
	for {
		dev, err := config.LoadDevice(config.DevicePath(path))
		if err != nil {
			return fmt.Errorf("reading the device file: %w", err)
		}
		if err := setup.ValidateDevice(dev); err != nil {
			return fmt.Errorf("the device file: %w", err)
		}
		if err := serve(ctx, log, path, dev, storage, allowFile, lock, keys); !errors.Is(err, errRoster) {
			return err
		}
		log.Info("the mesh's bridges changed: serving them anew")
	}
}

// errRoster is the device file's [[bridge]] list rewritten from the mesh's roster:
// serve starts again on it.
var errRoster = errors.New("kith-proxy: the bridges changed")

// serve serves on lock's socket, over the bridges dev lists, dialing each with this
// machine's device key (storage's), until ctx ends or the mesh's roster changes the
// list (errRoster).
func serve(ctx context.Context, log *slog.Logger, path string, dev config.Device, storage domain.Storage, allowFile bool, lock *daemon.Lock, keys Keys) error {
	cert, err := keys.Certificate(storage, allowFile)
	if err != nil {
		return fmt.Errorf("dialing the bridges: %w", err)
	}
	bridges, ids, err := dialBridges(ctx, cert, config.DevicePath(path), dev.Bridges, log)
	if err != nil {
		return err
	}
	store := keptStore(ctx, storage, keys.StoreKey, bridges[0].conf.ID, ids, dev, log)
	ln, err := lock.Listen(ctx)
	if err != nil {
		closeStore(store, log)
		return fmt.Errorf("kith-proxy's socket: %w", err)
	}
	rt := newRoutes(bridges, failoverTimes(ctx, store, dev, log), log)
	p := newProxy(ctx, rt, store, storage.ProxyStorePath(), log)
	runCtx, stopRun := context.WithCancel(ctx)
	ran := make(chan struct{})
	go func() { defer close(ran); p.run(runCtx) }()
	roster := make(chan struct{})
	go func() {
		if followRoster(runCtx, rt, config.DevicePath(path), log) {
			close(roster)
		}
	}()
	srv := &http.Server{Handler: p.handler(), ReadHeaderTimeout: readHeaderTimeout}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	log.Info("serving this machine's clients", "bridges", len(bridges), "socket", lock.Socket(), "store", store != nil)
	var serveErr error
	select {
	case err := <-served:
		serveErr = fmt.Errorf("serve: %w", err)
	case <-roster:
		serveErr = errRoster
		_ = srv.Close() // ignored: the clients reopen what it cut on the next one
		<-served
	case <-ctx.Done():
		// Each client's streams end with it. A client chose the proxy as it started, so
		// it reopens them on this socket: answered again once the proxy is restarted, as
		// a unit restart or a deploy does, and unavailable until the client restarts if
		// it never is.
		_ = srv.Close() // ignored: Serve's own error says the same
		<-served
	}
	stopRun()
	<-ran
	if !p.gone.Load() {
		closeStore(store, log)
	}
	return serveErr
}

// dialBridges is each of list, dialed as the device whose certificate is cert, and
// every ID each was known by: as pinned, and as it rotated to since.
func dialBridges(ctx context.Context, cert tls.Certificate, devicePath string, list []config.Bridge, log *slog.Logger) ([]*bridge, []string, error) {
	bridges := make([]*bridge, 0, len(list))
	ids := make([]string, 0, 2*len(list))
	for _, pinned := range list {
		ids = append(ids, pinned.ID)
		// shortcut: a key a bridge rotates while this runs is followed at the next start,
		// as kith-notify's is; the bridge answers on the old one for 30 days meanwhile.
		b, err := daemon.FollowRotation(ctx, cert, devicePath, pinned)
		if err != nil {
			return nil, nil, fmt.Errorf("following bridge %s's new key: %w", b.Name, err)
		}
		up, err := daemon.BridgeUpstream(cert, b)
		if err != nil {
			return nil, nil, fmt.Errorf("dialing bridge %s: %w", b.Name, err)
		}
		ids = append(ids, b.ID)
		bridges = append(bridges, newBridge(b, up, log))
	}
	return bridges, ids, nil
}

// keptConfig is the bridges' config as the store kept it last; the zero Config when it
// kept none, or what it kept is not read.
func keptConfig(ctx context.Context, store *clientstore.Store) config.Config {
	if store != nil {
		if names, err := knownProfiles(ctx, store); err == nil && len(names) > 0 {
			if b, ok, err := store.Answer(ctx, "GetConfig", names[0], emptyKey); err == nil && ok {
				var res v1.GetConfigResponse
				if proto.Unmarshal(b, &res) == nil {
					if cfg, err := config.Decode(res.GetConfig()); err == nil {
						return cfg
					}
				}
			}
		}
	}
	return config.Config{}
}

// defaultTextMaxMB and defaultPreviewsMaxMB are [cache] text_max_mb's and
// previews_max_mb's defaults.
const (
	defaultTextMaxMB     = 1024
	defaultPreviewsMaxMB = 256
)

// holdToBound holds store to [cache] text_max_mb and previews_max_mb for this device:
// device.toml's over the bridges' config as the store kept it last; the default where
// neither sets it.
//
// shortcut: the bridges' [cache] changing applies at the next start, as [failover]'s
// does; follow ConfigChanged if that shows.
func holdToBound(ctx context.Context, store *clientstore.Store, dev config.Device) error {
	if store == nil {
		return nil
	}
	cache := dev.Cache.Over(keptConfig(ctx, store).Cache)
	text, previews := cache.TextMaxMB, cache.PreviewsMaxMB
	if text <= 0 {
		text = defaultTextMaxMB
	}
	if previews <= 0 {
		previews = defaultPreviewsMaxMB
	}
	if err := store.SetBound(ctx, int64(text)<<20); err != nil {
		return err
	}
	if err := store.SetPreviewBound(ctx, int64(previews)<<20); err != nil {
		return err
	}
	if err := store.Trim(ctx); err != nil {
		return err
	}
	return store.TrimPreviews(ctx)
}

// failoverTimes is [failover] for this device: device.toml's over the bridges' config
// as the store kept it last; the defaults where neither says, or what they say is not
// read.
//
// shortcut: the bridges' [failover] changing applies at the next start; follow
// ConfigChanged if that shows.
func failoverTimes(ctx context.Context, store *clientstore.Store, dev config.Device, log *slog.Logger) setup.FailoverTimes {
	shared := keptConfig(ctx, store).Failover.Client()
	times, err := setup.Failover(dev.Failover.Over(shared))
	if err != nil {
		log.Warn("[failover] is not read: its defaults hold", "err", err)
		times, _ = setup.Failover(config.Failover{})
	}
	return times
}

// rosterEvery is how often the bridges are asked for the mesh's roster.
const rosterEvery = 10 * time.Minute

// followRoster keeps the device file's [[bridge]] list the mesh's roster, asked of the
// primary bridge now and each rosterEvery, until ctx ends: true once it rewrote it.
// A bridge in no mesh, or not answering, changes nothing.
func followRoster(ctx context.Context, rt *routes, devicePath string, log *slog.Logger) bool {
	for {
		sleep(ctx, firstWait)
		if ctx.Err() != nil {
			return false
		}
		b := rt.bridges[rt.primary()]
		res, err := b.client.MeshStatus(ctx, connect.NewRequest(&v1.MeshStatusRequest{}))
		if err == nil && !res.Msg.GetRemoved() && res.Msg.GetSelf() != "" {
			peers := make([]config.Bridge, 0, len(res.Msg.GetPeers()))
			for _, peer := range res.Msg.GetPeers() {
				peers = append(peers, config.Bridge{
					Name: peer.GetBridge().GetName(), ID: peer.GetBridge().GetId(), Addresses: peer.GetAddresses(),
				})
			}
			changed, werr := setup.FollowRoster(devicePath, res.Msg.GetSelf(), peers)
			if werr != nil {
				log.Warn("keeping the bridges to the mesh's roster", "err", werr)
			}
			if changed {
				return true
			}
		}
		sleep(ctx, rosterEvery-firstWait)
	}
}

// keptStore is openStore's store held to this device's bound; nil, said in log, when
// there is none.
func keptStore(ctx context.Context, storage domain.Storage, storeKey func(domain.Storage) ([]byte, error), id string, ids []string, dev config.Device, log *slog.Logger) *clientstore.Store {
	store, err := openStore(ctx, storage, storeKey, id, ids)
	if err != nil {
		log.Warn("no store of the bridges' answers: kith-proxy only forwards", "err", err)
		return nil
	}
	if err := holdToBound(ctx, store, dev); err != nil {
		log.Warn("holding the store to [cache] text_max_mb and previews_max_mb", "err", err)
	}
	return store
}

// bridgeKey keeps the ID of the bridge a store was filled from.
const bridgeKey = "bridge"

// errCorruptStoreKey is a keyring entry that is not the store's key.
var errCorruptStoreKey = errors.New("kith-proxy: the store's key in the keyring is corrupt")

// openStore opens this machine's store of the bridges whose IDs are ids, kept as the
// first's, id, sealed with the key storeKey keeps for it. A store filled from a bridge
// none of them is is deleted and made again; ids holds each bridge's key as pinned
// before it rotated too.
func openStore(ctx context.Context, storage domain.Storage, storeKey func(domain.Storage) ([]byte, error), id string, ids []string) (*clientstore.Store, error) {
	path := storage.ProxyStorePath()
	key, err := storeKey(storage)
	if err != nil {
		return nil, fmt.Errorf("the store's key: %w", err)
	}
	store, err := clientstore.Open(ctx, path, key)
	if err != nil {
		return nil, err
	}
	was, err := store.Meta(ctx, bridgeKey)
	if err != nil {
		_ = store.Close() // the read failure is the report
		return nil, err
	}
	if was != "" && !slices.Contains(ids, was) {
		_ = store.Close() // deleted next
		if rerr := clientstore.Remove(path); rerr != nil {
			return nil, rerr
		}
		if store, err = clientstore.Open(ctx, path, key); err != nil {
			return nil, err
		}
	}
	if err := store.PutMeta(ctx, bridgeKey, id); err != nil {
		_ = store.Close() // the write failure is the report
		return nil, err
	}
	return store, nil
}

// keyringStoreKey is the store's key in the keyring, made on first use.
func keyringStoreKey(storage domain.Storage) ([]byte, error) {
	return keystore.LoadOrCreateKey(storage.KeyringService, storage.Instance+"|proxy-store", errCorruptStoreKey,
		"delete it together with "+storage.ProxyStorePath()+", which is filled again")
}

func closeStore(store *clientstore.Store, log *slog.Logger) {
	if store == nil {
		return
	}
	if err := store.Close(); err != nil {
		log.Warn("closing the store", "err", err)
	}
}
