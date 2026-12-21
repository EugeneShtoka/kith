//go:build gio

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"gioui.org/app"
	"gioui.org/widget/material"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/protoconv"
	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/daemon"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// offering kithd is a stand-in that owes langs and offers model, and records what it was
// asked to install.
type offeringKithd struct {
	backendv1connect.UnimplementedBackendServiceHandler
	langs domain.SpellSuggestion
	model domain.ModelSuggestion

	mu        sync.Mutex
	installed []string // "kind tag"
	notOwed   bool     // a detection asked without owed
}

func (k *offeringKithd) DetectLanguages(_ context.Context, r *connect.Request[v1.DetectLanguagesRequest]) (*connect.Response[v1.DetectLanguagesResponse], error) {
	k.mu.Lock()
	k.notOwed = k.notOwed || !r.Msg.GetOwed()
	k.mu.Unlock()
	return connect.NewResponse(protoconv.SpellSuggestionToProto(k.langs)), nil
}

func (k *offeringKithd) DetectModel(context.Context, *connect.Request[v1.DetectModelRequest]) (*connect.Response[v1.DetectModelResponse], error) {
	return connect.NewResponse(protoconv.ModelSuggestionToProto(k.model)), nil
}

func (k *offeringKithd) note(kind, tag string) {
	k.mu.Lock()
	k.installed = append(k.installed, kind+" "+tag)
	k.mu.Unlock()
}

func (k *offeringKithd) InstallDictionary(_ context.Context, r *connect.Request[v1.InstallDictionaryRequest]) (*connect.Response[v1.InstallDictionaryResponse], error) {
	k.note("dictionary", r.Msg.GetTag())
	return connect.NewResponse(&v1.InstallDictionaryResponse{}), nil
}

func (k *offeringKithd) InstallFrequencies(_ context.Context, r *connect.Request[v1.InstallFrequenciesRequest]) (*connect.Response[v1.InstallFrequenciesResponse], error) {
	k.note("frequencies", r.Msg.GetTag())
	return connect.NewResponse(&v1.InstallFrequenciesResponse{}), nil
}

func (k *offeringKithd) InstallModel(_ context.Context, r *connect.Request[v1.InstallModelRequest]) (*connect.Response[v1.InstallModelResponse], error) {
	k.note("model", r.Msg.GetTag())
	return connect.NewResponse(&v1.InstallModelResponse{}), nil
}

// offeringUI is a window on k whose device file holds device.
func offeringUI(t *testing.T, k *offeringKithd, device string) *ui {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(backendv1connect.NewBackendServiceHandler(k))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Minute}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	devicePath := filepath.Join(t.TempDir(), "device.toml")
	if err = os.WriteFile(devicePath, []byte(device), 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := readDevice(devicePath)
	if err != nil {
		t.Fatal(err)
	}
	dev.Keys.FillDefaults()
	u := &ui{w: new(app.Window), backend: daemon.NewRemote(path), devicePath: devicePath, th: material.NewTheme()}
	u.useSettings(palette{}, dev)
	return u
}

// shown is the offer on screen: its kind and each row as "tag ticked".
func shown(u *ui) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	p := u.offers.prompt
	if p == nil {
		return "none"
	}
	out := fmt.Sprint(p.kind)
	for _, r := range p.rows {
		out += fmt.Sprintf(" %s:%v", r.tag, r.tick.Value)
	}
	return out
}

// accept answers the offer shown as the Install button does, each row ticked as tick says.
func accept(t *testing.T, u *ui, tick map[string]bool) {
	t.Helper()
	u.mu.Lock()
	p := u.offers.prompt
	u.offers.prompt = nil
	u.mu.Unlock()
	var ticked, declined []string
	for _, r := range p.rows {
		if tick[r.tag] {
			ticked = append(ticked, r.tag)
		} else {
			declined = append(declined, r.tag)
		}
	}
	u.acceptOffer(t.Context(), p, ticked, declined)
}

