package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/internal/domain"
)

// ProjectStore is what Projects needs from storage.
type ProjectStore interface {
	CreateProject(ctx context.Context, name string) (id, key string, err error)
	Projects(ctx context.Context) ([]domain.Project, error)
	SetLimit(ctx context.Context, project string, limit int64) (domain.Project, error)
	ProjectForKey(ctx context.Context, key string) (id, role string, err error)
	Keys(ctx context.Context, project string) ([]domain.Key, error)
	CreateKey(ctx context.Context, project, name, role string) (domain.Key, string, error)
	RevokeKey(ctx context.Context, project, id string) error
	Usage(ctx context.Context, project string) (domain.Usage, error)
}

// Signer signs and checks links.
type Signer interface {
	Sign(s string) string
	Verify(s, sig string) bool
}

// Projects manages projects, their API keys and limits, and portal links.
type Projects struct {
	store     ProjectStore
	signer    Signer
	issues    IssueTracker
	publicURL string
}

// NewProjects returns a Projects service.
func NewProjects(s ProjectStore, sg Signer, i IssueTracker, publicURL string) *Projects {
	return &Projects{s, sg, i, publicURL}
}

// Create makes a project with its first API key, for operators who only use the API.
func (s *Projects) Create(ctx context.Context, name string) (id, key string, err error) {
	return s.store.CreateProject(ctx, name)
}

// List returns every project on this install.
func (s *Projects) List(ctx context.Context) ([]domain.Project, error) { return s.store.Projects(ctx) }

// SetLimit changes a project's monthly event limit. 0 removes it.
func (s *Projects) SetLimit(ctx context.Context, project string, limit int64) (domain.Project, error) {
	p, err := s.store.SetLimit(ctx, project, limit)
	if err != nil {
		return p, err
	}
	return p, s.issues.Resolve(ctx, p.ID, "limit_reached", p.ID)
}

// ForKey finds the project and role behind an API key.
func (s *Projects) ForKey(ctx context.Context, key string) (project, role string, err error) {
	project, role, err = s.store.ProjectForKey(ctx, key)
	if errors.Is(err, domain.ErrNotFound) {
		err = domain.ErrBadKey
	}
	return project, role, err
}

// Keys lists a project's API keys, without the keys themselves.
func (s *Projects) Keys(ctx context.Context, project string) ([]domain.Key, error) {
	return s.store.Keys(ctx, project)
}

// CreateKey returns a new API key, which is shown only once.
func (s *Projects) CreateKey(ctx context.Context, project, name, role string) (domain.Key, string, error) {
	return s.store.CreateKey(ctx, project, name, role)
}

// RevokeKey stops a key from working.
func (s *Projects) RevokeKey(ctx context.Context, project, id string) error {
	return s.store.RevokeKey(ctx, project, id)
}

// Usage returns this month's counts.
func (s *Projects) Usage(ctx context.Context, project string) (domain.Usage, error) {
	return s.store.Usage(ctx, project)
}

type portalClaim struct {
	Project  string `json:"p"`
	Customer string `json:"c"`
	Expires  int64  `json:"e"`
}

// PortalLink makes a signed link that lets one customer manage their own endpoints.
// The token sits after the #, so it stays out of server logs and Referer headers.
func (s *Projects) PortalLink(project, customer string, life time.Duration) (string, time.Time, error) {
	if customer == domain.AlertsCustomer {
		return "", time.Time{}, domain.Invalid(domain.AlertsCustomer + " is reserved")
	}
	exp := time.Now().Add(life).UTC()
	b, err := json.Marshal(portalClaim{project, customer, exp.Unix()})
	p := base64.RawURLEncoding.EncodeToString(b)
	return s.publicURL + "/portal#" + p + "." + s.signer.Sign("portal:"+p), exp, err
}

// OpenPortal checks a portal token and returns whose it is.
func (s *Projects) OpenPortal(token string) (project, customer string, err error) {
	p, sig, _ := strings.Cut(token, ".")
	var c portalClaim
	b, derr := base64.RawURLEncoding.DecodeString(p)
	if derr != nil || !s.signer.Verify("portal:"+p, sig) || json.Unmarshal(b, &c) != nil || c.Customer == "" || time.Now().Unix() > c.Expires {
		return "", "", domain.ErrPortalLink
	}
	return c.Project, c.Customer, nil
}
