package handlers

import (
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/repository"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie = "hookento_session"
	maxProjects   = 10
	inviteLife    = 7 * 24 * time.Hour
	resetLife     = time.Hour
)

// Hashing is slow on purpose, so only a few run at once.
var hashing = make(chan struct{}, 4)

func hashPassword(p string) ([]byte, error) {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return bcrypt.GenerateFromPassword([]byte(p), 12)
}

var decoy, _ = bcrypt.GenerateFromPassword([]byte("no account has this password"), 12)

func passwordMatches(hash []byte, p string) bool {
	hashing <- struct{}{}
	defer func() { <-hashing }()
	return bcrypt.CompareHashAndPassword(hash, []byte(p)) == nil
}

func checkPassword(p string) error {
	if len(p) < 10 || len(p) > 72 {
		return errors.New("use a password of 10 to 72 characters")
	}
	return nil
}

func cleanEmail(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw || len(raw) > 254 {
		return "", errors.New("enter a valid email address")
	}
	return raw, nil
}

// accountReply turns the errors people can act on into plain answers.
func accountReply(c *gin.Context, code int, v any, err error) {
	switch {
	case errors.Is(err, repository.ErrBadLink):
		fail(c, http.StatusGone, err.Error())
	case errors.Is(err, repository.ErrEmailTaken), errors.Is(err, repository.ErrLastOwner), errors.Is(err, repository.ErrTooMany):
		fail(c, http.StatusConflict, err.Error())
	default:
		reply(c, code, v, err)
	}
}

func (a *API) setCookie(c *gin.Context, token string, age time.Duration) {
	http.SetCookie(c.Writer, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(age.Seconds()), HttpOnly: true,
		Secure: strings.HasPrefix(a.Config.PublicURL, "https://"), SameSite: http.SameSiteStrictMode})
}

func (a *API) signIn(c *gin.Context, user string) {
	token, err := a.Store.CreateSession(c, user)
	if err == nil {
		a.setCookie(c, token, repository.SessionLife)
	}
	accountReply(c, 200, gin.H{"id": user}, err)
}

// FromDashboard refuses requests without a header that another website's form can't add,
// so nobody can be signed in to someone else's account by a page they visit.
func (a *API) FromDashboard(c *gin.Context) {
	if c.GetHeader("X-Hookento-Project") == "" {
		fail(c, http.StatusForbidden, "missing X-Hookento-Project header")
	}
}

// session finds the signed-in user. It needs that same header, on top of the cookie
// being same-site only.
func (a *API) session(c *gin.Context) (repository.User, error) {
	token, err := c.Cookie(sessionCookie)
	if err != nil || token == "" || c.GetHeader("X-Hookento-Project") == "" {
		return repository.User{}, repository.ErrNotFound
	}
	return a.Store.SessionUser(c, token)
}

func (a *API) RequireUser(c *gin.Context) {
	u, err := a.session(c)
	if errors.Is(err, repository.ErrNotFound) {
		fail(c, http.StatusUnauthorized, "sign in first")
	} else if err != nil {
		reply(c, 0, nil, err)
	}
	c.Set("user", u)
}

// RequireMember lets a signed-in user act on the project named in the request header.
func (a *API) requireMember(c *gin.Context) {
	u, err := a.session(c)
	if errors.Is(err, repository.ErrNotFound) {
		fail(c, http.StatusUnauthorized, "sign in, or send an API key")
		return
	}
	id := c.GetHeader("X-Hookento-Project")
	role := ""
	if err == nil {
		role, err = a.Store.MemberRole(c, id, u.ID)
	}
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	if role == "viewer" && c.Request.Method != http.MethodGet {
		fail(c, http.StatusForbidden, "your role in this project is view only")
		return
	}
	c.Set("project", id)
	c.Set("role", map[string]string{"owner": "full", "member": "member", "viewer": "read"}[role])
}

// RequireFull guards things that could give someone more access than they have.
func (a *API) RequireFull(c *gin.Context) {
	if c.GetString("role") != "full" {
		fail(c, http.StatusForbidden, "only a project owner can do this")
	}
}

func user(c *gin.Context) repository.User { return c.MustGet("user").(repository.User) }

// AuthOptions tells the sign-in page what to offer.
func (a *API) AuthOptions(c *gin.Context) {
	c.JSON(200, gin.H{"open_signup": a.Config.OpenSignup})
}

func (a *API) SignUp(c *gin.Context) {
	var r struct {
		Email      string `json:"email" binding:"required"`
		Password   string `json:"password" binding:"required"`
		Invite     string `json:"invite"`
		AdminToken string `json:"admin_token"`
	}
	if !bind(c, &r) {
		return
	}
	email, err := cleanEmail(r.Email)
	if err == nil {
		err = checkPassword(r.Password)
	}
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	if !a.Config.OpenSignup && r.Invite == "" && !a.isAdmin(r.AdminToken) {
		fail(c, http.StatusForbidden, "you need an invitation or the admin token to create an account here")
		return
	}
	hash, err := hashPassword(r.Password)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	id, err := a.Store.CreateUser(c, email, hash, r.Invite)
	if err != nil {
		accountReply(c, 0, nil, err)
		return
	}
	a.signIn(c, id)
}

