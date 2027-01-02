// Package service holds the business rules. Each service declares the small set of
// storage methods it needs, so it can be tested or rewired on its own.
package service

import (
	"context"

	"github.com/dhawalhost/hookento/internal/domain"
)

// IssueStore is what Issues needs from storage.
type IssueStore interface {
	UpsertIssue(ctx context.Context, project, kind, subject, detail string) (id string, fresh bool, err error)
	ResolveIssue(ctx context.Context, project, kind, subject string) error
	ResolveIssueByID(ctx context.Context, project, id string) error
	Issues(ctx context.Context, project string, all bool) ([]domain.Issue, error)
	Ingest(ctx context.Context, ev domain.Event) (domain.Ingested, error)
}

// Issues records problems and tells the project about new ones.
type Issues struct{ store IssueStore }

// NewIssues returns an Issues service.
func NewIssues(s IssueStore) *Issues { return &Issues{s} }

// Open raises an issue, or bumps the one already open. Only a new one sends an alert.
func (i *Issues) Open(ctx context.Context, project, kind, subject, detail string) error {
	id, fresh, err := i.store.UpsertIssue(ctx, project, kind, subject, detail)
	if err != nil || !fresh {
		return err
	}
	body, err := domain.Envelope("issue.opened", map[string]string{"id": id, "kind": kind, "subject": subject, "detail": detail})
	if err != nil {
		return err
	}
	_, err = i.store.Ingest(ctx, domain.Event{ProjectID: project, Customer: domain.AlertsCustomer, Type: "issue.opened",
		ExternalID: &id, ContentType: "application/json", Body: body})
	return err
}

// Resolve closes an issue once its cause is gone.
func (i *Issues) Resolve(ctx context.Context, project, kind, subject string) error {
	return i.store.ResolveIssue(ctx, project, kind, subject)
}

// Dismiss closes an issue someone has dealt with.
func (i *Issues) Dismiss(ctx context.Context, project, id string) error {
	return i.store.ResolveIssueByID(ctx, project, id)
}

// List returns a project's issues, open ones only unless all is set.
func (i *Issues) List(ctx context.Context, project string, all bool) ([]domain.Issue, error) {
	return i.store.Issues(ctx, project, all)
}
