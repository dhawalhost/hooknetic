package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"go.uber.org/zap"

	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
)

// SourceStore is what Sources needs from storage.
type SourceStore interface {
	CreateSource(ctx context.Context, s domain.Source) (domain.Source, error)
	Sources(ctx context.Context, project string) ([]domain.Source, error)
	Source(ctx context.Context, project, id string) (domain.Source, error)
	SourceByToken(ctx context.Context, token string) (domain.Source, error)
	DeleteSource(ctx context.Context, project, id string) error
	MissingExternalIDs(ctx context.Context, s domain.Source, ids []string) (map[string]bool, error)
	Ingest(ctx context.Context, ev domain.Event) (domain.Ingested, error)
}

// Secrets encrypts values that are stored.
type Secrets interface {
	Seal(s string) ([]byte, error)
	Open(b []byte) (string, error)
}

// IssueTracker opens and closes issues.
type IssueTracker interface {
	Open(ctx context.Context, project, kind, subject, detail string) error
	Resolve(ctx context.Context, project, kind, subject string) error
}

// Sources receives webhooks from other services.
type Sources struct {
	store     SourceStore
	secrets   Secrets
	issues    IssueTracker
	publicURL string
	log       *zap.Logger
}

// NewSources returns a Sources service.
func NewSources(s SourceStore, v Secrets, i IssueTracker, publicURL string, log *zap.Logger) *Sources {
	return &Sources{s, v, i, publicURL, log}
}

// NewSource describes a source to create.
type NewSource struct {
	Name              string            `json:"name" validate:"required,max=100"`
	Provider          string            `json:"provider" validate:"required"`
	Secret            string            `json:"secret"`
	SignatureHeader   string            `json:"signature_header"`
	IDHeader          string            `json:"id_header"`
	ExpectedTypes     []string          `json:"expected_types"`
	PollAPIKey        string            `json:"poll_api_key"`
	MaxSilenceSeconds int               `json:"max_silence_seconds" validate:"min=0"`
	Connection        map[string]string `json:"connection"`
}

func (n NewSource) check() error {
	switch {
	case !provider.Known(n.Provider):
		return domain.Invalid("provider must be one of " + strings.Join(provider.Names, ", "))
	case n.Provider != "none" && n.Secret == "":
		return domain.Invalid(`secret is required to verify signatures; use provider "none" to accept unsigned webhooks`)
	case n.Provider == "hmac" && n.SignatureHeader == "":
		return domain.Invalid(`signature_header is required for provider "hmac"`)
	case n.PollAPIKey == "" && len(n.Connection) > 0:
		return domain.Invalid("connection needs a poll_api_key")
	case n.PollAPIKey == "":
		return nil
	case !slices.Contains([]string{"stripe", "github", "shopify"}, n.Provider):
		return domain.Invalid("poll_api_key is supported for stripe, github and shopify; use the reconcile endpoint for other providers")
	}
	if err := provider.CheckSettings(n.Provider, n.Connection); err != nil {
		return domain.Invalid(err.Error())
	}
	return nil
}

func (s *Sources) withURL(x domain.Source) domain.Source {
	x.IngestURL = s.publicURL + "/in/" + x.Token
	return x
}

// Create adds a source and gives it its own address.
func (s *Sources) Create(ctx context.Context, project string, n NewSource) (domain.Source, error) {
	if err := n.check(); err != nil {
		return domain.Source{}, err
	}
	secret, err := s.secrets.Seal(n.Secret)
	if err != nil {
		return domain.Source{}, err
	}
	key, err := s.secrets.Seal(n.PollAPIKey)
	if err != nil {
		return domain.Source{}, err
	}
	if n.Connection == nil {
		n.Connection = map[string]string{}
	}
	x, err := s.store.CreateSource(ctx, domain.Source{ProjectID: project, Name: n.Name, Provider: n.Provider, SecretEnc: secret,
		SignatureHeader: n.SignatureHeader, IDHeader: n.IDHeader, ExpectedTypes: n.ExpectedTypes, PollKeyEnc: key,
		MaxSilenceSeconds: n.MaxSilenceSeconds, Connection: n.Connection})
	return s.withURL(x), err
}

// List returns a project's sources.
func (s *Sources) List(ctx context.Context, project string) ([]domain.Source, error) {
	list, err := s.store.Sources(ctx, project)
	for i := range list {
		list[i] = s.withURL(list[i])
	}
	return list, err
}

// Get returns one source.
func (s *Sources) Get(ctx context.Context, project, id string) (domain.Source, error) {
	x, err := s.store.Source(ctx, project, id)
	return s.withURL(x), err
}

// Delete removes a source, its events and its endpoints.
func (s *Sources) Delete(ctx context.Context, project, id string) error {
	return s.store.DeleteSource(ctx, project, id)
}

