// Package provider knows how each webhook sender signs, names and lists its events.
package provider

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/internal/security"
)

const tolerance = 5 * time.Minute

var errSig = errors.New("signature did not match")

// Names lists the supported providers.
var Names = []string{"stripe", "github", "shopify", "slack", "razorpay", "standard", "hmac", "none"}

// Known reports whether a provider is supported.
func Known(name string) bool {
	for _, n := range Names {
		if n == name {
			return true
		}
	}
	return false
}

// Verify checks a request against its provider's signing scheme.
func Verify(provider, secret, sigHeader string, h http.Header, body []byte) error {
	key := []byte(secret)
	switch provider {
	case "none":
		return nil
	case "stripe":
		var ts string
		var sigs []string
		for _, part := range strings.Split(h.Get("Stripe-Signature"), ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
			switch k {
			case "t":
				ts = v
			case "v1":
				sigs = append(sigs, v)
			}
		}
		if err := fresh(ts); err != nil {
			return err
		}
		want := security.HMAC(key, append([]byte(ts+"."), body...))
		for _, s := range sigs {
			if hexEqual(s, want) {
				return nil
			}
		}
		return errSig
	case "github":
		return check(hexEqual(strings.TrimPrefix(h.Get("X-Hub-Signature-256"), "sha256="), security.HMAC(key, body)))
	case "shopify":
		return check(b64Equal(h.Get("X-Shopify-Hmac-Sha256"), security.HMAC(key, body)))
	case "razorpay":
		return check(hexEqual(h.Get("X-Razorpay-Signature"), security.HMAC(key, body)))
	case "slack":
		ts := h.Get("X-Slack-Request-Timestamp")
		if err := fresh(ts); err != nil {
			return err
		}
		want := security.HMAC(key, append([]byte("v0:"+ts+":"), body...))
		return check(hexEqual(strings.TrimPrefix(h.Get("X-Slack-Signature"), "v0="), want))
	case "standard":
		id, ts := h.Get("webhook-id"), h.Get("webhook-timestamp")
		if err := fresh(ts); err != nil {
			return err
		}
		want, err := SignStandard(secret, id, ts, body)
		if err != nil {
			return err
		}
		for _, s := range strings.Fields(h.Get("webhook-signature")) {
			if hmac.Equal([]byte(s), []byte(want)) {
				return nil
			}
		}
		return errSig
	case "hmac":
		return check(hexEqual(strings.TrimPrefix(h.Get(sigHeader), "sha256="), security.HMAC(key, body)))
	}
	return errors.New("unknown provider")
}

// SignStandard returns one "v1,..." Standard Webhooks signature.
func SignStandard(secret, id, ts string, body []byte) (string, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil {
		return "", errors.New("signing secret must be base64, optionally prefixed with whsec_")
	}
	return "v1," + base64.StdEncoding.EncodeToString(security.HMAC(key, append([]byte(id+"."+ts+"."), body...))), nil
}

// Describe pulls the event's type and the sender's own ID out of a request.
func Describe(provider, idHeader string, h http.Header, body []byte) (typ, id string) {
	var b struct {
		ID      any    `json:"id"`
		EventID string `json:"event_id"`
		Type    string `json:"type"`
		Event   any    `json:"event"`
		Action  string `json:"action"`
	}
	// Field types vary by sender; whatever does decode is still used.
	_ = json.Unmarshal(body, &b)
	switch provider {
	case "stripe":
		id, _ = b.ID.(string)
		typ = b.Type
	case "github":
		typ, id = h.Get("X-GitHub-Event"), h.Get("X-GitHub-Delivery")
		if b.Action != "" {
			typ += "." + b.Action
		}
	case "shopify":
		typ, id = h.Get("X-Shopify-Topic"), h.Get("X-Shopify-Webhook-Id")
	case "razorpay":
		typ, _ = b.Event.(string)
		id = h.Get("X-Razorpay-Event-Id")
	case "slack":
		typ, id = b.Type, b.EventID
		if m, ok := b.Event.(map[string]any); ok {
			if t, ok := m["type"].(string); ok {
				typ = t
			}
		}
	case "standard":
		typ, id = b.Type, h.Get("webhook-id")
	default:
		typ = b.Type
		if idHeader != "" {
			id = h.Get(idHeader)
		}
	}
	if typ == "" {
		typ = "unknown"
	}
	return
}

func fresh(ts string) error {
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("missing or invalid signature timestamp")
	}
	if d := time.Since(time.Unix(n, 0)); d > tolerance || d < -tolerance {
		return errors.New("signature timestamp is outside the 5 minute window")
	}
	return nil
}

func check(ok bool) error {
	if ok {
		return nil
	}
	return errSig
}

func hexEqual(s string, want []byte) bool {
	b, err := hex.DecodeString(s)
	return err == nil && hmac.Equal(b, want)
}

func b64Equal(s string, want []byte) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && hmac.Equal(b, want)
}
