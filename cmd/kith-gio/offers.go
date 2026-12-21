//go:build gio

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// The one-time offers, as the desktop's (offers.ts, Offer.tsx) and the TUI's, in their
// order: the spelling dictionaries this person's own writing needs (DetectLanguages,
// from the cache), then the word counts that catch a typo that is also a word, then the
// local completion model (DetectModel), once a window. Detecting reads every cached
// message, so the window asks kithd only for what it owes (OwedLanguages): once the
// rooms are first read, and when kithd says it owes one (CHANGE_LANGUAGES). Each offer is
// rows, all ticked but word counts kithd does not recommend: what is ticked is installed
// (kithd checks each against its pinned hash), what is unticked is turned down for good
// in device.toml ([spell] declined, frequencies_declined, [complete.model] declined).
// "Not now" ends the offers until the window starts again. A failure to ask is not news.
// kithd's warning about a backups folder that does not keep them is shown the same way
// once no offer is: Close until the window starts again, "Don't warn again" for good.
// shortcut: no way to ask for the dictionaries now (the desktop's Settings → Spelling,
// the TUI's :dictionaries); it comes with the settings page.

type offerKind int

const (
	offerDictionaries offerKind = iota
	offerFrequencies
	offerModel
)

var offerTitles = map[offerKind]string{
	offerDictionaries: "Install spelling dictionaries for what you write?",
	offerFrequencies:  "Install word counts, so typos that are also words get caught?",
	offerModel:        "Install the completion model, to run on this machine?",
}

// offerRow is one thing an offer installs, ticked to install it.
type offerRow struct {
	tag, detail string
	tick        widget.Bool
}

// offerPrompt is the offer on screen.
type offerPrompt struct {
	kind offerKind
	rows []*offerRow
}

// offering is the window's offers: the one shown, and where the chain is.
type offering struct {
	prompt      *offerPrompt
	started     bool // the start's offer was made
	modelAsked  bool // once a window, however often the dictionaries are offered
	frequencies []domain.FrequencyCandidate
	install     widget.Clickable
	notNow      widget.Clickable
	shade, card widget.Clickable

	backupDir, backupWhy string
	backupClosed         map[string]bool // folders closed until the window starts again
	backupNever          widget.Clickable
	backupClose          widget.Clickable
}

func mb(bytes int64) float64 { return float64(bytes) / (1 << 20) }

// firstLine is what a note shows of a long answer.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func frequencyDetail(c domain.FrequencyCandidate) string {
	out := fmt.Sprintf("%s · %.0f%% of what you write", c.Script, 100*c.Share)
	if c.Accepts > 0 {
		out += fmt.Sprintf(" · dictionary accepts %.0f%% of 3-letter strings", 100*c.Accepts)
	}
	return out + fmt.Sprintf(" · %.1f MB → %.1f MB kept", mb(c.Bytes), mb(c.Disk))
}

// installedNote is what the window says once a kind's downloads ended.
func installedNote(kind offerKind, done, failed []string) string {
	d, f := strings.Join(done, ", "), strings.Join(failed, ", ")
	switch {
	case kind == offerFrequencies && len(failed) > 0 && len(done) > 0:
		return "Word counts installed for " + d + "; " + f + " could not be verified"
	case kind == offerFrequencies && len(failed) > 0:
		return "Word counts for " + f + " could not be verified and were not installed"
	case kind == offerFrequencies:
		return "Word counts installed for " + d + " — rare words are now checked"
	case len(failed) > 0 && len(done) > 0:
		return "Installed " + d + "; " + f + " could not be verified and were not installed"
	case len(failed) > 0:
		return f + " could not be verified and were not installed"
	}
	return "Installed " + d + " — spellcheck is ready"
}

// startOffers makes the offers once the rooms are first read, so the cache has words to
// count.
func (u *ui) startOffers(ctx context.Context) {
	u.mu.Lock()
	started := u.offers.started
	u.offers.started = true
	u.mu.Unlock()
	if !started {
		u.offerLanguages(ctx, false)
	}
}

// offerLanguages makes the dictionary offer: the one kithd owes, if it owes one, or
// (asked, the settings page's Find dictionaries) one for what you write read now, saying
// so when there is nothing to offer.
func (u *ui) offerLanguages(ctx context.Context, asked bool) {
	detect := u.backend.OwedLanguages
	if asked {
		detect = u.backend.DetectLanguages
	}
	langs, err := detect(ctx)
	switch {
	case err != nil && asked:
		u.say("Could not read what you write: " + firstLine(err.Error()))
		return
	case err != nil:
		log.Printf("owed languages: %v", err) // unasked for, so not news
		return
	}
	if langs.Why != "" {
		u.say(firstLine(langs.Why)) // nothing to check with: say what to install, once
		u.offerModel(ctx)
		return
	}
	u.mu.Lock()
	u.offers.frequencies = langs.Frequencies
	var rows []*offerRow
	for _, c := range langs.Candidates {
		if !u.device.Spell.SpellDeclined(c.Tag) {
			rows = append(rows, &offerRow{
				tag: c.Tag, detail: fmt.Sprintf("%s · %.0f%% of what you write · %.1f MB", c.Script, 100*c.Share, mb(c.Bytes)),
				tick: widget.Bool{Value: true},
			})
		}
	}
	u.mu.Unlock()
	if len(rows) == 0 {
		u.offerFrequencies(ctx)
		u.mu.Lock()
		none := u.offers.prompt == nil || u.offers.prompt.kind != offerFrequencies
		u.mu.Unlock()
		if asked && none {
			u.say("No dictionaries or word counts to offer for what you write")
		}
		return
	}
	u.showOffer(offerDictionaries, rows)
}