// The chain, as the desktop's: dictionaries not turned down, then word counts (only the
// recommended ticked), then the model, once. What is ticked is installed, what is not is
// turned down in device.toml, and only what kithd owes is asked for.
func TestTheOffersChainAndRememberWhatWasTurnedDown(t *testing.T) {
	k := &offeringKithd{
		langs: domain.SpellSuggestion{
			Candidates:  []domain.LanguageCandidate{{Tag: "en_US", Script: "Latin"}, {Tag: "uk_UA", Script: "Cyrillic"}, {Tag: "he_IL", Script: "Hebrew"}},
			Frequencies: []domain.FrequencyCandidate{{Tag: "uk_UA", Recommended: true}, {Tag: "en_US"}},
		},
		model: domain.ModelSuggestion{Offer: true, Candidate: domain.ModelCandidate{Tag: "smollm2-360m", Name: "SmolLM2"}},
	}
	u := offeringUI(t, k, "[spell]\ndeclined = [\"en_US\"]\n")
	u.startOffers(t.Context())
	if got := shown(u); got != fmt.Sprint(offerDictionaries)+" uk_UA:true he_IL:true" {
		t.Fatalf("first offer %s", got)
	}
	u.startOffers(t.Context()) // once a window
	accept(t, u, map[string]bool{"uk_UA": true})
	if got := shown(u); got != fmt.Sprint(offerFrequencies)+" uk_UA:true en_US:false" {
		t.Fatalf("second offer %s", got)
	}
	accept(t, u, map[string]bool{"uk_UA": true})
	if got := shown(u); got != fmt.Sprint(offerModel)+" smollm2-360m:true" {
		t.Fatalf("third offer %s", got)
	}
	accept(t, u, nil)
	if got := shown(u); got != "none" {
		t.Errorf("after the model: %s", got)
	}

	dev, err := readDevice(u.devicePath)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(dev.Spell.Declined, dev.Spell.FrequenciesDeclined, dev.Complete.Model.Declined) != "[en_US he_IL] [en_US] true" {
		t.Errorf("device.toml turns down %v, %v, model %v", dev.Spell.Declined, dev.Spell.FrequenciesDeclined, dev.Complete.Model.Declined)
	}
	if !u.completeConf.Model.Declined || !u.device.Spell.SpellDeclined("he_IL") {
		t.Errorf("the window still offers what was turned down: %+v", u.device.Spell)
	}
	u.offers.modelAsked = false
	u.offerModel(t.Context())
	if got := shown(u); got != "none" {
		t.Errorf("a declined model offered again: %s", got)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		k.mu.Lock()
		installed := slices.Clone(k.installed)
		notOwed := k.notOwed
		k.mu.Unlock()
		slices.Sort(installed)
		if fmt.Sprint(installed) == "[dictionary uk_UA frequencies uk_UA]" {
			if notOwed {
				t.Error("the window detected what kithd did not owe: every cached message read")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("installed %v", installed)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A refusal is added to what the device file holds now: another writer's refusals since
// this window read it are kept.
func TestATurnedDownRowKeepsAnotherWritersRefusals(t *testing.T) {
	u := offeringUI(t, &offeringKithd{}, "")
	if _, err := config.UpdateDevice(u.devicePath, config.Device{}, config.Device{Spell: config.DeviceSpell{Declined: []string{"de_DE"}}}); err != nil {
		t.Fatal(err)
	}
	if err := u.decline(offerDictionaries, []string{"fr_FR", "de_DE"}); err != nil {
		t.Fatal(err)
	}
	dev, err := readDevice(u.devicePath)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(dev.Spell.Declined) != "[de_DE fr_FR]" {
		t.Errorf("declined %v, want the other writer's de_DE kept, once, and fr_FR", dev.Spell.Declined)
	}
}

// With nothing to check spelling with, the window says what to install, once, and offers
// the model.
func TestNoEngineSaysWhatToInstallAndOffersTheModel(t *testing.T) {
	k := &offeringKithd{
		langs: domain.SpellSuggestion{Why: "install hunspell\nthen restart kithd"},
		model: domain.ModelSuggestion{Offer: true, Candidate: domain.ModelCandidate{Tag: "smollm2-360m"}},
	}
	u := offeringUI(t, k, "")
	u.startOffers(t.Context())
	if u.note != "install hunspell" || shown(u) != fmt.Sprint(offerModel)+" smollm2-360m:true" {
		t.Errorf("note %q, offer %s", u.note, shown(u))
	}
}

// Find dictionaries (the settings page's) reads what you write now, not only when kithd
// owes it: it offers what is not turned down, and says so when there is nothing to offer.
func TestFindDictionariesAsksNowAndSaysWhenThereIsNothing(t *testing.T) {
	k := &offeringKithd{langs: domain.SpellSuggestion{Candidates: []domain.LanguageCandidate{{Tag: "uk_UA", Script: "Cyrillic"}}}}
	u := offeringUI(t, k, "")
	u.offerLanguages(t.Context(), true)
	k.mu.Lock()
	notOwed := k.notOwed
	k.mu.Unlock()
	if got := shown(u); !notOwed || got != fmt.Sprint(offerDictionaries)+" uk_UA:true" {
		t.Fatalf("asked without owed %v, offer %s", notOwed, got)
	}
	u.offers.prompt = nil
	k.langs = domain.SpellSuggestion{}
	u.offerLanguages(t.Context(), true)
	if shown(u) != "none" || u.note != "No dictionaries or word counts to offer for what you write" {
		t.Fatalf("nothing to offer: %s, said %q", shown(u), u.note)
	}
}
