// Package monitor looks for webhooks that should have arrived or been processed, and weren't.
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/models"
	"github.com/dhawalhost/hookento/providers"
	"github.com/dhawalhost/hookento/repository"
	"github.com/dhawalhost/hookento/transform"
	"github.com/dhawalhost/hookento/utility"
)

type Monitor struct {
	Store         *repository.Store
	Vault         *utility.Vault
	Connectors    map[string]providers.Connector
	PublicURL     string
	RetentionDays int
	PollEvery     time.Duration
	// Grace gives a webhook time to arrive before it counts as missing.
	Grace   time.Duration
	Overlap time.Duration
	// tried stops a failing provider from being called on every tick.
	tried map[string]time.Time
}

func New(s *repository.Store, v *utility.Vault, publicURL string, days int) *Monitor {
	return &Monitor{Store: s, Vault: v, PublicURL: publicURL, RetentionDays: days, tried: map[string]time.Time{}, PollEvery: 5 * time.Minute, Grace: 5 * time.Minute,
		Overlap: time.Hour, Connectors: providers.Connectors()}
}

func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
			slog.Error("monitor", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs every check once. Only one instance does so at a time.
func (m *Monitor) Tick(ctx context.Context) error {
	conn, err := m.Store.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var mine bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(727002)`).Scan(&mine); err != nil || !mine {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(727002)`)
	return errors.Join(m.silence(ctx), m.Store.FlagUnconfirmed(ctx), m.poll(ctx), m.study(ctx), m.Store.FlagLimits(ctx), m.Store.PruneAccounts(ctx), m.Store.Prune(ctx, m.RetentionDays))
}

func (m *Monitor) silence(ctx context.Context) error {
	quiet, err := m.Store.SilentSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range quiet {
		err = errors.Join(err, m.Store.OpenIssue(ctx, s.ProjectID, "source_silent", s.ID,
			fmt.Sprintf("%s has sent nothing for over %s. Check that its webhook subscription still exists.", s.Name, time.Duration(s.MaxSilenceSeconds)*time.Second)))
	}
	return err
}

func (m *Monitor) poll(ctx context.Context) error {
	list, err := m.Store.PolledSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range list {
		if s.PollCursor != nil && time.Since(*s.PollCursor) < m.PollEvery+m.Grace {
			continue
		}
		if time.Since(m.tried[s.ID]) < m.PollEvery {
			continue
		}
		m.tried[s.ID] = time.Now()
		// One source's bad key shouldn't stop the others.
		if perr := m.pollOne(ctx, s); perr != nil {
			slog.Warn("poll source", "source", s.ID, "error", perr)
			err = errors.Join(err, m.Store.OpenIssue(ctx, s.ProjectID, "poll_failed", s.ID, "Couldn't check for missed events: "+perr.Error()))
		} else {
			err = errors.Join(err, m.Store.ResolveIssue(ctx, s.ProjectID, "poll_failed", s.ID))
		}
	}
	return err
}

func (m *Monitor) pollOne(ctx context.Context, s models.Source) error {
	p, ok := m.Connectors[s.Provider]
	if !ok {
		return fmt.Errorf("%s can't be polled", s.Provider)
	}
	key, err := m.Vault.Open(s.PollKeyEnc)
	if err != nil {
		return err
	}
	c := providers.Conn{Key: key, Settings: s.Connection, IngestURL: m.PublicURL + "/in/" + s.Token,
		Expected: func(t string) bool { return repository.MatchType(s.ExpectedTypes, t) },
		Seen: func(ctx context.Context, prefix string, since time.Time) (map[string]time.Time, error) {
			return m.Store.ObjectVersions(ctx, s.ID, prefix, since)
		}}
	// A key may be allowed to do one of these and not the other, so neither blocks the other.
	types, err := m.subscription(ctx, s, p, c)
	if len(s.ExpectedTypes) == 0 && s.Provider == "stripe" {
		// Stripe lists the whole account's events, so narrow them to what it was asked to send.
		s.ExpectedTypes = types
	}
	return errors.Join(err, m.recover(ctx, s, p, c))
}

// subscription checks that the provider still intends to send webhooks here.
func (m *Monitor) subscription(ctx context.Context, s models.Source, p providers.Connector, c providers.Conn) ([]string, error) {
	sub, err := p.Subscription(ctx, c)
	if err != nil {
		return nil, err
	}
	var gone []string
	for _, t := range s.SubscribedTypes {
		if !slices.Contains(sub.Types, t) {
			gone = append(gone, t)
		}
	}
	detail := ""
	switch {
	case !sub.Found && sub.Partial && len(s.SubscribedTypes) == 0:
		return nil, nil // never visible to this key, so its absence says nothing
	case !sub.Found:
		detail = s.Name + " has no webhook pointing at this source. It was removed, or never set up. Create it again in " + s.Provider + "."
	case !sub.Active:
		detail = s.Name + "'s webhook is switched off in " + s.Provider + ". Turn it back on to keep receiving events."
	}
	if sub.Found && !slices.Equal(sub.Types, s.SubscribedTypes) {
		if len(gone) > 0 {
			// Raised once: dropping a type may be deliberate, so someone has to decide.
			if err := m.Store.OpenIssue(ctx, s.ProjectID, "subscription_types", s.ID, s.Name+" no longer sends "+strings.Join(gone, ", ")+"."); err != nil {
				return nil, err
			}
		}
		if err := m.Store.SetSubscribedTypes(ctx, s.ID, sub.Types); err != nil {
			return nil, err
		}
	}
	if detail != "" {
		return sub.Types, m.Store.OpenIssue(ctx, s.ProjectID, "subscription", s.ID, detail)
	}
	return sub.Types, m.Store.ResolveIssue(ctx, s.ProjectID, "subscription", s.ID)
}