// skipHeaders are not stored or forwarded: they are credentials, belong to one hop, or are set by us.
var skipHeaders = map[string]bool{"Authorization": true, "Cookie": true, "Host": true, "Connection": true, "Keep-Alive": true,
	"Proxy-Authorization": true, "Proxy-Authenticate": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
	"Content-Length": true, "Content-Encoding": true, "Content-Type": true, "Accept-Encoding": true, "User-Agent": true, "Forwarded": true, "X-Real-Ip": true}

// Received is the outcome of one webhook. Challenge is set when the sender is only
// checking that the address is ours.
type Received struct {
	domain.Ingested
	Challenge string
}

// Receive verifies a webhook and stores it. It returns without an error only once the
// event is safe, so the sender can be told to stop retrying.
func (s *Sources) Receive(ctx context.Context, token string, h http.Header, contentType string, body []byte) (r Received, err error) {
	src, err := s.store.SourceByToken(ctx, token)
	if err != nil {
		return r, err
	}
	secret, err := s.secrets.Open(src.SecretEnc)
	if err != nil {
		return r, err
	}
	if verr := provider.Verify(src.Provider, secret, src.SignatureHeader, h, body); verr != nil {
		if err := s.issues.Open(ctx, src.ProjectID, "bad_signature", src.ID, src.Name+" rejected a webhook: "+verr.Error()); err != nil {
			s.log.Error("open issue", zap.Error(err))
		}
		return r, apperr.Unauthorized("BAD_SIGNATURE", verr.Error())
	}
	if src.Provider == "slack" {
		var c struct{ Type, Challenge string }
		if json.Unmarshal(body, &c) == nil && c.Type == "url_verification" {
			r.Challenge = c.Challenge
			return r, nil
		}
	}
	typ, id := provider.Describe(src.Provider, src.IDHeader, h, body)
	if strings.ContainsRune(typ+id, 0) || !utf8.ValidString(typ+id) {
		return r, domain.Invalid("event type or ID contains invalid characters")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	ev := domain.Event{ProjectID: src.ProjectID, SourceID: &src.ID, Type: typ, Headers: map[string]string{}, Body: body, ContentType: contentType}
	for k, v := range h {
		val := strings.Join(v, ", ")
		if !skipHeaders[k] && !strings.HasPrefix(k, "X-Forwarded-") && utf8.ValidString(val) {
			ev.Headers[k] = val
		}
	}
	if id != "" {
		ev.ExternalID = &id
	}
	if r.Ingested, err = s.store.Ingest(ctx, ev); err != nil {
		return r, err
	}
	if src.MaxSilenceSeconds > 0 {
		if err := s.issues.Resolve(ctx, src.ProjectID, "source_silent", src.ID); err != nil {
			s.log.Error("resolve issue", zap.Error(err))
		}
	}
	return r, nil
}

// Report says what comparing with the sender's own list turned up.
type Report struct {
	Checked     int      `json:"checked"`
	Missing     []string `json:"missing"`
	Recovered   []string `json:"recovered"`
	Unrecovered []string `json:"unrecovered"`
}

// Reconcile compares a list of the sender's events with what a source received.
func (s *Sources) Reconcile(ctx context.Context, project, id string, listed []provider.Listed) (Report, error) {
	src, err := s.store.Source(ctx, project, id)
	if err != nil {
		return Report{}, err
	}
	return s.Recover(ctx, src, listed)
}

// Recover queues missing events that come with a payload, as if they had just arrived.
func (s *Sources) Recover(ctx context.Context, src domain.Source, listed []provider.Listed) (Report, error) {
	r := Report{Missing: []string{}, Recovered: []string{}, Unrecovered: []string{}}
	var ids []string
	for _, e := range listed {
		if domain.MatchType(src.ExpectedTypes, e.Type) {
			ids = append(ids, e.ID)
		}
	}
	r.Checked = len(ids)
	if len(ids) == 0 {
		return r, nil
	}
	missing, err := s.store.MissingExternalIDs(ctx, src, ids)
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
		res, err := s.store.Ingest(ctx, domain.Event{ProjectID: src.ProjectID, SourceID: &src.ID, Type: e.Type, ExternalID: &id,
			ContentType: "application/json", Body: e.Payload, Recovered: true})
		if err != nil {
			return r, err
		}
		if !res.Duplicate { // it may have arrived while we were looking
			r.Missing, r.Recovered = append(r.Missing, e.ID), append(r.Recovered, e.ID)
		}
	}
	if len(r.Missing) > 0 {
		err = s.issues.Open(ctx, src.ProjectID, "missed_events", src.ID,
			fmt.Sprintf("%d events never arrived from %s. %d were recovered, %d still need attention.", len(r.Missing), src.Name, len(r.Recovered), len(r.Unrecovered)))
	}
	return r, err
}
