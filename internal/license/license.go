// Package license issues and checks the keys that self-hosted customers run with.
// Checking is offline: a key is signed by the vendor and read with the public key
// built into the binary, so nothing phones home.
package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/internal/security"
)

// PublicKey is set when building a release:
//
//	go build -ldflags "-X github.com/dhawalhost/hookento/internal/license.PublicKey=..." ./cmd/server
//
// Without it the build asks for no licence, which suits development and your own hosting.
var PublicKey string

const (
	prefix = "hkl_"
	// Grace keeps a customer running while a renewal is sorted out.
	Grace = 14 * 24 * time.Hour
	// TrialSends is how many events an unlicensed install may send each month.
	TrialSends = 1000
)

var enc = base64.RawURLEncoding

// License is what a licence key says.
type License struct {
	ID       string    `json:"id"`
	Customer string    `json:"customer"`
	Expires  time.Time `json:"expires"`
}

// NewKeys makes the key pair that licences are signed with.
func NewKeys() (public, private string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	return enc.EncodeToString(pub), enc.EncodeToString(priv), err
}

// Issue signs a licence key for a customer.
func Issue(private, customer string, expires time.Time) (string, error) {
	priv, err := enc.DecodeString(private)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("the private key isn't valid")
	}
	b, err := json.Marshal(License{ID: security.NewID("lic"), Customer: customer, Expires: expires.UTC().Truncate(time.Second)})
	if err != nil {
		return "", err
	}
	body := prefix + enc.EncodeToString(b)
	return body + "." + enc.EncodeToString(ed25519.Sign(priv, []byte(body))), nil
}

// Parse checks a licence key and returns what it says.
func Parse(public, key string) (l License, err error) {
	pub, err := enc.DecodeString(public)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return l, errors.New("this build has a broken licence public key")
	}
	body, sig, _ := strings.Cut(strings.TrimSpace(key), ".")
	s, err := enc.DecodeString(sig)
	if err != nil || !strings.HasPrefix(body, prefix) || !ed25519.Verify(pub, []byte(body), s) {
		return l, errors.New("the licence key isn't valid; check that all of it was copied")
	}
	b, err := enc.DecodeString(strings.TrimPrefix(body, prefix))
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal(b, &l)
}

// Status describes an install. A nil *Status needs no licence.
type Status struct {
	license License
	problem string
}

// Load reads the licence an install was started with.
func Load(key string) *Status {
	if PublicKey == "" {
		return nil
	}
	if key == "" {
		return &Status{problem: "No licence key is set."}
	}
	l, err := Parse(PublicKey, key)
	if err != nil {
		return &Status{problem: err.Error()}
	}
	return &Status{license: l}
}

// View is a licence's state, for people to read.
type View struct {
	State    string     `json:"state"` // not_needed, active, grace, expired or missing
	Customer string     `json:"customer,omitempty"`
	Expires  *time.Time `json:"expires,omitempty"`
	Problem  string     `json:"problem,omitempty"`
}

// View describes the licence at a point in time.
func (s *Status) View(now time.Time) View {
	if s == nil {
		return View{State: "not_needed"}
	}
	if s.problem != "" {
		return View{State: "missing", Problem: s.problem}
	}
	v := View{State: "active", Customer: s.license.Customer, Expires: &s.license.Expires}
	if now.After(s.license.Expires.Add(Grace)) {
		v.State = "expired"
	} else if now.After(s.license.Expires) {
		v.State = "grace"
	}
	return v
}

// Limited reports whether sending is capped. Receiving is never affected.
func (s *Status) Limited(now time.Time) bool {
	st := s.View(now).State
	return st == "missing" || st == "expired"
}
