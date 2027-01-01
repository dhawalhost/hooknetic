package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/handlers"
	"github.com/dhawalhost/hookento/license"
	"github.com/dhawalhost/hookento/routes"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
)

// person is a browser with its own cookies.
type person struct {
	r       *rig
	c       *http.Client
	project string
}

func (r *rig) person() *person {
	j, _ := cookiejar.New(nil)
	return &person{r, &http.Client{Jar: j}, "-"}
}

func (p *person) call(method, path string, body any, want int) M {
	p.r.t.Helper()
	b, _ := json.Marshal(body)
	q, _ := http.NewRequest(method, p.r.url+path, bytes.NewReader(b))
	if p.project != "" {
		q.Header.Set("X-Hookento-Project", p.project)
	}
	res, err := p.c.Do(q)
	if err != nil {
		p.r.t.Fatal(err)
	}
	defer res.Body.Close()
	m := M{}
	_ = json.NewDecoder(res.Body).Decode(&m)
	if res.StatusCode != want {
		p.r.t.Fatalf("%s %s: got %d want %d: %v", method, path, res.StatusCode, want, m)
	}
	return m
}

const pw = "correct horse"

func (r *rig) owner(email string) *person {
	p := r.person()
	p.call("POST", "/auth/signup", M{"email": email, "password": pw, "admin_token": admin}, 200)
	p.project = p.call("POST", "/auth/projects", M{"name": email}, 201)["id"].(string)
	return p
}

func tail(url string) string { return url[strings.LastIndex(url, "/")+1:] }

func TestSignUpAndIn(t *testing.T) {
	r := start(t)
	p := r.person()
	p.call("POST", "/auth/signup", M{"email": "a@x.io", "password": pw}, 403) // closed by default
	p.call("POST", "/auth/signup", M{"email": "a@x.io", "password": pw, "invite": "nope"}, 410)
	p.call("POST", "/auth/signup", M{"email": "a@x.io", "password": "short", "admin_token": admin}, 400)
	p.call("POST", "/auth/signup", M{"email": "Ann <a@x.io>", "password": pw, "admin_token": admin}, 400)
	p.call("GET", "/auth/me", nil, 401)
	p.call("POST", "/auth/signup", M{"email": " A@x.io ", "password": pw, "admin_token": admin}, 200)
	if e := p.call("GET", "/auth/me", nil, 200)["user"].(M); e["email"] != "a@x.io" || len(e) != 3 {
		t.Fatalf("user %v", e)
	}
	r.person().call("POST", "/auth/signup", M{"email": "a@X.io", "password": pw, "admin_token": admin}, 409)

	// Without the header the cookie is worthless, so another site can't use it.
	p.project = ""
	p.call("GET", "/auth/me", nil, 401)
	p.call("GET", "/v1/events", nil, 401)
	p.call("POST", "/auth/signin", M{"email": "a@x.io", "password": pw}, 403)
	p.project = "-"

	q := r.person()
	q.call("POST", "/auth/signin", M{"email": "a@x.io", "password": "wrong-password"}, 401)
	q.call("POST", "/auth/signin", M{"email": "A@x.io", "password": pw}, 200)
	p.call("POST", "/auth/password", M{"current": "wrong", "new": "another one!"}, 403)
	p.call("POST", "/auth/password", M{"current": pw, "new": "another one!"}, 200)
	p.call("GET", "/auth/me", nil, 200)
	q.call("GET", "/auth/me", nil, 401) // other devices are signed out

	r.key = admin
	link := tail(r.call("POST", "/admin/reset-links", M{"email": "a@x.io"}, 201)["url"].(string))
	r.call("POST", "/admin/reset-links", M{"email": "nobody@x.io"}, 404)
	q.call("POST", "/auth/reset", M{"token": link, "password": "third password"}, 200)
	q.call("POST", "/auth/reset", M{"token": link, "password": "fourth password"}, 410)
	p.call("GET", "/auth/me", nil, 401)
	q.call("POST", "/auth/signout", nil, 204)
	q.call("GET", "/auth/me", nil, 401)
	for range 9 { // one wrong try was used above
		q.call("POST", "/auth/signin", M{"email": "a@x.io", "password": "guess guess"}, 401)
	}
	q.call("POST", "/auth/signin", M{"email": "a@x.io", "password": "third password"}, 429)
}

