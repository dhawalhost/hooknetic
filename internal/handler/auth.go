package handler

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/security"
	"github.com/dhawalhost/hookento/internal/service"
)

const (
	sessionCookie = "hookento_session"
	projectHeader = "X-Hookento-Project"
)

func bearer(r *http.Request) string {
	t, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return t
}

func (h *Handler) isAdmin(token string) bool {
	return subtle.ConstantTimeCompare(security.Hash(token), security.Hash(h.adminToken)) == 1
}

func (h *Handler) requireAdmin(r *http.Request) (*http.Request, error) {
	if !h.isAdmin(bearer(r)) {
		return nil, domain.ErrBadAdmin
	}
	return r, nil
}

// fromDashboard refuses requests without a header that another website's form can't add,
// so nobody can be signed in to someone else's account by a page they visit.
func (h *Handler) fromDashboard(r *http.Request) (*http.Request, error) {
	if r.Header.Get(projectHeader) == "" {
		return nil, apperr.Forbidden("MISSING_HEADER", "missing "+projectHeader+" header")
	}
	return r, nil
}

// session finds the signed-in user. It needs that same header, on top of the cookie
// being same-site only.
func (h *Handler) session(r *http.Request) (domain.User, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || r.Header.Get(projectHeader) == "" {
		return domain.User{}, domain.ErrSignIn
	}
	return h.Accounts.User(r.Context(), c.Value)
}

func (h *Handler) requireUser(r *http.Request) (*http.Request, error) {
	u, err := h.session(r)
	if err != nil {
		return nil, err
	}
	return as(r, identity{user: u}), nil
}

// requireProject accepts an API key, or a signed-in member of the project named in the header.
func (h *Handler) requireProject(r *http.Request) (*http.Request, error) {
	if r.Header.Get("Authorization") != "" {
		project, role, err := h.Projects.ForKey(r.Context(), bearer(r))
		if err != nil {
			return nil, err
		}
		sending := r.Method == http.MethodPost && r.URL.Path == "/v1/events"
		switch {
		case role == "read" && r.Method != http.MethodGet:
			return nil, apperr.Forbidden("READ_ONLY_KEY", "this API key is limited to reading")
		case role == "send" && !sending:
			return nil, apperr.Forbidden("SEND_ONLY_KEY", "this API key is limited to sending events")
		}
		return as(r, identity{project: project, role: role}), nil
	}
	u, err := h.session(r)
	if err != nil {
		return nil, err
	}
	project := r.Header.Get(projectHeader)
	role, err := h.Accounts.Role(r.Context(), project, u.ID)
	if err != nil {
		return nil, err
	}
	if role == "viewer" && r.Method != http.MethodGet {
		return nil, apperr.Forbidden("VIEW_ONLY", "your role in this project is view only")
	}
	return as(r, identity{project: project, user: u, role: map[string]string{"owner": "full", "member": "member", "viewer": "read"}[role]}), nil
}

// requireOwner guards things that could give someone more access than they have.
func (h *Handler) requireOwner(r *http.Request) (*http.Request, error) {
	if who(r).role != "full" {
		return nil, domain.ErrOwnerOnly
	}
	return r, nil
}

// requirePortal limits everything after it to the customer named in the signed link.
func (h *Handler) requirePortal(r *http.Request) (*http.Request, error) {
	project, customer, err := h.Projects.OpenPortal(bearer(r))
	if err != nil {
		return nil, err
	}
	return as(r, identity{project: project, customer: customer}), nil
}

func (h *Handler) setCookie(w http.ResponseWriter, token string, age time.Duration) {
	//nolint:gosec // Secure is off only when the service itself is set up on http://, for development
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(age.Seconds()), HttpOnly: true,
		Secure: h.secureCookies, SameSite: http.SameSiteStrictMode})
}

func (h *Handler) signedIn(w http.ResponseWriter, r *http.Request, session string, err error) error {
	if err != nil {
		return err
	}
	h.setCookie(w, session, service.SessionLife)
	return ok(w, r, http.StatusOK, object{"signed_in": true}, nil)
}

func (h *Handler) authOptions(w http.ResponseWriter, r *http.Request) error {
	return ok(w, r, http.StatusOK, object{"open_signup": h.Accounts.OpenSignup()}, nil)
}

func (h *Handler) signUp(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email      string `json:"email" validate:"required"`
		Password   string `json:"password" validate:"required"`
		Invite     string `json:"invite"`
		AdminToken string `json:"admin_token"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	s, err := h.Accounts.SignUp(r.Context(), in.Email, in.Password, in.Invite, h.isAdmin(in.AdminToken))
	return h.signedIn(w, r, s, err)
}

func (h *Handler) signIn(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email    string `json:"email" validate:"required"`
		Password string `json:"password" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	s, err := h.Accounts.SignIn(r.Context(), in.Email, in.Password)
	return h.signedIn(w, r, s, err)
}

func (h *Handler) signOut(w http.ResponseWriter, r *http.Request) error {
	h.setCookie(w, "", -time.Second)
	if c, err := r.Cookie(sessionCookie); err == nil {
		return done(w, h.Accounts.SignOut(r.Context(), c.Value))
	}
	return done(w, nil)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	projects, err := h.Accounts.Projects(r.Context(), who(r).user.ID)
	return ok(w, r, http.StatusOK, object{"user": who(r).user, "projects": projects}, err)
}

func (h *Handler) createOwnProject(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Name string `json:"name" validate:"required,max=100"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	id, err := h.Accounts.CreateProject(r.Context(), who(r).user.ID, in.Name)
	return ok(w, r, http.StatusCreated, object{"id": id}, err)
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Current string `json:"current" validate:"required"`
		New     string `json:"new" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	s, err := h.Accounts.ChangePassword(r.Context(), who(r).user, in.Current, in.New)
	return h.signedIn(w, r, s, err)
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Token    string `json:"token" validate:"required"`
		Password string `json:"password" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	s, err := h.Accounts.ResetPassword(r.Context(), in.Token, in.Password)
	return h.signedIn(w, r, s, err)
}

func (h *Handler) joinProject(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Invite string `json:"invite" validate:"required"`
	}
	if err := bind(w, r, &in); err != nil {
		return err
	}
	return done(w, h.Accounts.Join(r.Context(), who(r).user.ID, in.Invite))
}
