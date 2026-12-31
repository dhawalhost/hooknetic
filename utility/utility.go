package utility

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/google/uuid"
)

// NewID returns a prefixed, time-ordered ID.
func NewID(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(uuid.Must(uuid.NewV7()).String(), "-", "")
}

func RandomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func NewToken() string { return base64.RawURLEncoding.EncodeToString(RandomBytes(32)) }

// NewSigningSecret returns a secret in Standard Webhooks format.
func NewSigningSecret() string { return "whsec_" + base64.StdEncoding.EncodeToString(RandomBytes(32)) }

func Hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func HMAC(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

// Vault encrypts secrets at rest and signs confirmation links.
type Vault struct {
	aead    cipher.AEAD
	signKey []byte
}

func NewVault(master string) (*Vault, error) {
	block, err := aes.NewCipher(HMAC([]byte(master), []byte("hooknetic/encrypt")))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead, signKey: HMAC([]byte(master), []byte("hooknetic/confirm"))}, nil
}

func (v *Vault) Seal(s string) []byte {
	if s == "" {
		return nil
	}
	nonce := RandomBytes(v.aead.NonceSize())
	return v.aead.Seal(nonce, nonce, []byte(s), nil)
}

func (v *Vault) Open(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	n := v.aead.NonceSize()
	if len(b) < n {
		return "", errors.New("stored secret is corrupt")
	}
	p, err := v.aead.Open(nil, b[:n], b[n:], nil)
	return string(p), err
}

func (v *Vault) ConfirmSig(id string) string {
	return hex.EncodeToString(HMAC(v.signKey, []byte(id)))
}

func (v *Vault) CheckConfirm(id, sig string) bool {
	return hmac.Equal([]byte(v.ConfirmSig(id)), []byte(sig))
}
