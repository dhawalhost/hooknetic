package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/transform"
)

func (h *Handler) adminCreateProject(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name" validate:"required,max=100"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	id, key, err := h.Projects.Create(r.Context(), in.Name)
	return ok(w, r, http.StatusCreated, object{"id": id, "api_key": key}, err)
}

func (h *Handler) adminListProjects(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Projects.List(r.Context())
	return list(w, r, l, err)
}

func (h *Handler) adminUpdateProject(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		MonthlyLimit *int64 `json:"monthly_limit" validate:"required,min=0"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	p, err := h.Projects.SetLimit(r.Context(), chi.URLParam(r, "id"), *in.MonthlyLimit)
	return ok(w, r, http.StatusOK, p, err)
}

func (h *Handler) adminResetLink(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email string `json:"email" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	url, err := h.Accounts.ResetLink(r.Context(), in.Email)
	return ok(w, r, http.StatusCreated, object{"url": url}, err)
}

func (h *Handler) listKeys(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Projects.Keys(r.Context(), who(r).project)
	return list(w, r, l, err)
}

func (h *Handler) createKey(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name" validate:"required,max=100"`
		Role string `json:"role" validate:"required,oneof=full send read"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	k, key, err := h.Projects.CreateKey(r.Context(), who(r).project, in.Name, in.Role)
	return ok(w, r, http.StatusCreated, object{"key": k, "api_key": key}, err)
}

func (h *Handler) revokeKey(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Projects.RevokeKey(r.Context(), who(r).project, chi.URLParam(r, "id")))
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) error {
	u, err := h.Projects.Usage(r.Context(), who(r).project)
	return ok(w, r, http.StatusOK, u, err)
}

func (h *Handler) license(w http.ResponseWriter, r *http.Request) error {
	return ok(w, r, http.StatusOK, h.License.View(time.Now()), nil)
}

// previewTemplate shows what a template makes of a payload, without sending anything.
func (h *Handler) previewTemplate(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Template string          `json:"template" validate:"required"`
		Payload  json.RawMessage `json:"payload" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	out, err := transform.Apply(in.Template, in.Payload)
	if err != nil {
		return domain.Invalid(err.Error())
	}
	return ok(w, r, http.StatusOK, object{"result": json.RawMessage(out)}, nil)
}

func (h *Handler) createPortalLink(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Customer string `json:"customer" validate:"required"`
		Hours    int    `json:"hours" validate:"omitempty,min=1,max=168"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	if in.Hours == 0 {
		in.Hours = 24
	}
	url, exp, err := h.Projects.PortalLink(who(r).project, in.Customer, time.Duration(in.Hours)*time.Hour)
	return ok(w, r, http.StatusCreated, object{"url": url, "expires_at": exp}, err)
}

func (h *Handler) listMembers(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Accounts.Members(r.Context(), who(r).project)
	return list(w, r, l, err)
}

type roleInput struct {
	Role string `json:"role" validate:"required,oneof=owner member viewer"`
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request) error {
	var in roleInput
	if err := bind(w, r, &in); err != nil {
		return err
	}
	url, exp, err := h.Accounts.Invite(r.Context(), who(r).project, in.Role)
	return ok(w, r, http.StatusCreated, object{"url": url, "expires_at": exp}, err)
}

func (h *Handler) changeMember(w http.ResponseWriter, r *http.Request) error {
	var in roleInput
	if err := bind(w, r, &in); err != nil {
		return err
	}
	return done(w, h.Accounts.SetRole(r.Context(), who(r).project, chi.URLParam(r, "id"), in.Role))
}

func (h *Handler) removeMember(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Accounts.RemoveMember(r.Context(), who(r).project, chi.URLParam(r, "id")))
}
