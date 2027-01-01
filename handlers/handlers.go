package handlers

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/license"
	"github.com/dhawalhost/hookento/models"
	"github.com/dhawalhost/hookento/monitor"
	"github.com/dhawalhost/hookento/providers"
	"github.com/dhawalhost/hookento/repository"
	"github.com/dhawalhost/hookento/transform"
	"github.com/dhawalhost/hookento/utility"
	"github.com/gin-gonic/gin"
)

const maxBody = 5 << 20

type API struct {
	Store   *repository.Store
	Vault   *utility.Vault
	Config  config.Config
	License *license.Status
}

func fail(c *gin.Context, code int, msg string) { c.AbortWithStatusJSON(code, gin.H{"error": msg}) }

// reply writes v, or turns an error into the right status without leaking details.
func reply(c *gin.Context, code int, v any, err error) {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		fail(c, http.StatusNotFound, "not found")
	case err != nil:
		slog.Error("request failed", "path", c.FullPath(), "error", err)
		fail(c, http.StatusInternalServerError, "internal error")
	case v == nil:
		c.Status(code)
	default:
		c.JSON(code, v)
	}
}

func bind(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)
	if err := c.ShouldBindJSON(v); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func bearer(c *gin.Context) string {
	t, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return t
}

func project(c *gin.Context) string { return c.GetString("project") }

func limit(c *gin.Context) int {
	n, err := strconv.Atoi(c.Query("limit"))
	if err != nil || n < 1 {
		return 50
	}
	return min(n, 200)
}

func (a *API) isAdmin(token string) bool {
	return subtle.ConstantTimeCompare(utility.Hash(token), utility.Hash(a.Config.AdminToken)) == 1
}

func (a *API) RequireAdmin(c *gin.Context) {
	if !a.isAdmin(bearer(c)) {
		fail(c, http.StatusUnauthorized, "invalid admin token")
	}
}

// RequireKey accepts an API key, or a signed-in user of the dashboard.
func (a *API) RequireKey(c *gin.Context) {
	if c.GetHeader("Authorization") == "" {
		a.requireMember(c)
		return
	}
	id, role, err := a.Store.ProjectForKey(c, bearer(c))
	if errors.Is(err, repository.ErrNotFound) {
		fail(c, http.StatusUnauthorized, "invalid API key")
	} else if err != nil {
		reply(c, 0, nil, err)
	} else if (role == "read" && c.Request.Method != http.MethodGet) || (role == "send" && c.FullPath() != "/v1/events") || (role == "send" && c.Request.Method != http.MethodPost) {
		fail(c, http.StatusForbidden, "this API key is limited to "+map[string]string{"read": "reading", "send": "sending events"}[role])
	}
	c.Set("project", id)
	c.Set("role", role)
}