func TestProjectRoles(t *testing.T) {
	r := start(t)
	owner, stranger := r.owner("owner@x.io"), r.owner("stranger@x.io")
	src := owner.call("POST", "/v1/sources", M{"name": "s", "provider": "none"}, 201)["id"].(string)
	join := func(email, role string) *person {
		link := tail(owner.call("POST", "/v1/invites", M{"role": role}, 201)["url"].(string))
		p := r.person()
		p.call("POST", "/auth/signup", M{"email": email, "password": pw, "invite": link}, 200)
		r.person().call("POST", "/auth/signup", M{"email": "again" + email, "password": pw, "invite": link}, 410)
		p.project = owner.project
		return p
	}
	member, viewer := join("m@x.io", "member"), join("v@x.io", "viewer")
	ep := M{"customer": "c", "url": "http://localhost:1"}

	member.call("POST", "/v1/endpoints", ep, 201)
	for _, p := range []*person{member, viewer} {
		p.call("GET", "/v1/members", nil, 200)
		p.call("POST", "/v1/keys", M{"name": "x", "role": "full"}, 403)
		p.call("POST", "/v1/invites", M{"role": "owner"}, 403)
	}
	viewer.call("POST", "/v1/endpoints", ep, 403)
	if viewer.call("GET", "/v1/sources/"+src, nil, 200)["ingest_url"] != nil {
		t.Fatal("viewer can see an address that accepts events")
	}
	mine := stranger.project
	stranger.project = owner.project
	stranger.call("GET", "/v1/sources", nil, 404)
	stranger.project = mine
	stranger.call("GET", "/v1/sources/"+src, nil, 404)

	id := func(p *person) string { return p.call("GET", "/auth/me", nil, 200)["user"].(M)["id"].(string) }
	me := id(owner)
	stranger.call("DELETE", "/v1/members/"+me, nil, 404)
	member.call("PATCH", "/v1/members/"+id(member), M{"role": "owner"}, 403)
	owner.call("DELETE", "/v1/members/"+me, nil, 409)
	owner.call("PATCH", "/v1/members/"+me, M{"role": "viewer"}, 409)
	owner.call("DELETE", "/v1/members/"+id(viewer), nil, 204)
	viewer.call("GET", "/v1/sources", nil, 404)

	// With an owner to fall back on, the last key can go.
	k := owner.call("POST", "/v1/keys", M{"name": "x", "role": "full"}, 201)["key"].(M)["id"].(string)
	owner.call("DELETE", "/v1/keys/"+k, nil, 204)
	for range 9 {
		owner.call("POST", "/auth/projects", M{"name": "p"}, 201)
	}
	owner.call("POST", "/auth/projects", M{"name": "p"}, 409)
}

func TestHostedAndLicensedModes(t *testing.T) {
	r := start(t)
	pub, priv, _ := license.NewKeys()
	license.PublicKey = pub
	defer func() { license.PublicKey = "" }()
	serve := func(key string) {
		e := gin.New()
		s := httptest.NewServer(e)
		t.Cleanup(s.Close)
		r.url = s.URL
		routes.SetupRoutes(e, &handlers.API{Store: r.store, Vault: r.vault, License: license.Load(key),
			Config: config.Config{PublicURL: s.URL, AdminToken: admin, AllowPrivate: true, OpenSignup: true, FreeEvents: 50}})
	}
	serve("")
	p := r.person()
	p.call("POST", "/auth/signup", M{"email": "a@x.io", "password": pw}, 200)
	p.project = p.call("POST", "/auth/projects", M{"name": "x"}, 201)["id"].(string)
	if p.call("GET", "/v1/usage", nil, 200)["monthly_limit"] != 50.0 || p.call("GET", "/v1/license", nil, 200)["state"] != "missing" {
		t.Fatal("wrong plan or licence state")
	}
	ev := M{"customer": "c", "type": "t", "data": 1}
	src := p.call("POST", "/v1/sources", M{"name": "s", "provider": "none"}, 201)["ingest_url"].(string)
	p.call("POST", "/v1/events", ev, 202)
	if _, err := r.store.DB.Exec(t.Context(), `INSERT INTO usage (project_id,month,shard,sent) SELECT id,date_trunc('month',now() AT TIME ZONE 'UTC')::date,99,1000 FROM projects WHERE name='test'`); err != nil {
		t.Fatal(err)
	}
	p.call("POST", "/v1/events", ev, 402)
	q, _ := http.NewRequest("POST", src, strings.NewReader(`{}`))
	r.do(q, 200) // receiving must carry on

	key, err := license.Issue(priv, "Acme", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	serve(key)
	j := p.c.Jar
	p = &person{r, &http.Client{Jar: j}, p.project} // same host, so the cookie still applies
	p.call("POST", "/v1/events", ev, 202)
	if l := p.call("GET", "/v1/license", nil, 200); l["state"] != "active" || l["customer"] != "Acme" {
		t.Fatal(l)
	}
}
