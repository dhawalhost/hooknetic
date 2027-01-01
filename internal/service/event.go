package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/license"
)

// EventStore is what Events needs from storage.
type EventStore interface {
	Ingest(ctx context.Context, ev domain.Event) (domain.Ingested, error)
	Events(ctx context.Context, project, source, customer, typ, before string, limit int) ([]domain.Event, error)
	EventsAfter(ctx context.Context, project, source, customer, after string, limit int) ([]domain.Event, error)
	Event(ctx context.Context, project, id string) (domain.Event, error)
	DeliveryCounts(ctx context.Context, events []string) (map[string]map[string]int, error)
	Deliveries(ctx context.Context, project, event, endpoint, status, before string, limit int) ([]domain.Delivery, error)
	DeliveryForCustomer(ctx context.Context, project, customer, id string) (domain.Delivery, error)
	EventAttempts(ctx context.Context, project, event string) ([]domain.Attempt, error)
	Replay(ctx context.Context, project, id string) error
	BulkReplay(ctx context.Context, project string, f domain.ReplayFilter) (int64, error)
	Confirm(ctx context.Context, delivery string) error
	Stats(ctx context.Context, project string) (map[string]int64, error)
	Usage(ctx context.Context, project string) (domain.Usage, error)
	SentThisMonth(ctx context.Context) (int64, error)
}

// Verifier checks the signature on a link.
type Verifier interface{ Verify(s, sig string) bool }

// Licence reports whether sending is capped.
type Licence interface{ Limited(now time.Time) bool }

// Events sends events and shows what happened to them.
type Events struct {
	store   EventStore
	links   Verifier
	licence Licence
}

// NewEvents returns an Events service.
func NewEvents(s EventStore, v Verifier, l Licence) *Events { return &Events{s, v, l} }

// NewEvent is an event to send to a customer.
type NewEvent struct {
	ID       string          `json:"id"`
	Customer string          `json:"customer" validate:"required"`
	Type     string          `json:"type" validate:"required"`
	Data     json.RawMessage `json:"data" validate:"required"`
}

// Send stores an event and queues it for the customer's endpoints. An ID makes it idempotent.
func (s *Events) Send(ctx context.Context, project string, n NewEvent) (domain.Ingested, error) {
	if n.Customer == domain.AlertsCustomer {
		return domain.Ingested{}, domain.Invalid(domain.AlertsCustomer + " is reserved")
	}
	u, err := s.store.Usage(ctx, project)
	if err != nil {
		return domain.Ingested{}, err
	}
	if u.Over() {
		return domain.Ingested{}, domain.ErrMonthlyLimit
	}
	if s.licence.Limited(time.Now()) {
		sent, err := s.store.SentThisMonth(ctx)
		if err != nil {
			return domain.Ingested{}, err
		}
		if sent >= license.TrialSends {
			return domain.Ingested{}, domain.ErrUnlicensed
		}
	}
	body, err := domain.Envelope(n.Type, n.Data)
	if err != nil {
		return domain.Ingested{}, err
	}
	ev := domain.Event{ProjectID: project, Customer: n.Customer, Type: n.Type, ContentType: "application/json", Body: body}
	if n.ID != "" {
		ev.ExternalID = &n.ID
	}
	return s.store.Ingest(ctx, ev)
}

// EventQuery narrows a list of events.
type EventQuery struct {
	Source, Customer, Type, Before string
	After                          *string // oldest first from here, for clients that follow along
	Limit                          int
}

// List returns events, newest first unless After is set.
func (s *Events) List(ctx context.Context, project string, q EventQuery) ([]domain.Event, error) {
	if q.After != nil {
		return s.store.EventsAfter(ctx, project, q.Source, q.Customer, *q.After, q.Limit)
	}
	list, err := s.store.Events(ctx, project, q.Source, q.Customer, q.Type, q.Before, q.Limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	counts, err := s.store.DeliveryCounts(ctx, ids)
	for i := range list {
		list[i].Deliveries = counts[list[i].ID]
	}
	return list, err
}

// Detail is an event with its whole history.
type Detail struct {
	Event      domain.Event      `json:"event"`
	Body       any               `json:"body"`
	RawBody    []byte            `json:"body_base64"`
	Deliveries []domain.Delivery `json:"deliveries"`
	Attempts   []domain.Attempt  `json:"attempts"`
}

// Get returns one event. A customer, when given, must be the one it was sent to.
func (s *Events) Get(ctx context.Context, project, customer, id string) (d Detail, err error) {
	if d.Event, err = s.store.Event(ctx, project, id); err != nil {
		return d, err
	}
	if customer != "" && d.Event.Customer != customer {
		return Detail{}, domain.ErrNotFound
	}
	d.RawBody, d.Body = d.Event.Body, string(d.Event.Body)
	if json.Valid(d.Event.Body) {
		d.Body = json.RawMessage(d.Event.Body)
	}
	if d.Deliveries, err = s.store.Deliveries(ctx, project, id, "", "", "", 200); err != nil {
		return d, err
	}
	d.Attempts, err = s.store.EventAttempts(ctx, project, id)
	return d, err
}

// Deliveries lists deliveries, newest first.
func (s *Events) Deliveries(ctx context.Context, project, event, endpoint, status, before string, limit int) ([]domain.Delivery, error) {
	return s.store.Deliveries(ctx, project, event, endpoint, status, before, limit)
}

// Replay sends one delivery again. A customer, when given, must own its endpoint.
func (s *Events) Replay(ctx context.Context, project, customer, delivery string) error {
	if customer != "" {
		if _, err := s.store.DeliveryForCustomer(ctx, project, customer, delivery); err != nil {
			return err
		}
	}
	return s.store.Replay(ctx, project, delivery)
}

// BulkReplay sends every matching delivery again.
func (s *Events) BulkReplay(ctx context.Context, project string, f domain.ReplayFilter) (int64, error) {
	return s.store.BulkReplay(ctx, project, f)
}

// Confirm records that a receiver finished processing. The link's signature is its only key.
func (s *Events) Confirm(ctx context.Context, delivery, sig string) error {
	if !s.links.Verify(delivery, sig) {
		return domain.ErrNotFound
	}
	return s.store.Confirm(ctx, delivery)
}

// Stats counts the last day's deliveries by status.
func (s *Events) Stats(ctx context.Context, project string) (map[string]int64, error) {
	return s.store.Stats(ctx, project)
}
