package handlers

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/models"
	"github.com/dhawalhost/hookento/repository"
	"github.com/dhawalhost/hookento/transform"
	"github.com/dhawalhost/hookento/utility"
	"github.com/gin-gonic/gin"
)

// --- admin ---

func (a *API) ListProjects(c *gin.Context) {
	list, err := a.Store.Projects(c)
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) UpdateProject(c *gin.Context) {
	var r struct {
		MonthlyLimit *int64 `json:"monthly_limit" binding:"required,min=0"`
	}
	if !bind(c, &r) {
		return
	}
	p, err := a.Store.SetLimit(c, c.Param("id"), *r.MonthlyLimit)
	if err == nil {
		err = a.Store.ResolveIssue(c, p.ID, "limit_reached", p.ID)
	}
	reply(c, 200, p, err)
}

// --- keys and usage ---

func (a *API) ListKeys(c *gin.Context) {
	list, err := a.Store.Keys(c, project(c))
	reply(c, 200, gin.H{"data": list}, err)
}

func (a *API) CreateKey(c *gin.Context) {
	var r struct {
		Name string `json:"name" binding:"required,max=100"`
		Role string `json:"role" binding:"required,oneof=full send read"`
	}
	if !bind(c, &r) {
		return
	}
	k, key, err := a.Store.CreateKey(c, project(c), r.Name, r.Role)
	reply(c, http.StatusCreated, gin.H{"key": k, "api_key": key}, err)
}

func (a *API) RevokeKey(c *gin.Context) {
	err := a.Store.RevokeKey(c, project(c), c.Param("id"))
	if errors.Is(err, repository.ErrLastKey) {
		fail(c, http.StatusConflict, err.Error())
		return
	}
	reply(c, http.StatusNoContent, nil, err)
}

func (a *API) Usage(c *gin.Context) {
	u, err := a.Store.Usage(c, project(c))
	reply(c, 200, u, err)
}

// PreviewTemplate shows what a template makes of a payload, without sending anything.
func (a *API) PreviewTemplate(c *gin.Context) {
	var r struct {
		Template string          `json:"template" binding:"required"`
		Payload  json.RawMessage `json:"payload" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	out, err := transform.Apply(r.Template, r.Payload)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	c.JSON(200, gin.H{"result": json.RawMessage(out)})
}

// --- customer portal ---

type portalClaim struct {
	Project  string `json:"p"`
	Customer string `json:"c"`
	Expires  int64  `json:"e"`
}

// CreatePortalLink makes a signed link that lets one customer manage their own endpoints.
// The token sits after the #, so it stays out of server logs and Referer headers.
func (a *API) CreatePortalLink(c *gin.Context) {
	var r struct {
		Customer string `json:"customer" binding:"required"`
		Hours    int    `json:"hours" binding:"omitempty,min=1,max=168"`
	}
	if !bind(c, &r) {
		return
	}
	if r.Customer == models.AlertsCustomer {
		fail(c, 400, models.AlertsCustomer+" is reserved")
		return
	}
	if r.Hours == 0 {
		r.Hours = 24
	}
	exp := time.Now().Add(time.Duration(r.Hours) * time.Hour)
	b, err := json.Marshal(portalClaim{project(c), r.Customer, exp.Unix()})
	p := base64.RawURLEncoding.EncodeToString(b)
	reply(c, http.StatusCreated, gin.H{"url": a.Config.PublicURL + "/portal#" + p + "." + a.Vault.ConfirmSig("portal:"+p), "expires_at": exp.UTC()}, err)
}

func (a *API) RequirePortal(c *gin.Context) {
	p, sig, _ := strings.Cut(bearer(c), ".")
	var claim portalClaim
	b, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil || !a.Vault.CheckConfirm("portal:"+p, sig) || json.Unmarshal(b, &claim) != nil || claim.Customer == "" || time.Now().Unix() > claim.Expires {
		fail(c, http.StatusUnauthorized, "this link has expired; ask for a new one")
		return
	}
	c.Set("project", claim.Project)
	c.Set("customer", claim.Customer)
}

// OwnEndpoint stops a customer from reaching anyone else's endpoint.
func (a *API) OwnEndpoint(c *gin.Context) {
	e, err := a.Store.Endpoint(c, project(c), c.Param("id"))
	if err == nil && e.Customer != c.GetString("customer") {
		err = repository.ErrNotFound
	}
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	c.Set("endpoint", e)
}

const portalEndpoints = 20

// Customers can only set where events go, which ones, and whether to pause.
type portalInput struct {
	URL        *string   `json:"url"`
	EventTypes *[]string `json:"event_types"`
	Status     *string   `json:"status" binding:"omitempty,oneof=active paused"`
}

func (in portalInput) apply(e *models.Endpoint) {
	set(&e.URL, in.URL)
	set(&e.EventTypes, in.EventTypes)
	set(&e.Status, in.Status)
}

func (a *API) PortalHome(c *gin.Context) {
	list, err := a.Store.Endpoints(c, project(c), c.GetString("customer"), "")
	reply(c, 200, gin.H{"customer": c.GetString("customer"), "endpoints": list}, err)
}

func (a *API) PortalCreate(c *gin.Context) {
	var in portalInput
	if !bind(c, &in) {
		return
	}
	e := models.Endpoint{ProjectID: project(c), Customer: c.GetString("customer"), MaxAttempts: 10, TimeoutSeconds: 15, Status: "active"}
	in.apply(&e)
	if err := a.checkEndpoint(e); err != nil {
		fail(c, 400, err.Error())
		return
	}
	have, err := a.Store.Endpoints(c, e.ProjectID, e.Customer, "")
	if err == nil && len(have) >= portalEndpoints {
		fail(c, http.StatusConflict, "you've reached the limit of 20 endpoints")
		return
	}
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	secret := utility.NewSigningSecret()
	out, err := a.Store.CreateEndpoint(c, e, a.Vault.Seal(secret))
	reply(c, http.StatusCreated, gin.H{"endpoint": out, "signing_secret": secret}, err)
}

func (a *API) PortalUpdate(c *gin.Context) {
	var in portalInput
	if !bind(c, &in) {
		return
	}
	e := c.MustGet("endpoint").(models.Endpoint)
	in.apply(&e)
	if err := a.checkEndpoint(e); err != nil {
		fail(c, 400, err.Error())
		return
	}
	e, err := a.Store.UpdateEndpoint(c, e)
	reply(c, 200, e, err)
}

func (a *API) PortalReplay(c *gin.Context) {
	if _, err := a.Store.DeliveryForCustomer(c, project(c), c.GetString("customer"), c.Param("id")); err != nil {
		reply(c, 0, nil, err)
		return
	}
	a.Replay(c)
}
