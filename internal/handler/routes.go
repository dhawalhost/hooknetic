package handler

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dhawalhost/hookento/internal/web"
)

// Router returns every route. slow is applied to requests that check passwords or tokens.
func (h *Handler) Router(slow func(http.Handler) http.Handler) http.Handler {
	r := chi.NewRouter()
	r.Get("/", web.File("index.html"))
	r.Get("/portal", web.File("portal.html"))
	for _, f := range []string{"app.js", "ui.js", "portal.js", "app.css", "icon.svg"} {
		r.Get("/assets/"+f, web.File(f))
	}
	r.Post("/in/{token}", h.handle(h.receive))
	r.Post("/confirm/{id}/{sig}", h.handle(h.confirm))

	r.Route("/admin", func(r chi.Router) {
		r.Use(slow, h.guard(h.requireAdmin))
		r.Post("/projects", h.handle(h.adminCreateProject))
		r.Get("/projects", h.handle(h.adminListProjects))
		r.Patch("/projects/{id}", h.handle(h.adminUpdateProject))
		r.Post("/reset-links", h.handle(h.adminResetLink))
	})

	r.Route("/auth", func(r chi.Router) {
		r.Get("/options", h.handle(h.authOptions))
		r.Group(func(r chi.Router) {
			r.Use(slow, h.guard(h.fromDashboard))
			r.Post("/signup", h.handle(h.signUp))
			r.Post("/signin", h.handle(h.signIn))
			r.Post("/reset", h.handle(h.resetPassword))
		})
		r.With(h.guard(h.fromDashboard)).Post("/signout", h.handle(h.signOut))
		r.Group(func(r chi.Router) {
			r.Use(h.guard(h.requireUser))
			r.Get("/me", h.handle(h.me))
			r.With(slow).Post("/password", h.handle(h.changePassword))
			r.Post("/projects", h.handle(h.createOwnProject))
			r.Post("/join", h.handle(h.joinProject))
		})
	})

	r.Route("/v1", func(r chi.Router) {
		r.Use(h.guard(h.requireProject))
		r.Post("/sources", h.handle(h.createSource))
		r.Get("/sources", h.handle(h.listSources))
		r.Get("/sources/{id}", h.handle(h.getSource))
		r.Delete("/sources/{id}", h.handle(h.deleteSource))
		r.Post("/sources/{id}/reconcile", h.handle(h.reconcile))

		r.Post("/endpoints", h.handle(h.createEndpoint))
		r.Get("/endpoints", h.handle(h.listEndpoints))
		r.Get("/endpoints/{id}", h.handle(h.getEndpoint))
		r.Patch("/endpoints/{id}", h.handle(h.updateEndpoint))
		r.Delete("/endpoints/{id}", h.handle(h.deleteEndpoint))
		r.Post("/endpoints/{id}/rotate-secret", h.handle(h.rotateSecret))

		r.Post("/events", h.handle(h.sendEvent))
		r.Get("/events", h.handle(h.listEvents))
		r.Get("/events/{id}", h.handle(h.getEvent))
		r.Get("/deliveries", h.handle(h.listDeliveries))
		r.Post("/deliveries/{id}/replay", h.handle(h.replay))
		r.Post("/replay", h.handle(h.bulkReplay))

		r.Get("/issues", h.handle(h.listIssues))
		r.Post("/issues/{id}/resolve", h.handle(h.resolveIssue))
		r.Get("/stats", h.handle(h.stats))
		r.Get("/usage", h.handle(h.usage))
		r.Get("/license", h.handle(h.license))
		r.Post("/templates/preview", h.handle(h.previewTemplate))
		r.Post("/portal-links", h.handle(h.createPortalLink))
		r.Get("/keys", h.handle(h.listKeys))
		r.Get("/members", h.handle(h.listMembers))

		r.Group(func(r chi.Router) {
			r.Use(h.guard(h.requireOwner))
			r.Post("/keys", h.handle(h.createKey))
			r.Delete("/keys/{id}", h.handle(h.revokeKey))
			r.Post("/invites", h.handle(h.invite))
			r.Patch("/members/{id}", h.handle(h.changeMember))
			r.Delete("/members/{id}", h.handle(h.removeMember))
		})
	})

	r.Route("/portal-api", func(r chi.Router) {
		r.Use(h.guard(h.requirePortal))
		r.Get("/home", h.handle(h.portalHome))
		r.Post("/endpoints", h.handle(h.portalCreate))
		r.Patch("/endpoints/{id}", h.handle(h.portalUpdate))
		r.Delete("/endpoints/{id}", h.handle(h.deleteEndpoint))
		r.Post("/endpoints/{id}/rotate-secret", h.handle(h.rotateSecret))
		r.Get("/events", h.handle(h.listEvents))
		r.Get("/events/{id}", h.handle(h.getEvent))
		r.Post("/deliveries/{id}/replay", h.handle(h.replay))
	})
	return r
}