func (u *ui) offerFrequencies(ctx context.Context) {
	u.mu.Lock()
	var rows []*offerRow
	for _, c := range u.offers.frequencies {
		if !u.device.Spell.FrequenciesDeclinedFor(c.Tag) {
			// Only a recommended row is ticked: for some languages the download outweighs
			// how often the check would fire.
			rows = append(rows, &offerRow{tag: c.Tag, detail: frequencyDetail(c), tick: widget.Bool{Value: c.Recommended}})
		}
	}
	u.mu.Unlock()
	if len(rows) == 0 {
		u.offerModel(ctx)
		return
	}
	u.showOffer(offerFrequencies, rows)
}

func (u *ui) offerModel(ctx context.Context) {
	u.mu.Lock()
	skip := u.offers.modelAsked || !u.completeConf.CompleteEnabled() || u.completeConf.Model.Declined
	u.offers.modelAsked = true
	u.mu.Unlock()
	if skip {
		return
	}
	found, err := u.backend.DetectModel(ctx)
	switch {
	case err != nil:
		log.Printf("detect model: %v", err)
	case found.Why != "":
		u.say(firstLine(found.Why)) // llama.cpp is missing: say what to install, once
	case found.Offer:
		c := found.Candidate
		u.showOffer(offerModel, []*offerRow{{
			tag: c.Tag,
			detail: fmt.Sprintf("%s · finishes the word you were about to type %.0f%% of the time, in ~20ms · %.0f MB · runs here, over no network",
				c.Name, 100*c.Recall, mb(c.Bytes)),
			tick: widget.Bool{Value: true},
		}})
	}
}

func (u *ui) showOffer(kind offerKind, rows []*offerRow) {
	u.mu.Lock()
	u.offers.prompt = &offerPrompt{kind: kind, rows: rows}
	u.mu.Unlock()
	u.w.Invalidate()
}

// acceptOffer installs shown's ticked rows, turns down the rest for good, and makes the
// next offer.
func (u *ui) acceptOffer(ctx context.Context, shown *offerPrompt, ticked, declined []string) {
	if len(declined) > 0 {
		if err := u.decline(shown.kind, declined); err != nil {
			u.say("Could not keep what was turned down: " + err.Error())
		}
	}
	switch {
	case shown.kind == offerModel:
		if len(declined) == 0 && len(ticked) > 0 {
			u.say("Fetching the completion model — it will start answering when it lands")
			if err := u.backend.InstallModel(ctx, ticked[0]); err != nil {
				u.say("The completion model was not installed: " + firstLine(err.Error()))
			} else {
				u.say("Completion model installed — your words are finished on this machine now")
			}
		}
		return
	case len(ticked) > 0:
		go u.installEach(ctx, shown.kind, ticked)
	}
	if shown.kind == offerDictionaries {
		u.offerFrequencies(ctx)
	} else {
		u.offerModel(ctx)
	}
}

// installEach installs tags one by one and says how it ended: a checksum that does not
// match is a refusal, not a retry.
func (u *ui) installEach(ctx context.Context, kind offerKind, tags []string) {
	install, what := u.backend.InstallDictionary, ""
	if kind == offerFrequencies {
		install, what = u.backend.InstallFrequencies, "word counts for "
	}
	u.say("Fetching " + what + strings.Join(tags, ", "))
	var done, failed []string
	for _, tag := range tags {
		if err := install(ctx, tag); err != nil {
			log.Printf("install %s: %v", tag, err)
			failed = append(failed, tag)
		} else {
			done = append(done, tag)
		}
	}
	u.say(installedNote(kind, done, failed))
}