func (a *API) SignIn(c *gin.Context) {
	var r struct {
		Email    string `json:"email" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.Email))
	blocked, err := a.Store.LoginBlocked(c, email)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	if blocked {
		fail(c, http.StatusTooManyRequests, "too many wrong passwords; try again in 15 minutes")
		return
	}
	u, err := a.Store.UserByEmail(c, email)
	if errors.Is(err, repository.ErrNotFound) {
		u.Hash = decoy // takes as long as a real check, so timing doesn't reveal who has an account
	} else if err != nil {
		reply(c, 0, nil, err)
		return
	}
	if !passwordMatches(u.Hash, r.Password) || u.ID == "" {
		if err := a.Store.LoginFailed(c, email); err != nil {
			reply(c, 0, nil, err)
			return
		}
		fail(c, http.StatusUnauthorized, "wrong email or password")
		return
	}
	a.signIn(c, u.ID)
}

func (a *API) SignOut(c *gin.Context) {
	token, _ := c.Cookie(sessionCookie)
	err := a.Store.DeleteSession(c, token)
	a.setCookie(c, "", -time.Second)
	reply(c, http.StatusNoContent, nil, err)
}

func (a *API) Me(c *gin.Context) {
	list, err := a.Store.UserProjects(c, user(c).ID)
	reply(c, 200, gin.H{"user": user(c), "projects": list}, err)
}

func (a *API) CreateOwnProject(c *gin.Context) {
	var r struct {
		Name string `json:"name" binding:"required,max=100"`
	}
	if !bind(c, &r) {
		return
	}
	id, err := a.Store.CreateProjectFor(c, user(c).ID, r.Name, a.Config.FreeEvents, maxProjects)
	accountReply(c, http.StatusCreated, gin.H{"id": id}, err)
}

func (a *API) ChangePassword(c *gin.Context) {
	var r struct {
		Current string `json:"current" binding:"required"`
		New     string `json:"new" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	if err := checkPassword(r.New); err != nil {
		fail(c, 400, err.Error())
		return
	}
	if !passwordMatches(user(c).Hash, r.Current) {
		fail(c, http.StatusForbidden, "the current password is wrong")
		return
	}
	hash, err := hashPassword(r.New)
	if err == nil {
		err = a.Store.SetPassword(c, user(c).ID, hash)
	}
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	a.signIn(c, user(c).ID)
}

func (a *API) JoinProject(c *gin.Context) {
	var r struct {
		Invite string `json:"invite" binding:"required"`
	}
	if bind(c, &r) {
		accountReply(c, http.StatusNoContent, nil, a.Store.Join(c, user(c).ID, r.Invite))
	}
}

// CreateResetLink is for the operator to pass on, since the service sends no email yet.
func (a *API) CreateResetLink(c *gin.Context) {
	var r struct {
		Email string `json:"email" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	u, err := a.Store.UserByEmail(c, strings.ToLower(strings.TrimSpace(r.Email)))
	token := ""
	if err == nil {
		token, err = a.Store.CreateLink(c, repository.Link{Kind: "reset", UserID: &u.ID}, resetLife)
	}
	reply(c, http.StatusCreated, gin.H{"url": a.Config.PublicURL + "/#/reset/" + token}, err)
}

func (a *API) ResetPassword(c *gin.Context) {
	var r struct {
		Token    string `json:"token" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if !bind(c, &r) {
		return
	}
	if err := checkPassword(r.Password); err != nil {
		fail(c, 400, err.Error())
		return
	}
	hash, err := hashPassword(r.Password)
	if err != nil {
		reply(c, 0, nil, err)
		return
	}
	id, err := a.Store.ResetPassword(c, r.Token, hash)
	if err != nil {
		accountReply(c, 0, nil, err)
		return
	}
	a.signIn(c, id)
}

// --- members ---

func (a *API) ListMembers(c *gin.Context) {
	list, err := a.Store.Members(c, project(c))
	reply(c, 200, gin.H{"data": list}, err)
}

type roleInput struct {
	Role string `json:"role" binding:"required,oneof=owner member viewer"`
}

func (a *API) Invite(c *gin.Context) {
	var r roleInput
	if !bind(c, &r) {
		return
	}
	p := project(c)
	token, err := a.Store.CreateLink(c, repository.Link{Kind: "invite", ProjectID: &p, Role: &r.Role}, inviteLife)
	reply(c, http.StatusCreated, gin.H{"url": a.Config.PublicURL + "/#/join/" + token, "expires_at": time.Now().Add(inviteLife).UTC()}, err)
}

func (a *API) ChangeMember(c *gin.Context) {
	var r roleInput
	if bind(c, &r) {
		accountReply(c, http.StatusNoContent, nil, a.Store.ChangeMember(c, project(c), c.Param("id"), r.Role))
	}
}

func (a *API) RemoveMember(c *gin.Context) {
	accountReply(c, http.StatusNoContent, nil, a.Store.ChangeMember(c, project(c), c.Param("id"), ""))
}

func (a *API) LicenseStatus(c *gin.Context) { c.JSON(200, a.License.View(time.Now())) }
