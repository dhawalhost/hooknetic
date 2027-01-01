package handler

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/go-chi/chi/v5"

	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
	"github.com/dhawalhost/hookento/internal/service"
)

// receive accepts a webhook. It answers 2xx only once the event is safely stored.
func (h *Handler) receive(w http.ResponseWriter, r *http.Request) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return apperr.New(http.StatusRequestEntityTooLarge, "TOO_LARGE", "could not read body, or it is over 5 MB")
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	res, err := h.Sources.Receive(r.Context(), chi.URLParam(r, "token"), r.Header, contentType, body)
	if err != nil {
		return err
	}
	if res.Challenge != "" {
		// Slack expects exactly this shape, without our envelope.
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(map[string]string{"challenge": res.Challenge})
	}
	return ok(w, r, http.StatusOK, res.Ingested, nil)
}

// confirm is called by the receiver once it has finished processing.
func (h *Handler) confirm(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Events.Confirm(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "sig")))
}

// hideAddress keeps a source's address from people who may only look, because whoever
// has it can post events.
func hideAddress(r *http.Request, s domain.Source) domain.Source {
	if who(r).role == "read" {
		s.IngestURL = ""
	}
	return s
}

func (h *Handler) createSource(w http.ResponseWriter, r *http.Request) error {
	var in service.NewSource
	if err := bind(w, r, &in); err != nil {
		return err
	}
	s, err := h.Sources.Create(r.Context(), who(r).project, in)
	return ok(w, r, http.StatusCreated, s, err)
}

func (h *Handler) listSources(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Sources.List(r.Context(), who(r).project)
	for i := range l {
		l[i] = hideAddress(r, l[i])
	}
	return list(w, r, l, err)
}

func (h *Handler) getSource(w http.ResponseWriter, r *http.Request) error {
	s, err := h.Sources.Get(r.Context(), who(r).project, chi.URLParam(r, "id"))
	return ok(w, r, http.StatusOK, hideAddress(r, s), err)
}

func (h *Handler) deleteSource(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Sources.Delete(r.Context(), who(r).project, chi.URLParam(r, "id")))
}

