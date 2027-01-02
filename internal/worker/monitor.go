package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
	"github.com/dhawalhost/hookento/internal/service"
	"github.com/dhawalhost/hookento/internal/transform"
)

// MonitorStore is what the Monitor needs from storage.
type MonitorStore interface {
	// Exclusive runs f unless another instance is already running it.
	Exclusive(ctx context.Context, f func(context.Context) error) error
	SilentSources(ctx context.Context) ([]domain.Source, error)
	PolledSources(ctx context.Context) ([]domain.Source, error)
	AllSources(ctx context.Context) ([]domain.Source, error)
	SetPollCursor(ctx context.Context, source string, t time.Time) error
	SetSubscribedTypes(ctx context.Context, source string, types []string) error
	ObjectVersions(ctx context.Context, source, typePrefix string, since time.Time) (map[string]time.Time, error)
	UnstudiedEvents(ctx context.Context, s domain.Source, limit int) ([]domain.Event, error)
	Shape(ctx context.Context, source, typ string) (domain.Shape, error)
	SaveShapes(ctx context.Context, source, cursor string, shapes map[string]*domain.Shape) error
	FlagUnconfirmed(ctx context.Context) ([]domain.Unconfirmed, error)
	ProjectsAtLimit(ctx context.Context) ([]string, error)
	Prune(ctx context.Context, days int) error
	PruneAccounts(ctx context.Context) error
}

// Recoverer compares a sender's list with what arrived and queues what's missing.
type Recoverer interface {
	Recover(ctx context.Context, s domain.Source, listed []provider.Listed) (service.Report, error)
}

// Monitor looks for webhooks that should have arrived or been processed, and weren't.
type Monitor struct {
	store         MonitorStore
	sources       Recoverer
	issues        Issues
	vault         Vault
	publicURL     string
	retentionDays int
	log           *zap.Logger
	Connectors    map[string]provider.Connector
	PollEvery     time.Duration
	// Grace gives a webhook time to arrive before it counts as missing.
	Grace   time.Duration
	Overlap time.Duration
	// tried stops a failing provider from being called on every tick.
	tried map[string]time.Time
}

// NewMonitor returns a Monitor.
func NewMonitor(s MonitorStore, r Recoverer, i Issues, v Vault, c map[string]provider.Connector, publicURL string, retentionDays int, log *zap.Logger) *Monitor {
	return &Monitor{store: s, sources: r, issues: i, vault: v, Connectors: c, publicURL: publicURL, retentionDays: retentionDays, log: log,
		tried: map[string]time.Time{}, PollEvery: 5 * time.Minute, Grace: 5 * time.Minute, Overlap: time.Hour}
}

// Run checks every 30 seconds until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := m.Tick(ctx); err != nil && ctx.Err() == nil {
			m.log.Error("monitor", zap.Error(err))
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
	return m.store.Exclusive(ctx, func(ctx context.Context) error {
		return errors.Join(m.silence(ctx), m.unconfirmed(ctx), m.poll(ctx), m.study(ctx), m.limits(ctx),
			m.store.PruneAccounts(ctx), m.store.Prune(ctx, m.retentionDays))
	})
}

func (m *Monitor) unconfirmed(ctx context.Context) error {
	hits, err := m.store.FlagUnconfirmed(ctx)
	for _, h := range hits {
		err = errors.Join(err, m.issues.Open(ctx, h.ProjectID, "unconfirmed", h.EndpointID,
			fmt.Sprintf("%d accepted deliveries were never confirmed as processed.", h.Count)))
	}
	return err
}

// limits warns projects that used up their month. Receiving carries on regardless:
// a webhook turned away is a webhook lost.
func (m *Monitor) limits(ctx context.Context) error {
	ids, err := m.store.ProjectsAtLimit(ctx)
	for _, id := range ids {
		err = errors.Join(err, m.issues.Open(ctx, id, "limit_reached", id, "This month's event limit is used up. Sending is blocked until next month or a higher limit. Received webhooks are still accepted."))
	}
	return err
}

