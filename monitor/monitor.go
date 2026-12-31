// Package monitor looks for webhooks that should have arrived or been processed, and weren't.
package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dhawalhost/hooknetic/models"
	"github.com/dhawalhost/hooknetic/providers"
	"github.com/dhawalhost/hooknetic/repository"
	"github.com/dhawalhost/hooknetic/utility"
)

type Monitor struct {
	Store         *repository.Store
	Vault         *utility.Vault
	Listers       map[string]providers.Lister
	RetentionDays int
	PollEvery     time.Duration
	// Grace gives a webhook time to arrive before it counts as missing.
	Grace   time.Duration
	Overlap time.Duration
}

func New(s *repository.Store, v *utility.Vault, days int) *Monitor {
	return &Monitor{Store: s, Vault: v, RetentionDays: days, PollEvery: 5 * time.Minute, Grace: 5 * time.Minute,
		Overlap: time.Hour, Listers: map[string]providers.Lister{"stripe": providers.NewStripe()}}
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
	return errors.Join(m.silence(ctx), m.Store.FlagUnconfirmed(ctx), m.poll(ctx), m.Store.Prune(ctx, m.RetentionDays))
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
	l, ok := m.Listers[s.Provider]
	if !ok {
		return fmt.Errorf("%s can't be polled", s.Provider)
	}
	key, err := m.Vault.Open(s.PollKeyEnc)
	if err != nil {
		return err
	}
	from, to := s.CreatedAt, time.Now().Add(-m.Grace)
	if s.PollCursor != nil {
		if c := s.PollCursor.Add(-m.Overlap); c.After(from) {
			from = c
		}
	}
	if !to.After(from) {
		return nil
	}
	listed, err := l.List(ctx, key, from, to)
	if err != nil {
		return err
	}
	if _, err := Reconcile(ctx, m.Store, s, listed); err != nil {
		return err
	}
	return m.Store.SetPollCursor(ctx, s.ID, to)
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