func (h *Handler) reconcile(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Events []struct {
			ID      string          `json:"id" validate:"required"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"events" validate:"required,max=5000,dive"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	listed := make([]provider.Listed, len(in.Events))
	for i, e := range in.Events {
		if e.Type == "" {
			e.Type = "unknown"
		}
		if string(e.Payload) == "null" {
			e.Payload = nil
		}
		listed[i] = provider.Listed{ID: e.ID, Type: e.Type, Payload: e.Payload}
	}
	rep, err := h.Sources.Reconcile(r.Context(), who(r).project, chi.URLParam(r, "id"), listed)
	return ok(w, r, http.StatusOK, rep, err)
}

func (h *Handler) createEndpoint(w http.ResponseWriter, r *http.Request) error {
	var in service.NewEndpoint
	if err := bind(w, r, &in); err != nil {
		return err
	}
	e, secret, err := h.Endpoints.Create(r.Context(), who(r).project, in)
	return ok(w, r, http.StatusCreated, object{"endpoint": e, "signing_secret": secret}, err)
}

func (h *Handler) listEndpoints(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	l, err := h.Endpoints.List(r.Context(), who(r).project, q.Get("customer"), q.Get("source_id"))
	return list(w, r, l, err)
}

func (h *Handler) getEndpoint(w http.ResponseWriter, r *http.Request) error {
	e, err := h.Endpoints.Get(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id"))
	return ok(w, r, http.StatusOK, e, err)
}

func (h *Handler) updateEndpoint(w http.ResponseWriter, r *http.Request) error {
	var in service.NewEndpoint
	if err := bind(w, r, &in); err != nil {
		return err
	}
	if in.SourceID != "" || in.Customer != "" {
		return domain.Invalid("source_id and customer can't be changed; create a new endpoint")
	}
	e, err := h.Endpoints.Update(r.Context(), who(r).project, "", chi.URLParam(r, "id"), in.EndpointInput)
	return ok(w, r, http.StatusOK, e, err)
}

func (h *Handler) deleteEndpoint(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Endpoints.Delete(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id")))
}

func (h *Handler) rotateSecret(w http.ResponseWriter, r *http.Request) error {
	secret, err := h.Endpoints.RotateSecret(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id"))
	return ok(w, r, http.StatusOK, object{"signing_secret": secret, "old_secret_valid_for": "24h"}, err)
}

func (h *Handler) sendEvent(w http.ResponseWriter, r *http.Request) error {
	var in service.NewEvent
	if err := bind(w, r, &in); err != nil {
		return err
	}
	res, err := h.Events.Send(r.Context(), who(r).project, in)
	return ok(w, r, http.StatusAccepted, res, err)
}

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	in := service.EventQuery{Source: q.Get("source_id"), Customer: q.Get("customer"), Type: q.Get("type"), Before: q.Get("before"), Limit: limit(r)}
	if c := who(r).customer; c != "" {
		in.Customer = c // in the portal this comes from the signed link, never from the query
	}
	if q.Has("after") {
		after := q.Get("after")
		in.After = &after
	}
	l, err := h.Events.List(r.Context(), who(r).project, in)
	return list(w, r, l, err)
}

func (h *Handler) getEvent(w http.ResponseWriter, r *http.Request) error {
	d, err := h.Events.Get(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id"))
	return ok(w, r, http.StatusOK, d, err)
}

func (h *Handler) listDeliveries(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	l, err := h.Events.Deliveries(r.Context(), who(r).project, q.Get("event_id"), q.Get("endpoint_id"), q.Get("status"), q.Get("before"), limit(r))
	return list(w, r, l, err)
}

func (h *Handler) replay(w http.ResponseWriter, r *http.Request) error {
	err := h.Events.Replay(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id"))
	return ok(w, r, http.StatusAccepted, object{"replayed": 1}, err)
}

func (h *Handler) bulkReplay(w http.ResponseWriter, r *http.Request) error {
	var f domain.ReplayFilter
	if err := bind(w, r, &f); err != nil {
		return err
	}
	n, err := h.Events.BulkReplay(r.Context(), who(r).project, f)
	return ok(w, r, http.StatusAccepted, object{"replayed": n}, err)
}

func (h *Handler) listIssues(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Issues.List(r.Context(), who(r).project, r.URL.Query().Get("all") == "true")
	return list(w, r, l, err)
}

func (h *Handler) resolveIssue(w http.ResponseWriter, r *http.Request) error {
	return done(w, h.Issues.Dismiss(r.Context(), who(r).project, chi.URLParam(r, "id")))
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) error {
	s, err := h.Events.Stats(r.Context(), who(r).project)
	return ok(w, r, http.StatusOK, object{"last_24_hours": s}, err)
}

// --- portal ---

func (h *Handler) portalHome(w http.ResponseWriter, r *http.Request) error {
	l, err := h.Endpoints.List(r.Context(), who(r).project, who(r).customer, "")
	return ok(w, r, http.StatusOK, object{"customer": who(r).customer, "endpoints": l}, err)
}

func (h *Handler) portalCreate(w http.ResponseWriter, r *http.Request) error {
	var in service.PortalInput
	if err := bind(w, r, &in); err != nil {
		return err
	}
	e, secret, err := h.Endpoints.CreateForCustomer(r.Context(), who(r).project, who(r).customer, in)
	return ok(w, r, http.StatusCreated, object{"endpoint": e, "signing_secret": secret}, err)
}

func (h *Handler) portalUpdate(w http.ResponseWriter, r *http.Request) error {
	var in service.PortalInput
	if err := bind(w, r, &in); err != nil {
		return err
	}
	e, err := h.Endpoints.Update(r.Context(), who(r).project, who(r).customer, chi.URLParam(r, "id"), in.Settings())
	return ok(w, r, http.StatusOK, e, err)
}