func (m *Monitor) silence(ctx context.Context) error {
	quiet, err := m.store.SilentSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range quiet {
		err = errors.Join(err, m.issues.Open(ctx, s.ProjectID, "source_silent", s.ID,
			fmt.Sprintf("%s has sent nothing for over %s. Check that its webhook subscription still exists.", s.Name, time.Duration(s.MaxSilenceSeconds)*time.Second)))
	}
	return err
}

func (m *Monitor) poll(ctx context.Context) error {
	list, err := m.store.PolledSources(ctx)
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
			m.log.Warn("poll source", zap.String("source", s.ID), zap.Error(perr))
			err = errors.Join(err, m.issues.Open(ctx, s.ProjectID, "poll_failed", s.ID, "Couldn't check for missed events: "+perr.Error()))
		} else {
			err = errors.Join(err, m.issues.Resolve(ctx, s.ProjectID, "poll_failed", s.ID))
		}
	}
	return err
}

func (m *Monitor) pollOne(ctx context.Context, s domain.Source) error {
	p, ok := m.Connectors[s.Provider]
	if !ok {
		return fmt.Errorf("%s can't be polled", s.Provider)
	}
	key, err := m.vault.Open(s.PollKeyEnc)
	if err != nil {
		return err
	}
	c := provider.Conn{Key: key, Settings: s.Connection, IngestURL: m.publicURL + "/in/" + s.Token,
		Expected: func(t string) bool { return domain.MatchType(s.ExpectedTypes, t) },
		Seen: func(ctx context.Context, prefix string, since time.Time) (map[string]time.Time, error) {
			return m.store.ObjectVersions(ctx, s.ID, prefix, since)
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
func (m *Monitor) subscription(ctx context.Context, s domain.Source, p provider.Connector, c provider.Conn) ([]string, error) {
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
			if err := m.issues.Open(ctx, s.ProjectID, "subscription_types", s.ID, s.Name+" no longer sends "+strings.Join(gone, ", ")+"."); err != nil {
				return nil, err
			}
		}
		if err := m.store.SetSubscribedTypes(ctx, s.ID, sub.Types); err != nil {
			return nil, err
		}
	}
	if detail != "" {
		return sub.Types, m.issues.Open(ctx, s.ProjectID, "subscription", s.ID, detail)
	}
	return sub.Types, m.issues.Resolve(ctx, s.ProjectID, "subscription", s.ID)
}

func (m *Monitor) recover(ctx context.Context, s domain.Source, p provider.Connector, c provider.Conn) error {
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
	if _, err := m.sources.Recover(ctx, s, listed); err != nil {
		return err
	}
	return m.store.SetPollCursor(ctx, s.ID, to)
}

// study watches each source's payloads for fields that vanish or change type.
func (m *Monitor) study(ctx context.Context) error {
	sources, err := m.store.AllSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range sources {
		events, serr := m.store.UnstudiedEvents(ctx, s, 200)
		if serr != nil {
			return errors.Join(err, serr)
		}
		if len(events) == 0 {
			continue
		}
		shapes, changes := map[string]*domain.Shape{}, map[string][]string{}
		for _, e := range events {
			fields := transform.Fields(e.Body)
			if len(fields) == 0 || e.Type == "orders/changed" {
				continue
			}
			sh := shapes[e.Type]
			if sh == nil {
				loaded, lerr := m.store.Shape(ctx, s.ID, e.Type)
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
			err = errors.Join(err, m.issues.Open(ctx, s.ProjectID, "format_changed", s.ID+" "+typ, s.Name+" changed its "+typ+" payload: "+strings.Join(list, ", ")+more+"."))
		}
		err = errors.Join(err, m.store.SaveShapes(ctx, s.ID, events[len(events)-1].ID, shapes))
	}
	return err
}
