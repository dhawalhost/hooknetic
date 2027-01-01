package routes

import (
	"github.com/dhawalhost/hookento/handlers"
	"github.com/dhawalhost/hookento/web"
	"github.com/gin-gonic/gin"
)

func SetupRoutes(r *gin.Engine, a *handlers.API) {
	r.GET("/", web.File("index.html"))
	r.GET("/portal", web.File("portal.html"))
	for _, f := range []string{"app.js", "ui.js", "portal.js", "app.css", "icon.svg"} {
		r.GET("/assets/"+f, web.File(f))
	}
	r.GET("/healthz", a.Health)
	r.POST("/in/:token", a.Ingest)
	r.POST("/confirm/:id/:sig", a.Confirm)
	r.POST("/admin/projects", a.RequireAdmin, a.CreateProject)
	r.GET("/admin/projects", a.RequireAdmin, a.ListProjects)
	r.PATCH("/admin/projects/:id", a.RequireAdmin, a.UpdateProject)

	r.POST("/admin/reset-links", a.RequireAdmin, a.CreateResetLink)

	r.GET("/auth/options", a.AuthOptions)
	r.POST("/auth/signup", a.FromDashboard, a.SignUp)
	r.POST("/auth/signin", a.FromDashboard, a.SignIn)
	r.POST("/auth/signout", a.FromDashboard, a.SignOut)
	r.POST("/auth/reset", a.FromDashboard, a.ResetPassword)
	me := r.Group("/auth", a.RequireUser)
	me.GET("/me", a.Me)
	me.POST("/password", a.ChangePassword)
	me.POST("/projects", a.CreateOwnProject)
	me.POST("/join", a.JoinProject)

	v1 := r.Group("/v1", a.RequireKey)
	v1.POST("/sources", a.CreateSource)
	v1.GET("/sources", a.ListSources)
	v1.GET("/sources/:id", a.GetSource)
	v1.DELETE("/sources/:id", a.DeleteSource)
	v1.POST("/sources/:id/reconcile", a.Reconcile)

	v1.POST("/endpoints", a.CreateEndpoint)
	v1.GET("/endpoints", a.ListEndpoints)
	v1.GET("/endpoints/:id", a.GetEndpoint)
	v1.PATCH("/endpoints/:id", a.UpdateEndpoint)
	v1.DELETE("/endpoints/:id", a.DeleteEndpoint)
	v1.POST("/endpoints/:id/rotate-secret", a.RotateSecret)

	v1.POST("/events", a.SendEvent)
	v1.GET("/events", a.ListEvents)
	v1.GET("/events/:id", a.GetEvent)
	v1.GET("/deliveries", a.ListDeliveries)
	v1.POST("/deliveries/:id/replay", a.Replay)
	v1.POST("/replay", a.BulkReplay)

	v1.GET("/issues", a.ListIssues)
	v1.POST("/issues/:id/resolve", a.ResolveIssue)
	v1.GET("/stats", a.Stats)
	v1.GET("/usage", a.Usage)
	v1.GET("/keys", a.ListKeys)
	v1.POST("/keys", a.RequireFull, a.CreateKey)
	v1.DELETE("/keys/:id", a.RequireFull, a.RevokeKey)
	v1.GET("/members", a.ListMembers)
	v1.POST("/invites", a.RequireFull, a.Invite)
	v1.PATCH("/members/:id", a.RequireFull, a.ChangeMember)
	v1.DELETE("/members/:id", a.RequireFull, a.RemoveMember)
	v1.GET("/license", a.LicenseStatus)
	v1.POST("/templates/preview", a.PreviewTemplate)
	v1.POST("/portal-links", a.CreatePortalLink)

	// Everything here is limited to the customer named in the signed link.
	p := r.Group("/portal-api", a.RequirePortal)
	p.GET("/home", a.PortalHome)
	p.POST("/endpoints", a.PortalCreate)
	p.PATCH("/endpoints/:id", a.OwnEndpoint, a.PortalUpdate)
	p.DELETE("/endpoints/:id", a.OwnEndpoint, a.DeleteEndpoint)
	p.POST("/endpoints/:id/rotate-secret", a.OwnEndpoint, a.RotateSecret)
	p.GET("/events", a.ListEvents)
	p.GET("/events/:id", a.GetEvent)
	p.POST("/deliveries/:id/replay", a.PortalReplay)
}
