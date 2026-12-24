package proxy

import (
	"context"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/clientstore"
	"github.com/EugeneShtoka/kith/internal/daemon"
)

// proxy serves this machine's clients: each call forwarded to the bridge its account
// is served from while a bridge answers, the answers that list accounts merged across
// them, and from the store while none does (held). The message stream is the store's
// always. With no store (no keyring to seal one with) it only forwards.
type proxy struct {
	routes *routes
	store  *clientstore.Store
	// path is the store's file, deleted when the first bridge refuses this device's key.
	path  string
	state *state
	// gone is the store deleted: the proxy only forwards from then on.
	gone atomic.Bool
	log  *slog.Logger
}

func newProxy(ctx context.Context, rt *routes, store *clientstore.Store, path string, log *slog.Logger) *proxy {
	p := &proxy{routes: rt, store: store, path: path, log: log}
	// A store holding a profile answers at once, before the bridge has said a word: a
	// client starting offline is answered, and one starting online is switched over in
	// liveAfter.
	heldNow := false
	var heard time.Time
	if store != nil {
		names, err := knownProfiles(ctx, store)
		heldNow = err == nil && len(names) > 0
		if v, merr := store.Meta(ctx, heardKey); merr == nil && v != "" {
			heard, _ = time.Parse(time.RFC3339Nano, v) // one unreadable is heard never
		}
	}
	p.state = newState(heldNow, time.Now())
	p.state.hear(heard)
	return p
}

const (
	// heardKey keeps when the bridge last answered, so a proxy started offline says how
	// current its store is.
	heardKey = "heard"
	// keepHeardEvery is how often that is written while the bridge answers; going held
	// writes it at once.
	keepHeardEvery = time.Minute
)

// keepHeard writes when the bridge last answered into the store.
func (p *proxy) keepHeard(ctx context.Context, t time.Time) {
	if err := p.store.PutMeta(ctx, heardKey, t.UTC().Format(time.RFC3339Nano)); err != nil {
		p.log.Debug("keeping when the bridge last answered", "err", err)
	}
}

// handler serves BackendService (daemon.HandleBackend): each call routed, merged or held
// as the proxy stands as it arrives, and ended when it switches between held and live.
func (p *proxy) handler() http.Handler {
	_, viaMerged := backendv1connect.NewBackendServiceHandler(&merged{routes: p.routes})
	fromStore := http.NotFoundHandler()
	if p.store != nil {
		_, fromStore = backendv1connect.NewBackendServiceHandler(&held{store: p.store, heard: p.state.heardAt},
			connect.WithInterceptors(offline, offlineStreams{}))
	}
	mux := http.NewServeMux()
	daemon.HandleBackend(mux, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isHeld, turn := p.state.now()
		ctx, cancel := within(r.Context(), turn)
		defer cancel()
		r = r.WithContext(ctx)
		name := path.Base(r.URL.Path)
		switch {
		case p.store != nil && !p.gone.Load() && (isHeld || name == "Messages"):
			fromStore.ServeHTTP(w, r)
		case slices.Contains(mergedMethods, name):
			viaMerged.ServeHTTP(w, r)
		default:
			p.route(w, r)
		}
	}))
	return mux
}

// run follows the bridges' beats, and keeps the store current and the proxy held or
// live, until ctx ends.
func (p *proxy) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { p.routes.run(ctx) })
	if p.store == nil {
		<-ctx.Done()
		return
	}
	wg.Go(func() { newSyncer(p.store, p.routes, p.log).run(ctx) })
	p.watch(ctx, cancel)
}

// watch asks the bridges whether one answers every probeEvery, and switches the proxy
// by hysteresis, sending the reads made offline as it goes live. The first bridge, the one joined, refusing this device's key has the
// store deleted (decision 8): a machine unpaired keeps nothing it was unpaired from;
// stop then ends the syncer.
func (p *proxy) watch(ctx context.Context, stop context.CancelFunc) {
	var h hysteresis
	var kept time.Time
	t := time.NewTicker(probeEvery)
	defer t.Stop()
	for {
		err := p.probe(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && connect.CodeOf(p.routes.bridges[0].up.Failure(err)) == connect.CodePermissionDenied {
			p.refused(stop)
			return
		}
		isHeld, _ := p.state.now()
		now := time.Now()
		if err == nil {
			p.state.hear(now)
			if now.Sub(kept) >= keepHeardEvery {
				p.keepHeard(ctx, now)
				kept = now
			}
		}
		held := h.heard(err == nil, now, isHeld)
		if held && !isHeld && !p.state.heardAt().IsZero() {
			p.keepHeard(ctx, p.state.heardAt())
		}
		live := isHeld && !held
		if live {
			p.sendReads(ctx)
		}
		p.state.set(held, now)
		if live {
			p.sendReads(ctx) // a read kept by a call that began held as the first round went
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// probe asks every bridge for its status at once: nil when one answers, else the first
// bridge's failure.
func (p *proxy) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	errs := make([]error, len(p.routes.bridges))
	var wg sync.WaitGroup
	for i, b := range p.routes.bridges {
		wg.Go(func() { _, errs[i] = b.client.Status(ctx, connect.NewRequest(&v1.StatusRequest{})) })
	}
	wg.Wait()
	for _, err := range errs {
		if err == nil {
			return nil
		}
	}
	return errs[0]
}

// refused deletes the store: the bridge refused this device's key.
func (p *proxy) refused(stop context.CancelFunc) {
	p.gone.Store(true)
	p.state.set(false, time.Now())
	stop()
	if err := p.store.Close(); err != nil {
		p.log.Warn("closing the store", "err", err)
	}
	if err := clientstore.Remove(p.path); err != nil {
		p.log.Warn("deleting the store of a bridge that refused this device", "err", err)
		return
	}
	p.log.Info("the bridge refused this device's key: its store is deleted")
}
