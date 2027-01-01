// Package handler translates between HTTP and the services. It holds no business rules.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-playground/validator/v10"
	"go.uber.org/zap"

	apperr "github.com/dhawalhost/gokit/errors"
	"github.com/dhawalhost/gokit/middleware"
	"github.com/dhawalhost/gokit/response"
	kitvalidator "github.com/dhawalhost/gokit/validator"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/license"
	"github.com/dhawalhost/hookento/internal/service"
)

const maxBody = 5 << 20

// Services is everything the handlers call.
type Services struct {
	Sources   *service.Sources
	Endpoints *service.Endpoints
	Events    *service.Events
	Issues    *service.Issues
	Projects  *service.Projects
	Accounts  *service.Accounts
	License   *license.Status
}

// Handler serves the API and the dashboard.
type Handler struct {
	Services
	adminToken    string
	secureCookies bool
	log           *zap.Logger
}

// New returns a Handler.
func New(s Services, adminToken string, secureCookies bool, log *zap.Logger) *Handler {
	return &Handler{s, adminToken, secureCookies, log}
}

// identity is who a request is for, worked out by middleware.
type identity struct {
	project  string
	role     string // full, member, send or read
	customer string // set only in the portal
	user     domain.User
}

type identityKey struct{}

func who(r *http.Request) identity {
	id, _ := r.Context().Value(identityKey{}).(identity)
	return id
}

func as(r *http.Request, id identity) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), identityKey{}, id))
}

// handle lets a handler return its error, so each one is answered and logged the same way.
func (h *Handler) handle(f func(http.ResponseWriter, *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := f(w, r); err != nil {
			h.fail(w, r, err)
		}
	}
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if _, ok := apperr.IsAppError(err); !ok {
		h.log.Error("request failed", zap.String("request_id", middleware.RequestIDFromContext(r.Context())), zap.Error(err))
	}
	apperr.WriteError(w, r, err)
}

// guard builds middleware that may replace the request or refuse it.
func (h *Handler) guard(f func(*http.Request) (*http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r2, err := f(r)
			if err != nil {
				h.fail(w, r, err)
				return
			}
			next.ServeHTTP(w, r2)
		})
	}
}

// bind reads and validates a JSON body.
func bind(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	err := kitvalidator.Default.Bind(r, dst)
	var fields validator.ValidationErrors
	var large *http.MaxBytesError
	var typ *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &fields):
		f := fields[0]
		name := snake(f.Field())
		switch f.Tag() {
		case "required":
			return domain.Invalid(name + " is required")
		case "oneof":
			return domain.Invalid(name + " must be one of: " + strings.ReplaceAll(f.Param(), " ", ", "))
		case "min", "max":
			unit := ""
			if k := f.Kind(); k == reflect.String {
				unit = " characters"
			} else if k == reflect.Slice {
				unit = " items"
			}
			return domain.Invalid(name + " must be at " + map[string]string{"min": "least ", "max": "most "}[f.Tag()] + f.Param() + unit)
		}
		return domain.Invalid(name + " isn't valid")
	case errors.As(err, &large):
		return apperr.New(http.StatusRequestEntityTooLarge, "TOO_LARGE", "the request is over 5 MB")
	case errors.As(err, &typ):
		return domain.Invalid(typ.Field + " has the wrong type")
	case errors.Is(err, io.EOF):
		return domain.Invalid("the request needs a JSON body")
	}
	return domain.Invalid("the request body isn't valid JSON")
}

// snake turns a Go field name such as MaxAttempts or PollAPIKey into its JSON name.
func snake(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i, c := range r {
		if i > 0 && unicode.IsUpper(c) && (unicode.IsLower(r[i-1]) || (i+1 < len(r) && unicode.IsLower(r[i+1]))) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// writeList answers with a list. gokit's envelope drops an empty list, and clients
// shouldn't have to tell "none" from "missing".
func writeList[T any](w http.ResponseWriter, r *http.Request, data []T) error {
	if data == nil {
		data = []T{}
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(struct {
		Success   bool   `json:"success"`
		Data      []T    `json:"data"`
		RequestID string `json:"request_id,omitempty"`
	}{true, data, middleware.RequestIDFromContext(r.Context())})
}

func ok(w http.ResponseWriter, r *http.Request, status int, data any, err error) error {
	if err != nil {
		return err
	}
	response.JSON(w, r, status, data)
	return nil
}

func list[T any](w http.ResponseWriter, r *http.Request, data []T, err error) error {
	if err != nil {
		return err
	}
	return writeList(w, r, data)
}

func done(w http.ResponseWriter, err error) error {
	if err != nil {
		return err
	}
	response.NoContent(w)
	return nil
}

func limit(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 1 {
		return 50
	}
	return min(n, 200)
}

type object = map[string]any