func (a *API) Health(c *gin.Context) {
	if err := a.Store.DB.Ping(c); err != nil {
		fail(c, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (a *API) CreateProject(c *gin.Context) {
	var r struct {
		Name string `json:"name" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	id, key, err := a.Store.CreateProject(c, r.Name)
	reply(c, http.StatusCreated, gin.H{"id": id, "api_key": key}, err)
}

// --- receiving ---

func (a *API) withURL(c *gin.Context, s models.Source) models.Source {
	if c.GetString("role") == "read" {
		return s // the address lets its holder post events
	}
	s.IngestURL = a.Config.PublicURL + "/in/" + s.Token
	return s
}

func (a *API) CreateSource(c *gin.Context) {
	var r struct {
		Name              string            `json:"name" binding:"required"`
		Provider          string            `json:"provider" binding:"required"`
		Secret            string            `json:"secret"`
		SignatureHeader   string            `json:"signature_header"`
		IDHeader          string            `json:"id_header"`
		ExpectedTypes     []string          `json:"expected_types"`
		PollAPIKey        string            `json:"poll_api_key"`
		MaxSilenceSeconds int               `json:"max_silence_seconds" binding:"min=0"`
		Connection        map[string]string `json:"connection"`
	}
	if !bind(c, &r) {
		return
	}
	switch {
	case !providers.Known(r.Provider):
		fail(c, 400, "provider must be one of "+strings.Join(providers.Names, ", "))
		return
	case r.Provider != "none" && r.Secret == "":
		fail(c, 400, "secret is required to verify signatures; use provider \"none\" to accept unsigned webhooks")
		return
	case r.Provider == "hmac" && r.SignatureHeader == "":
		fail(c, 400, "signature_header is required for provider \"hmac\"")
		return
	case r.PollAPIKey == "" && len(r.Connection) > 0:
		fail(c, 400, "connection needs a poll_api_key")
		return
	case r.PollAPIKey != "" && r.Provider != "stripe" && r.Provider != "github" && r.Provider != "shopify":
		fail(c, 400, "poll_api_key is supported for stripe, github and shopify; use the reconcile endpoint for other providers")
		return
	}
	if r.PollAPIKey != "" {
		if err := providers.CheckSettings(r.Provider, r.Connection); err != nil {
			fail(c, 400, err.Error())
			return
		}
	}
	if r.Connection == nil {
		r.Connection = map[string]string{}
	}
	s, err := a.Store.CreateSource(c, models.Source{ProjectID: project(c), Name: r.Name, Provider: r.Provider,
		SecretEnc: a.Vault.Seal(r.Secret), SignatureHeader: r.SignatureHeader, IDHeader: r.IDHeader, ExpectedTypes: r.ExpectedTypes,
		PollKeyEnc: a.Vault.Seal(r.PollAPIKey), MaxSilenceSeconds: r.MaxSilenceSeconds, Connection: r.Connection})
	reply(c, http.StatusCreated, a.withURL(c, s), err)
}

func (a *API) ListSources(c *gin.Context) {
	list, err := a.Store.Sources(c, project(c))
	for i := range list {
		list[i] = a.withURL(c, list[i])
	}
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) GetSource(c *gin.Context) {
	s, err := a.Store.Source(c, project(c), c.Param("id"))
	reply(c, 200, a.withURL(c, s), err)
}

func (a *API) DeleteSource(c *gin.Context) {
	reply(c, http.StatusNoContent, nil, a.Store.DeleteSource(c, project(c), c.Param("id")))
}

// skipHeaders are not stored or forwarded: they are credentials, belong to one hop, or are set by us.
var skipHeaders = map[string]bool{"Authorization": true, "Cookie": true, "Host": true, "Connection": true, "Keep-Alive": true,
	"Proxy-Authorization": true, "Proxy-Authenticate": true, "Te": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
	"Content-Length": true, "Content-Encoding": true, "Content-Type": true, "Accept-Encoding": true, "User-Agent": true, "Forwarded": true, "X-Real-Ip": true}

// Ingest accepts a webhook. It answers 2xx only once the event is safely stored.
func (a *API) Ingest(c *gin.Context) {
	s, err := a.Store.SourceByToken(c, c.Param("token"))
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBody))
	if err != nil {
		fail(c, http.StatusRequestEntityTooLarge, "could not read body, or it is over 5 MB")
		return
	}
	secret, err := a.Vault.Open(s.SecretEnc)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	if err := providers.Verify(s.Provider, secret, s.SignatureHeader, c.Request.Header, body); err != nil {
		if ierr := a.Store.OpenIssue(c, s.ProjectID, "bad_signature", s.ID, s.Name+" rejected a webhook: "+err.Error()); ierr != nil {
			slog.Error("open issue", "error", ierr)
		}
		fail(c, http.StatusUnauthorized, err.Error())
		return
	}
	if s.Provider == "slack" {
		var ch struct{ Type, Challenge string }
		if json.Unmarshal(body, &ch) == nil && ch.Type == "url_verification" {
			c.JSON(200, gin.H{"challenge": ch.Challenge})
			return
		}
	}
	typ, id := providers.Describe(s.Provider, s.IDHeader, c.Request.Header, body)
	headers := map[string]string{}
	for k, v := range c.Request.Header {
		val := strings.Join(v, ", ")
		if !skipHeaders[k] && !strings.HasPrefix(k, "X-Forwarded-") && utf8.ValidString(val) {
			headers[k] = val
		}
	}
	ev := models.Event{ProjectID: s.ProjectID, SourceID: &s.ID, Type: typ, Headers: headers, Body: body, ContentType: c.ContentType()}
	if ev.ContentType == "" {
		ev.ContentType = "application/octet-stream"
	}
	if id != "" {
		ev.ExternalID = &id
	}
	if strings.ContainsRune(typ+id, 0) || !utf8.ValidString(typ+id) {
		fail(c, 400, "event type or ID contains invalid characters")
		return
	}
	r, err := a.Store.Ingest(c, ev)
	if err == nil && s.MaxSilenceSeconds > 0 {
		if rerr := a.Store.ResolveIssue(c, s.ProjectID, "source_silent", s.ID); rerr != nil {
			slog.Error("resolve issue", "error", rerr)
		}
	}
	reply(c, 200, r, err)
}

// Reconcile compares a list of the provider's events with what this source received.
func (a *API) Reconcile(c *gin.Context) {
	var r struct {
		Events []struct {
			ID      string          `json:"id" binding:"required"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		} `json:"events" binding:"required,max=5000,dive"`
	}
	if !bind(c, &r) {
		return
	}
	s, err := a.Store.Source(c, project(c), c.Param("id"))
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	var listed []providers.Listed
	for _, e := range r.Events {
		if e.Type == "" {
			e.Type = "unknown"
		}
		if string(e.Payload) == "null" {
			e.Payload = nil
		}
		listed = append(listed, providers.Listed{ID: e.ID, Type: e.Type, Payload: e.Payload})
	}
	rep, err := monitor.Reconcile(c, a.Store, s, listed)
	reply(c, 200, rep, err)
}

// --- endpoints ---

type endpointInput struct {
	SourceID             string               `json:"source_id"`
	Customer             string               `json:"customer"`
	URL                  *string              `json:"url"`
	EventTypes           *[]string            `json:"event_types"`
	Filter               *map[string][]string `json:"filter"`
	Ordered              *bool                `json:"ordered"`
	RatePerSecond        *int                 `json:"rate_per_second" binding:"omitempty,min=0,max=10000"`
	MaxAttempts          *int                 `json:"max_attempts" binding:"omitempty,min=1,max=30"`
	TimeoutSeconds       *int                 `json:"timeout_seconds" binding:"omitempty,min=1,max=30"`
	ConfirmWithinSeconds *int                 `json:"confirm_within_seconds" binding:"omitempty,min=0,max=604800"`
	Template             *string              `json:"template" binding:"omitempty,max=20000"`
	Status               *string              `json:"status" binding:"omitempty,oneof=active paused"`
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

func (in endpointInput) apply(e *models.Endpoint) {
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

func (a *API) checkEndpoint(e models.Endpoint) error {
	if e.Template != "" {
		if err := transform.Check(e.Template); err != nil {
			return err
		}
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !(a.Config.AllowPrivate && u.Scheme == "http")) {
		return errors.New("url must be a full https:// address without credentials")
	}
	return nil
}

func (a *API) CreateEndpoint(c *gin.Context) {
	var in endpointInput
	if !bind(c, &in) {
		return
	}
	if (in.SourceID == "") == (in.Customer == "") {
		fail(c, 400, "set exactly one of source_id (forward received webhooks) or customer (send your own events)")
		return
	}
	e := models.Endpoint{ProjectID: project(c), Customer: in.Customer, MaxAttempts: 10, TimeoutSeconds: 15, Status: "active"}
	in.apply(&e)
	if err := a.checkEndpoint(e); err != nil {
		fail(c, 400, err.Error())
		return
	}
	if in.SourceID != "" {
		// Also proves the source belongs to this project.
		if _, err := a.Store.Source(c, project(c), in.SourceID); err != nil {
			reply(c, 0, nil, err)
			return
		}
		e.SourceID = &in.SourceID
	}
	secret := utility.NewSigningSecret()
	out, err := a.Store.CreateEndpoint(c, e, a.Vault.Seal(secret))
	reply(c, http.StatusCreated, gin.H{"endpoint": out, "signing_secret": secret}, err)
}

func (a *API) ListEndpoints(c *gin.Context) {
	list, err := a.Store.Endpoints(c, project(c), c.Query("customer"), c.Query("source_id"))
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) GetEndpoint(c *gin.Context) {
	e, err := a.Store.Endpoint(c, project(c), c.Param("id"))
	reply(c, 200, e, err)
}

func (a *API) UpdateEndpoint(c *gin.Context) {
	var in endpointInput
	if !bind(c, &in) {
		return
	}
	if in.SourceID != "" || in.Customer != "" {
		fail(c, 400, "source_id and customer can't be changed; create a new endpoint")
		return
	}
	e, err := a.Store.Endpoint(c, project(c), c.Param("id"))
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	in.apply(&e)
	if err := a.checkEndpoint(e); err != nil {
		fail(c, 400, err.Error())
		return
	}
	e, err = a.Store.UpdateEndpoint(c, e)
	reply(c, 200, e, err)
}

func (a *API) DeleteEndpoint(c *gin.Context) {
	reply(c, http.StatusNoContent, nil, a.Store.DeleteEndpoint(c, project(c), c.Param("id")))
}

func (a *API) RotateSecret(c *gin.Context) {
	secret := utility.NewSigningSecret()
	err := a.Store.RotateSecret(c, project(c), c.Param("id"), a.Vault.Seal(secret))
	reply(c, 200, gin.H{"signing_secret": secret, "old_secret_valid_for": "24h"}, err)
}

// --- sending and inspecting ---

func (a *API) SendEvent(c *gin.Context) {
	var r struct {
		ID       string          `json:"id"`
		Customer string          `json:"customer" binding:"required"`
		Type     string          `json:"type" binding:"required"`
		Data     json.RawMessage `json:"data" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	if r.Customer == models.AlertsCustomer {
		fail(c, 400, models.AlertsCustomer+" is reserved")
		return
	}
	u, err := a.Store.Usage(c, project(c))
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	if u.Over() {
		fail(c, http.StatusTooManyRequests, "this month's event limit is used up")
		return
	}
	if a.License.Limited(time.Now()) {
		n, err := a.Store.SentThisMonth(c)
		if err != nil {
			reply(c, 0, nil, err)
			return
		}
		if n >= license.TrialSends {
			fail(c, http.StatusPaymentRequired, "sending is limited without a current licence key; set HOOKENTO_LICENSE")
			return
		}
	}
	body, err := repository.Envelope(r.Type, r.Data)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	ev := models.Event{ProjectID: project(c), Customer: r.Customer, Type: r.Type, ContentType: "application/json", Body: body}
	if r.ID != "" {
		ev.ExternalID = &r.ID
	}
	res, err := a.Store.Ingest(c, ev)
	reply(c, http.StatusAccepted, res, err)
}

func (a *API) ListEvents(c *gin.Context) {
	// In the portal the customer comes from the signed link, never from the query.
	customer := c.GetString("customer")
	if customer == "" {
		customer = c.Query("customer")
	}
	if after, ok := c.GetQuery("after"); ok {
		list, err := a.Store.EventsAfter(c, project(c), c.Query("source_id"), customer, after, limit(c))
		reply(c, 200, gin.H{"data": list}, err)
		return
	}
	list, err := a.Store.Events(c, project(c), c.Query("source_id"), customer, c.Query("type"), c.Query("before"), limit(c))
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	ids := make([]string, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	counts, err := a.Store.DeliveryCounts(c, ids)
	for i := range list {
		list[i].Deliveries = counts[list[i].ID]
	}
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) GetEvent(c *gin.Context) {
	e, err := a.Store.Event(c, project(c), c.Param("id"))
	if p := c.GetString("customer"); err == nil && p != "" && e.Customer != p {
		err = repository.ErrNotFound
	}
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	d, err := a.Store.Deliveries(c, project(c), e.ID, "", "", "", 200)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	at, err := a.Store.EventAttempts(c, project(c), e.ID)
	var body any = string(e.Body)
	if json.Valid(e.Body) {
		body = json.RawMessage(e.Body)
	}
	reply(c, 200, gin.H{"event": e, "body": body, "body_base64": e.Body, "deliveries": d, "attempts": at}, err)
}

func (a *API) ListDeliveries(c *gin.Context) {
	list, err := a.Store.Deliveries(c, project(c), c.Query("event_id"), c.Query("endpoint_id"), c.Query("status"), c.Query("before"), limit(c))
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) Replay(c *gin.Context) {
	reply(c, http.StatusAccepted, gin.H{"replayed": 1}, a.Store.Replay(c, project(c), c.Param("id")))
}

func (a *API) BulkReplay(c *gin.Context) {
	var f repository.ReplayFilter
	if !bind(c, &f) {
		return
	}
	n, err := a.Store.BulkReplay(c, project(c), f)
	reply(c, http.StatusAccepted, gin.H{"replayed": n}, err)
}

// Confirm is called by the receiver once it has finished processing.
func (a *API) Confirm(c *gin.Context) {
	if !a.Vault.CheckConfirm(c.Param("id"), c.Param("sig")) {
		fail(c, http.StatusNotFound, "not found")
		return
	}
	reply(c, http.StatusNoContent, nil, a.Store.Confirm(c, c.Param("id")))
}

func (a *API) ListIssues(c *gin.Context) {
	list, err := a.Store.Issues(c, project(c), c.Query("all") == "true")
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) ResolveIssue(c *gin.Context) {
	reply(c, http.StatusNoContent, nil, a.Store.ResolveIssueByID(c, project(c), c.Param("id")))
}

func (a *API) Stats(c *gin.Context) {
	s, err := a.Store.Stats(c, project(c))
	reply(c, 200, gin.H{"last_24_hours": s}, err)
}
