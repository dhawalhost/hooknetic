// Package security holds tokens, encryption of stored secrets, and signed links.
package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/dhawalhost/gokit/crypto"
	"github.com/dhawalhost/gokit/idgen"
)

// NewID returns a prefixed, time-ordered ID.
func NewID(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(idgen.NewUUIDv7(), "-", "")
}

func random(n int) []byte {
	b, err := crypto.RandomBytes(n)
	if err != nil {
		panic(err) // without randomness nothing here is safe
	}
	return b
}

// NewToken returns an unguessable token that is safe in a URL.
func NewToken() string { return base64.RawURLEncoding.EncodeToString(random(32)) }

// NewSigningSecret returns a secret in Standard Webhooks format.
func NewSigningSecret() string { return "whsec_" + base64.StdEncoding.EncodeToString(random(32)) }

// Hash is for looking up random tokens, never for passwords.
func Hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// HMAC returns a raw HMAC-SHA256.
func HMAC(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

// Vault encrypts secrets at rest and signs links.
type Vault struct{ encKey, signKey []byte }

// NewVault derives separate keys for each use from one master secret.
func NewVault(master string) *Vault {
	return &Vault{HMAC([]byte(master), []byte("hookento/encrypt")), HMAC([]byte(master), []byte("hookento/confirm"))}
}

// Seal encrypts a secret. An empty secret stays empty.
func (v *Vault) Seal(s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	return crypto.Encrypt([]byte(s), v.encKey)
}

// Open reverses Seal.
func (v *Vault) Open(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	p, err := crypto.Decrypt(b, v.encKey)
	return string(p), err
}

// Sign returns a signature for a link's contents.
func (v *Vault) Sign(s string) string { return hex.EncodeToString(HMAC(v.signKey, []byte(s))) }

// Verify checks a signature from Sign.
func (v *Vault) Verify(s, sig string) bool { return hmac.Equal([]byte(v.Sign(s)), []byte(sig)) }
