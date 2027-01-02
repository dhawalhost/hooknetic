package service

import (
	"context"
	"net/url"

	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/security"
	"github.com/dhawalhost/hookento/internal/transform"
)

// EndpointStore is what Endpoints needs from storage.
type EndpointStore interface {
	Source(ctx context.Context, project, id string) (domain.Source, error)
	CreateEndpoint(ctx context.Context, e domain.Endpoint, secretEnc []byte) (domain.Endpoint, error)
	Endpoints(ctx context.Context, project, customer, source string) ([]domain.Endpoint, error)
	Endpoint(ctx context.Context, project, id string) (domain.Endpoint, error)
	UpdateEndpoint(ctx context.Context, e domain.Endpoint) (domain.Endpoint, error)
	DeleteEndpoint(ctx context.Context, project, id string) error
	RotateSecret(ctx context.Context, project, id string, enc []byte) error
}

// Endpoints manages the URLs that events are delivered to.
type Endpoints struct {
	store     EndpointStore
	secrets   Secrets
	allowHTTP bool
}

// NewEndpoints returns an Endpoints service. allowHTTP is for local development.
func NewEndpoints(s EndpointStore, v Secrets, allowHTTP bool) *Endpoints {
	return &Endpoints{s, v, allowHTTP}
}

// EndpointInput holds the settings that can be changed. Nil leaves one as it is.
type EndpointInput struct {
	URL                  *string              `json:"url"`
	EventTypes           *[]string            `json:"event_types"`
	Filter               *map[string][]string `json:"filter"`
	Ordered              *bool                `json:"ordered"`
	RatePerSecond        *int                 `json:"rate_per_second" validate:"omitempty,min=0,max=10000"`
	MaxAttempts          *int                 `json:"max_attempts" validate:"omitempty,min=1,max=30"`
	TimeoutSeconds       *int                 `json:"timeout_seconds" validate:"omitempty,min=1,max=30"`
	ConfirmWithinSeconds *int                 `json:"confirm_within_seconds" validate:"omitempty,min=0,max=604800"`
	Template             *string              `json:"template" validate:"omitempty,max=20000"`
	Status               *string              `json:"status" validate:"omitempty,oneof=active paused"`
}

// NewEndpoint describes an endpoint to create, for a source or for a customer.
type NewEndpoint struct {
	SourceID string `json:"source_id"`
	Customer string `json:"customer"`
	EndpointInput
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

func (in EndpointInput) apply(e *domain.Endpoint) {
	set(&e.URL, in.URL)
	set(&e.EventTypes, in.EventTypes)
	set(&e.Filter, in.Filter)
	set(&e.Ordered, in.Ordered)
	set(&e.RatePerSecond, in.RatePerSecond)
	set(&e.MaxAttempts, in.MaxAttempts)
	set(&e.TimeoutSeconds, in.TimeoutSeconds)
	set(&e.ConfirmWithinSeconds, in.ConfirmWithinSeconds)
	set(&e.Template, in.Template)
	set(&e.Status, in.Status)
}

func (s *Endpoints) check(e domain.Endpoint) error {
	if e.Template != "" {
		if err := transform.Check(e.Template); err != nil {
			return domain.Invalid(err.Error())
		}
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && (!s.allowHTTP || u.Scheme != "http")) {
		return domain.Invalid("url must be a full https:// address without credentials")
	}
	return nil
}

// Create adds an endpoint and returns its signing secret, which is shown only once.
func (s *Endpoints) Create(ctx context.Context, project string, n NewEndpoint) (e domain.Endpoint, secret string, err error) {
	if (n.SourceID == "") == (n.Customer == "") {
		return e, "", domain.Invalid("set exactly one of source_id (forward received webhooks) or customer (send your own events)")
	}
	e = domain.Endpoint{ProjectID: project, Customer: n.Customer, MaxAttempts: 10, TimeoutSeconds: 15, Status: "active"}
	n.apply(&e)
	if err := s.check(e); err != nil {
		return e, "", err
	}
	if n.SourceID != "" {
		// Also proves the source belongs to this project.
		if _, err := s.store.Source(ctx, project, n.SourceID); err != nil {
			return e, "", err
		}
		e.SourceID = &n.SourceID
	}
	secret = security.NewSigningSecret()
	enc, err := s.secrets.Seal(secret)
	if err != nil {
		return e, "", err
	}
	e, err = s.store.CreateEndpoint(ctx, e, enc)
	return e, secret, err
}

// List returns endpoints, narrowed by customer or source when given.
func (s *Endpoints) List(ctx context.Context, project, customer, source string) ([]domain.Endpoint, error) {
	return s.store.Endpoints(ctx, project, customer, source)
}

// Get returns one endpoint. A customer, when given, must own it.
func (s *Endpoints) Get(ctx context.Context, project, customer, id string) (domain.Endpoint, error) {
	e, err := s.store.Endpoint(ctx, project, id)
	if err == nil && customer != "" && e.Customer != customer {
		return domain.Endpoint{}, domain.ErrNotFound
	}
	return e, err
}

// Update changes an endpoint's settings.
func (s *Endpoints) Update(ctx context.Context, project, customer, id string, in EndpointInput) (domain.Endpoint, error) {
	e, err := s.Get(ctx, project, customer, id)
	if err != nil {
		return e, err
	}
	in.apply(&e)
	if err := s.check(e); err != nil {
		return e, err
	}
	return s.store.UpdateEndpoint(ctx, e)
}

// Delete removes an endpoint and its deliveries.
func (s *Endpoints) Delete(ctx context.Context, project, customer, id string) error {
	if _, err := s.Get(ctx, project, customer, id); err != nil {
		return err
	}
	return s.store.DeleteEndpoint(ctx, project, id)
}

// RotateSecret issues a new signing secret. The old one keeps working for a day.
func (s *Endpoints) RotateSecret(ctx context.Context, project, customer, id string) (string, error) {
	if _, err := s.Get(ctx, project, customer, id); err != nil {
		return "", err
	}
	secret := security.NewSigningSecret()
	enc, err := s.secrets.Seal(secret)
	if err != nil {
		return "", err
	}
	return secret, s.store.RotateSecret(ctx, project, id, enc)
}

const portalEndpoints = 20

// PortalInput is what customers may set themselves: where events go, which, and whether to pause.
type PortalInput struct {
	URL        *string   `json:"url"`
	EventTypes *[]string `json:"event_types"`
	Status     *string   `json:"status" validate:"omitempty,oneof=active paused"`
}

// Settings turns portal input into endpoint input, leaving everything else alone.
func (p PortalInput) Settings() EndpointInput {
	return EndpointInput{URL: p.URL, EventTypes: p.EventTypes, Status: p.Status}
}

// CreateForCustomer adds an endpoint from the portal, up to a limit.
func (s *Endpoints) CreateForCustomer(ctx context.Context, project, customer string, in PortalInput) (domain.Endpoint, string, error) {
	have, err := s.store.Endpoints(ctx, project, customer, "")
	if err != nil {
		return domain.Endpoint{}, "", err
	}
	if len(have) >= portalEndpoints {
		return domain.Endpoint{}, "", apperr.Conflict("LIMIT_REACHED", "you've reached the limit of 20 endpoints")
	}
	return s.Create(ctx, project, NewEndpoint{Customer: customer, EndpointInput: in.Settings()})
}
