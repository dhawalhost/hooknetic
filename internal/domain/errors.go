// Package domain holds Hookento's types and rules. It knows nothing about HTTP or SQL.
package domain

import (
	"net/http"

	apperr "github.com/dhawalhost/gokit/errors"
)

// Errors that callers can act on. Anything else is an internal failure.
var (
	ErrNotFound     = apperr.NotFound("NOT_FOUND", "not found")
	ErrLastKey      = apperr.Conflict("LAST_KEY", "this is the only key with full access; create another one first")
	ErrLastOwner    = apperr.Conflict("LAST_OWNER", "a project needs at least one owner")
	ErrEmailTaken   = apperr.Conflict("EMAIL_TAKEN", "that email already has an account")
	ErrTooMany      = apperr.Conflict("LIMIT_REACHED", "you've reached the limit of projects you can create")
	ErrBadLink      = apperr.New(http.StatusGone, "LINK_EXPIRED", "this link has expired or was already used")
	ErrSignIn       = apperr.Unauthorized("SIGN_IN_REQUIRED", "sign in, or send an API key")
	ErrBadKey       = apperr.Unauthorized("INVALID_API_KEY", "invalid API key")
	ErrBadAdmin     = apperr.Unauthorized("INVALID_ADMIN_TOKEN", "invalid admin token")
	ErrPortalLink   = apperr.Unauthorized("LINK_EXPIRED", "this link has expired; ask for a new one")
	ErrOwnerOnly    = apperr.Forbidden("OWNER_ONLY", "only a project owner can do this")
	ErrMonthlyLimit = apperr.TooManyRequests("MONTHLY_LIMIT", "this month's event limit is used up")
	ErrUnlicensed   = apperr.New(http.StatusPaymentRequired, "LICENSE_REQUIRED", "sending is limited without a current licence key; set APP_LICENSE")
)

// Invalid is a problem with what the caller sent.
func Invalid(message string) error { return apperr.BadRequest("INVALID_REQUEST", message) }
