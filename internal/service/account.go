package service

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"sync"
	"time"

	"github.com/dhawalhost/gokit/crypto"
	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/hookento/internal/domain"
)

// AccountStore is what Accounts needs from storage.
type AccountStore interface {
	CreateUser(ctx context.Context, email string, hash []byte, invite string) (string, error)
	UserByEmail(ctx context.Context, email string) (domain.User, error)
	SetPassword(ctx context.Context, user string, hash []byte) error
	ResetPassword(ctx context.Context, token string, hash []byte) (user string, err error)
	CreateLink(ctx context.Context, l domain.Link, life time.Duration) (string, error)
	Join(ctx context.Context, user, token string) error
	CreateSession(ctx context.Context, user string, life time.Duration) (string, error)
	SessionUser(ctx context.Context, token string) (domain.User, error)
	DeleteSession(ctx context.Context, token string) error
	LoginBlocked(ctx context.Context, email string) (bool, error)
	LoginFailed(ctx context.Context, email string) error
	UserProjects(ctx context.Context, user string) ([]domain.Membership, error)
	MemberRole(ctx context.Context, project, user string) (string, error)
	CreateProjectFor(ctx context.Context, user, name string, monthlyLimit int64, most int) (string, error)
	Members(ctx context.Context, project string) ([]domain.Member, error)
	ChangeMember(ctx context.Context, project, user, role string) error
}

const (
	// SessionLife is how long someone stays signed in.
	SessionLife = 14 * 24 * time.Hour
	inviteLife  = 7 * 24 * time.Hour
	resetLife   = time.Hour
	maxProjects = 10
)

// Accounts manages people: signing in, projects they belong to, and invitations.
type Accounts struct {
	store      AccountStore
	publicURL  string
	openSignup bool
	freeEvents int64
	hashing    chan struct{} // hashing is slow on purpose, so only a few run at once
}

// AccountOptions are the operator's choices about accounts.
type AccountOptions struct {
	PublicURL  string
	OpenSignup bool
	FreeEvents int64
}

// NewAccounts returns an Accounts service.
func NewAccounts(s AccountStore, o AccountOptions) *Accounts {
	return &Accounts{store: s, publicURL: o.PublicURL, openSignup: o.OpenSignup, freeEvents: o.FreeEvents, hashing: make(chan struct{}, 4)}
}

// decoy is checked when there is no account, and costs as much as a real password.
var decoy = sync.OnceValues(func() (string, error) { return crypto.HashPassword("no account has this password") })

func (s *Accounts) hash(p string) ([]byte, error) {
	if len(p) < 10 || len(p) > 72 {
		return nil, domain.Invalid("use a password of 10 to 72 characters")
	}
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	h, err := crypto.HashPassword(p)
	return []byte(h), err
}

func (s *Accounts) matches(hash []byte, p string) bool {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	return crypto.CheckPassword(p, string(hash)) == nil
}