// decline adds tags to what the device file turns down now (another writer's refusals
// kept), and takes the file as it then is.
func (u *ui) decline(kind offerKind, tags []string) error {
	add := func(list []string) []string {
		out := slices.Clone(list)
		for _, tag := range tags {
			if !slices.Contains(out, tag) {
				out = append(out, tag)
			}
		}
		return out
	}
	for {
		_, at, err := config.ReadDevice(u.devicePath)
		if err != nil {
			return fmt.Errorf("read the device file: %w", err)
		}
		written, _, err := config.UpdateDeviceAt(u.devicePath, at, func(file config.Device) (config.Device, error) {
			switch kind {
			case offerDictionaries:
				file.Spell.Declined = add(file.Spell.Declined)
			case offerFrequencies:
				file.Spell.FrequenciesDeclined = add(file.Spell.FrequenciesDeclined)
			case offerModel:
				file.Complete.Model.Declined = true
			}
			return file, nil
		})
		if errors.Is(err, config.ErrDeviceChanged) {
			continue // written meanwhile: added to what it holds now
		}
		if err != nil {
			return fmt.Errorf("write the device file: %w", err)
		}
		written.Keys.FillDefaults()
		u.mu.Lock()
		u.useSettings(u.pal, written)
		u.mu.Unlock()
		u.w.Invalidate()
		return nil
	}
}

// readBackupWarning reads kithd's warning about the backups folder.
func (u *ui) readBackupWarning(ctx context.Context) {
	dir, why, err := u.backend.BackupWarning(ctx)
	if err != nil {
		log.Printf("backup warning: %v", err)
		return
	}
	u.mu.Lock()
	u.offers.backupDir, u.offers.backupWhy = dir, why
	u.mu.Unlock()
	u.w.Invalidate()
}

// layoutOffers draws the offer shown, else the backup warning, and takes their clicks.
func (u *ui) layoutOffers(ctx context.Context, gtx C) {
	o := &u.offers
	if p := o.prompt; p != nil {
		u.offerClicks(ctx, gtx, p)
	}
	if o.prompt != nil {
		u.layoutOfferCard(gtx, o.prompt)
		return
	}
	u.layoutBackupWarning(ctx, gtx)
}

// offerClicks takes p's buttons: Not now puts it away, Install answers it.
func (u *ui) offerClicks(ctx context.Context, gtx C, p *offerPrompt) {
	o := &u.offers
	if o.notNow.Clicked(gtx) {
		o.prompt = nil // and the ones after it, until the window starts again
	}
	if o.install.Clicked(gtx) {
		var ticked, declined []string
		for _, r := range p.rows {
			if r.tick.Value {
				ticked = append(ticked, r.tag)
			} else {
				declined = append(declined, r.tag)
			}
		}
		o.prompt = nil
		go u.acceptOffer(ctx, p, ticked, declined)
	}
}

// layoutBackupWarning is kithd's warning about the backups folder, until it is closed.
func (u *ui) layoutBackupWarning(ctx context.Context, gtx C) {
	o := &u.offers
	if o.backupWhy == "" || o.backupClosed[o.backupDir] {
		return
	}
	never := o.backupNever.Clicked(gtx)
	if never || o.backupClose.Clicked(gtx) {
		if o.backupClosed == nil {
			o.backupClosed = map[string]bool{}
		}
		o.backupClosed[o.backupDir] = true
		if dir := o.backupDir; never {
			go func() {
				if err := u.backend.DismissBackupWarning(ctx, dir); err != nil {
					u.say("The warning was not put away: " + err.Error())
				}
			}()
		}
		return
	}
	u.layoutCard(gtx, &o.shade, &o.card, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(material.H6(u.th, "Backups in this folder do not last").Layout), gap(8),
			layout.Rigid(material.Body1(u.th, o.backupWhy).Layout), gap(10),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return u.button(gtx, &o.backupNever, "Don't warn again", true, false) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
					layout.Rigid(func(gtx C) D { return u.button(gtx, &o.backupClose, "Close", true, true) }))
			}))
	})
}

// layoutOfferCard is an offer: its rows to tick, and Not now / Install.
func (u *ui) layoutOfferCard(gtx C, p *offerPrompt) {
	o := &u.offers
	ticked := slices.ContainsFunc(p.rows, func(r *offerRow) bool { return r.tick.Value })
	install := "Done"
	if ticked {
		install = "Install"
	}
	u.layoutCard(gtx, &o.shade, &o.card, func(gtx C) D {
		rows := []layout.FlexChild{layout.Rigid(material.H6(u.th, offerTitles[p.kind]).Layout), gap(8)}
		for _, r := range p.rows {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
					layout.Rigid(material.CheckBox(u.th, &r.tick, r.tag).Layout),
					layout.Flexed(1, func(gtx C) D {
						l := material.Body2(u.th, "  "+r.detail)
						l.Color = u.pal.muted
						return l.Layout(gtx)
					}))
			}))
		}
		note := material.Caption(u.th, "Unticked, a row is not offered again (device.toml).")
		note.Color = u.pal.muted
		rows = append(rows, gap(6), layout.Rigid(note.Layout), gap(10), layout.Rigid(func(gtx C) D {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return u.button(gtx, &o.notNow, "Not now", true, false) }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				layout.Rigid(func(gtx C) D { return u.button(gtx, &o.install, install, true, true) }))
		}))
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
}
