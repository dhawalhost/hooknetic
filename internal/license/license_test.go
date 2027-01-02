package license

import (
	"strings"
	"testing"
	"time"
)

func TestLicence(t *testing.T) {
	pub, priv, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	key, err := Issue(priv, "Acme", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if l, err := Parse(pub, key+"\n"); err != nil || l.Customer != "Acme" {
		t.Fatal(l, err)
	}
	_, other, _ := NewKeys()
	forged, _ := Issue(other, "Acme", now.Add(time.Hour))
	body, sig, _ := strings.Cut(key, ".")
	swapped, _ := Issue(priv, "Bob", now.Add(time.Hour))
	otherBody, _, _ := strings.Cut(swapped, ".")
	for _, bad := range []string{"", "hkl_", forged, body, otherBody + "." + sig, "x" + key} {
		if _, err := Parse(pub, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	defer func(old string) { PublicKey = old }(PublicKey)
	PublicKey = ""
	if s := Load(key); !s.Limited(now) {
		t.Error("a build without a public key must not accept any licence")
	}
	PublicKey = pub
	s := Load(key)
	for after, want := range map[time.Duration]string{0: "active", 2 * time.Hour: "grace", Grace + 2*time.Hour: "expired"} {
		if got := s.View(now.Add(after)).State; got != want {
			t.Errorf("after %v: %s, want %s", after, got, want)
		}
	}
	if s.Limited(now.Add(2*time.Hour)) || !s.Limited(now.Add(Grace+2*time.Hour)) || !Load("").Limited(now) || !Load("junk").Limited(now) {
		t.Error("wrong limits")
	}
}