func normal(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// OpenSignup reports whether anyone may create an account.
func (s *Accounts) OpenSignup() bool { return s.openSignup }

// SignUp creates an account and signs it in. trusted means the operator vouched for it.
func (s *Accounts) SignUp(ctx context.Context, email, password, invite string, trusted bool) (session string, err error) {
	email = normal(email)
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email || len(email) > 254 {
		return "", domain.Invalid("enter a valid email address")
	}
	if !s.openSignup && invite == "" && !trusted {
		return "", apperr.Forbidden("SIGNUP_CLOSED", "you need an invitation or the admin token to create an account here")
	}
	hash, err := s.hash(password)
	if err != nil {
		return "", err
	}
	id, err := s.store.CreateUser(ctx, email, hash, invite)
	if err != nil {
		return "", err
	}
	return s.store.CreateSession(ctx, id, SessionLife)
}

// SignIn checks a password and starts a session.
func (s *Accounts) SignIn(ctx context.Context, email, password string) (session string, err error) {
	email = normal(email)
	blocked, err := s.store.LoginBlocked(ctx, email)
	if err != nil {
		return "", err
	}
	if blocked {
		return "", apperr.TooManyRequests("TOO_MANY_TRIES", "too many wrong passwords; try again in 15 minutes")
	}
	u, err := s.store.UserByEmail(ctx, email)
	if errors.Is(err, domain.ErrNotFound) {
		// Takes as long as a real check, so timing doesn't reveal who has an account.
		d, err := decoy()
		if err != nil {
			return "", err
		}
		u.Hash = []byte(d)
	} else if err != nil {
		return "", err
	}
	if !s.matches(u.Hash, password) || u.ID == "" {
		if err := s.store.LoginFailed(ctx, email); err != nil {
			return "", err
		}
		return "", apperr.Unauthorized("WRONG_PASSWORD", "wrong email or password")
	}
	return s.store.CreateSession(ctx, u.ID, SessionLife)
}

// SignOut ends one session.
func (s *Accounts) SignOut(ctx context.Context, session string) error {
	return s.store.DeleteSession(ctx, session)
}

// User returns who a session belongs to.
func (s *Accounts) User(ctx context.Context, session string) (domain.User, error) {
	if session == "" {
		return domain.User{}, domain.ErrSignIn
	}
	u, err := s.store.SessionUser(ctx, session)
	if errors.Is(err, domain.ErrNotFound) {
		err = domain.ErrSignIn
	}
	return u, err
}

// ChangePassword signs out every device and returns a new session for this one.
func (s *Accounts) ChangePassword(ctx context.Context, u domain.User, current, next string) (session string, err error) {
	if !s.matches(u.Hash, current) {
		return "", apperr.Forbidden("WRONG_PASSWORD", "the current password is wrong")
	}
	hash, err := s.hash(next)
	if err != nil {
		return "", err
	}
	if err := s.store.SetPassword(ctx, u.ID, hash); err != nil {
		return "", err
	}
	return s.store.CreateSession(ctx, u.ID, SessionLife)
}

// ResetLink makes a one-time link for the operator to pass on.
func (s *Accounts) ResetLink(ctx context.Context, email string) (string, error) {
	u, err := s.store.UserByEmail(ctx, normal(email))
	if err != nil {
		return "", err
	}
	token, err := s.store.CreateLink(ctx, domain.Link{Kind: "reset", UserID: &u.ID}, resetLife)
	return s.publicURL + "/#/reset/" + token, err
}

// ResetPassword uses a reset link and signs the person in.
func (s *Accounts) ResetPassword(ctx context.Context, token, password string) (session string, err error) {
	hash, err := s.hash(password)
	if err != nil {
		return "", err
	}
	id, err := s.store.ResetPassword(ctx, token, hash)
	if err != nil {
		return "", err
	}
	return s.store.CreateSession(ctx, id, SessionLife)
}

// Projects lists what a user belongs to.
func (s *Accounts) Projects(ctx context.Context, user string) ([]domain.Membership, error) {
	return s.store.UserProjects(ctx, user)
}

// CreateProject makes a project owned by the user.
func (s *Accounts) CreateProject(ctx context.Context, user, name string) (string, error) {
	return s.store.CreateProjectFor(ctx, user, name, s.freeEvents, maxProjects)
}

// Role returns what a user may do in a project, or ErrNotFound for outsiders.
func (s *Accounts) Role(ctx context.Context, project, user string) (string, error) {
	return s.store.MemberRole(ctx, project, user)
}

// Invite makes a one-time link to join a project.
func (s *Accounts) Invite(ctx context.Context, project, role string) (string, time.Time, error) {
	token, err := s.store.CreateLink(ctx, domain.Link{Kind: "invite", ProjectID: &project, Role: &role}, inviteLife)
	return s.publicURL + "/#/join/" + token, time.Now().Add(inviteLife).UTC(), err
}

// Join accepts an invitation.
func (s *Accounts) Join(ctx context.Context, user, invite string) error {
	return s.store.Join(ctx, user, invite)
}

// Members lists who is in a project.
func (s *Accounts) Members(ctx context.Context, project string) ([]domain.Member, error) {
	return s.store.Members(ctx, project)
}

// SetRole changes a member's role.
func (s *Accounts) SetRole(ctx context.Context, project, user, role string) error {
	return s.store.ChangeMember(ctx, project, user, role)
}

// RemoveMember takes someone out of a project.
func (s *Accounts) RemoveMember(ctx context.Context, project, user string) error {
	return s.store.ChangeMember(ctx, project, user, "")
}