func (m *Monitor) recover(ctx context.Context, s models.Source, p providers.Connector, c providers.Conn) error {
	from, to := s.CreatedAt, time.Now().Add(-m.Grace)
	if s.PollCursor != nil {
		if c := s.PollCursor.Add(-m.Overlap); c.After(from) {
			from = c
		}
	}
	if !to.After(from) {
		return nil
	}
	c.From, c.To = from, to
	listed, err := p.List(ctx, c)
	if err != nil {
		return err
	}
	if _, err := Reconcile(ctx, m.Store, s, listed); err != nil {
		return err
	}
	return m.Store.SetPollCursor(ctx, s.ID, to)
}

// study watches each source's payloads for fields that vanish or change type.
func (m *Monitor) study(ctx context.Context) error {
	sources, err := m.Store.AllSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		events, serr := m.Store.UnstudiedEvents(ctx, s, 200)
		if serr != nil {
			return errors.Join(err, serr)
		}
		if len(events) == 0 {
			continue
		}
		shapes, changes := map[string]*repository.Shape{}, map[string][]string{}
		for _, e := range events {
			fields := transform.Fields(e.Body)
			if len(fields) == 0 || e.Type == "orders/changed" {
				continue
			}
			sh := shapes[e.Type]
			if sh == nil {
				loaded, lerr := m.Store.Shape(ctx, s.ID, e.Type)
				if lerr != nil {
					return errors.Join(err, lerr)
				}
				sh = &loaded
				shapes[e.Type] = sh
			}
			changes[e.Type] = append(changes[e.Type], sh.Learn(fields)...)
		}
		for typ, list := range changes {
			if len(list) == 0 {
				continue
			}
			slices.Sort(list)
			list = slices.Compact(list)
			more := ""
			if len(list) > 5 {
				more = fmt.Sprintf(", and %d more", len(list)-5)
				list = list[:5]
			}
			err = errors.Join(err, m.Store.OpenIssue(ctx, s.ProjectID, "format_changed", s.ID+" "+typ, s.Name+" changed its "+typ+" payload: "+strings.Join(list, ", ")+more+"."))
		}
		err = errors.Join(err, m.Store.SaveShapes(ctx, s.ID, events[len(events)-1].ID, shapes))
	}
	return err
}

type Report struct {
	Checked     int      `json:"checked"`
	Missing     []string `json:"missing"`
	Recovered   []string `json:"recovered"`
	Unrecovered []string `json:"unrecovered"`
}

// Reconcile compares what the provider says it sent with what arrived. Missing events
// that come with a payload are queued as if they had just been received.
func Reconcile(ctx context.Context, st *repository.Store, s models.Source, listed []providers.Listed) (Report, error) {
	r := Report{Missing: []string{}, Recovered: []string{}, Unrecovered: []string{}}
	var ids []string
	for _, e := range listed {
		if repository.MatchType(s.ExpectedTypes, e.Type) {
			ids = append(ids, e.ID)
		}
	}
	r.Checked = len(ids)
	if len(ids) == 0 {
		return r, nil
	}
	missing, err := st.MissingExternalIDs(ctx, s, ids)
	if err != nil {
		return r, err
	}
	for _, e := range listed {
		if !missing[e.ID] {
			continue
		}
		delete(missing, e.ID)
		if e.Load != nil {
			if e.Payload, err = e.Load(ctx); err != nil {
				return r, err
			}
		}
		if len(e.Payload) == 0 || !json.Valid(e.Payload) {
			r.Missing, r.Unrecovered = append(r.Missing, e.ID), append(r.Unrecovered, e.ID)
			continue
		}
		id := e.ID
		res, err := st.Ingest(ctx, models.Event{ProjectID: s.ProjectID, SourceID: &s.ID, Type: e.Type, ExternalID: &id,
			ContentType: "application/json", Body: e.Payload, Recovered: true})
		if err != nil {
			return r, err
		}
		if !res.Duplicate { // it may have arrived while we were looking
			r.Missing, r.Recovered = append(r.Missing, e.ID), append(r.Recovered, e.ID)
		}
	}
	if len(r.Missing) > 0 {
		err = st.OpenIssue(ctx, s.ProjectID, "missed_events", s.ID,
			fmt.Sprintf("%d events never arrived from %s. %d were recovered, %d still need attention.", len(r.Missing), s.Name, len(r.Recovered), len(r.Unrecovered)))
	}
	return r, err
}
