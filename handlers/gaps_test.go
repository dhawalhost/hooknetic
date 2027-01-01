package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dhawalhost/hookento/monitor"
	"github.com/dhawalhost/hookento/providers"
)

func (r *rig) tick(m *monitor.Monitor) {
	r.t.Helper()
	m.PollEvery = 0
	if err := m.Tick(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) issue(kind string) string {
	for _, i := range r.call("GET", "/v1/issues", nil, 200)["data"].([]any) {
		if i.(M)["kind"] == kind {
			return i.(M)["detail"].(string)
		}
	}
	return ""
}

func (r *rig) age() {
	r.t.Helper()
	if _, err := r.store.DB.Exec(context.Background(), `UPDATE sources SET created_at=now()-interval '1 day'`); err != nil {
		r.t.Fatal(err)
	}
}

func TestGitHubRecoveryAndSubscription(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	src := r.call("POST", "/v1/sources", M{"name": "GH", "provider": "github", "secret": "x", "poll_api_key": "tok", "connection": M{"repo": "me/app"}}, 201)
	r.endpoint(M{"source_id": src["id"], "url": s.URL})
	r.age()
	active, events, hooked := true, `["push","issues"]`, true
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case q.URL.Path == "/repos/me/app/hooks" && !hooked:
			fmt.Fprint(w, `[]`)
		case q.URL.Path == "/repos/me/app/hooks":
			fmt.Fprintf(w, `[{"id":1,"active":true,"events":["push"],"config":{"url":"https://elsewhere"}},{"id":7,"active":%v,"events":%s,"config":{"url":%q}}]`, active, events, src["ingest_url"])
		case q.URL.Path == "/repos/me/app/hooks/7/deliveries" && q.URL.Query().Get("cursor") == "":
			w.Header().Set("Link", `<`+gh.URL+`/repos/me/app/hooks/7/deliveries?cursor=c2>; rel="next"`)
			fmt.Fprintf(w, `[{"id":12,"guid":"g2","delivered_at":%q,"event":"push"},{"id":11,"guid":"g1","delivered_at":%q,"event":"issues","action":"opened","redelivery":true}]`, at, at)
		case q.URL.Path == "/repos/me/app/hooks/7/deliveries":
			fmt.Fprintf(w, `[{"id":10,"guid":"g1","delivered_at":%q,"event":"issues","action":"opened"},{"id":9,"guid":"old","delivered_at":"2020-01-01T00:00:00Z","event":"push"}]`, at)
		case strings.HasPrefix(q.URL.Path, "/repos/me/app/hooks/7/deliveries/"):
			fmt.Fprintf(w, `{"request":{"headers":{},"payload":{"from":%q}}}`, q.URL.Path[len(q.URL.Path)-2:])
		default:
			t.Errorf("unexpected %s", q.URL)
		}
	}))
	defer gh.Close()
	m := monitor.New(r.store, r.vault, r.url, 30)
	m.Connectors["github"] = providers.GitHub{Base: gh.URL, Client: http.DefaultClient}
	r.tick(m)
	eventually(t, "recovered", func() bool { return len(s.all()) == 2 })
	types := map[string]bool{}
	for _, h := range s.all() {
		types[h.h.Get("Hookento-Event-Type")+string(h.body)] = true
	}
	if !types[`push{"from":"12"}`] || len(types) != 2 {
		t.Fatalf("got %v", types)
	}
	if r.issue("subscription") != "" {
		t.Fatal("false subscription alarm")
	}
	r.reset()
	active = false
	r.tick(m)
	if !strings.Contains(r.issue("subscription"), "switched off") {
		t.Fatal("disabled hook not reported")
	}
	active, events = true, `["push"]`
	r.reset()
	r.tick(m)
	if r.issue("subscription") != "" || !strings.Contains(r.issue("subscription_types"), "issues") {
		t.Fatalf("want only a dropped type: %q", r.issue("subscription_types"))
	}
	hooked = false
	r.reset()
	r.tick(m)
	if !strings.Contains(r.issue("subscription"), "removed") {
		t.Fatal("deleted hook not reported")
	}
}

// reset makes every source due for another poll.
func (r *rig) reset() {
	r.t.Helper()
	if _, err := r.store.DB.Exec(context.Background(), `UPDATE sources SET poll_cursor=now()-interval '2 hours'`); err != nil {
		r.t.Fatal(err)
	}
}

func TestShopifyOrders(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	for _, bad := range []string{"evil.com", "evil.com/.myshopify.com", "a.myshopify.com.evil.com", "a@b.myshopify.com"} {
		r.call("POST", "/v1/sources", M{"name": "S", "provider": "shopify", "secret": "x", "poll_api_key": "k", "connection": M{"shop": bad}}, 400)
	}
	src := r.call("POST", "/v1/sources", M{"name": "Shop", "provider": "shopify", "secret": "x", "poll_api_key": "cid:csecret", "connection": M{"shop": "a.myshopify.com"}, "expected_types": []string{"orders/*"}}, 201)
	r.endpoint(M{"source_id": src["id"], "url": s.URL})
	r.age()
	up := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	// Order 1 arrived in its latest version, order 2 only in an older one, order 3 never.
	for _, e := range []M{{"id": 1, "updated_at": up.In(time.FixedZone("IST", 19800)).Format(time.RFC3339)}, {"id": 2, "updated_at": up.Add(-time.Minute).Format(time.RFC3339)}} {
		b, _ := json.Marshal(e)
		if _, err := r.store.DB.Exec(context.Background(), `INSERT INTO events (id,project_id,source_id,type,content_type,body) SELECT 'evt_s'||$2,project_id,id,'orders/updated','application/json',$3 FROM sources WHERE id=$1`, src["id"], fmt.Sprint(e["id"]), b); err != nil {
			t.Fatal(err)
		}
	}
	subscribed := false
	sh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		if strings.HasSuffix(q.URL.Path, "/access_token") {
			if !bytes.Contains(b, []byte("client_secret=csecret")) {
				t.Errorf("token request: %s", b)
			}
			fmt.Fprint(w, `{"access_token":"short"}`)
			return
		}
		if q.Header.Get("X-Shopify-Access-Token") != "short" {
			w.WriteHeader(401)
			return
		}
		if bytes.Contains(b, []byte("webhookSubscriptions")) {
			n := ""
			if subscribed {
				n = `{"topic":"ORDERS_UPDATED"}`
			}
			fmt.Fprintf(w, `{"data":{"webhookSubscriptions":{"nodes":[%s]}}}`, n)
			return
		}
		u := up.Format(time.RFC3339)
		fmt.Fprintf(w, `{"data":{"orders":{"nodes":[{"id":"gid://1","legacyResourceId":"1","updatedAt":%q},{"id":"gid://2","legacyResourceId":"2","updatedAt":%q},{"id":"gid://3","legacyResourceId":"3","updatedAt":%q}],"pageInfo":{"hasNextPage":false}}}}`, u, u, u)
	}))
	defer sh.Close()
	m := monitor.New(r.store, r.vault, r.url, 30)
	m.Connectors["shopify"] = providers.Shopify{Base: sh.URL, Client: http.DefaultClient}
	r.tick(m)
	eventually(t, "recovered orders", func() bool { return len(s.all()) == 2 })
	if r.issue("subscription") != "" {
		t.Fatal("alarm about a subscription Shopify may simply not list")
	}
	subscribed = true
	r.reset()
	r.tick(m)
	subscribed = false
	r.reset()
	r.tick(m)
	if r.issue("subscription") == "" {
		t.Fatal("a subscription that disappeared wasn't reported")
	}
	if time.Sleep(300 * time.Millisecond); len(s.all()) != 2 {
		t.Fatal("recovered twice")
	}
}

func TestStripeSubscriptionNarrowsTypes(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	src := r.call("POST", "/v1/sources", M{"name": "Stripe", "provider": "stripe", "secret": "x", "poll_api_key": "rk"}, 201)
	r.endpoint(M{"source_id": src["id"], "url": s.URL})
	r.age()
	status := "enabled"
	st := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/v1/webhook_endpoints" {
			fmt.Fprintf(w, `{"data":[{"id":"we_1","url":%q,"status":%q,"enabled_events":["charge.failed"]}]}`, src["ingest_url"], status)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"evt_b","type":"charge.failed"},{"id":"evt_a","type":"customer.created"}]}`)
	}))
	defer st.Close()
	m := monitor.New(r.store, r.vault, r.url, 30)
	m.Connectors["stripe"] = providers.Stripe{Base: st.URL, Client: http.DefaultClient}
	status = "disabled"
	r.tick(m)
	if !strings.Contains(r.issue("subscription"), "switched off") || !strings.HasPrefix(r.issue("missed_events"), "1 events") {
		t.Fatalf("%q %q", r.issue("subscription"), r.issue("missed_events"))
	}
	status = "enabled"
	r.reset()
	r.tick(m)
	if r.issue("subscription") != "" {
		t.Fatal("issue should close once the webhook is back on")
	}
}

func TestFormatChange(t *testing.T) {
	r := start(t)
	src := r.call("POST", "/v1/sources", M{"name": "App", "provider": "none"}, 201)
	post := func(body string) {
		q, _ := http.NewRequest("POST", src["ingest_url"].(string), strings.NewReader(body))
		r.do(q, 200)
	}
	m := monitor.New(r.store, r.vault, r.url, 30)
	study := func() {
		_, err := r.store.DB.Exec(context.Background(), `UPDATE events SET received_at=now()-interval '1 minute'`)
		if err != nil {
			t.Fatal(err)
		}
		r.tick(m)
	}
	for i := range 25 {
		note := ""
		if i%2 == 0 {
			note = `,"note":"optional"`
		}
		post(fmt.Sprintf(`{"type":"order","amount":%d,"user":{"id":1,"email":"a"}%s}`, i, note))
	}
	study()
	post(`{"type":"order","amount":null,"user":{"id":2,"email":"b"}}`)
	study()
	if d := r.issue("format_changed"); d != "" {
		t.Fatalf("false alarm: %s", d)
	}
	post(`{"type":"order","amount":"12.50","user":null}`)
	study()
	d := r.issue("format_changed")
	if !strings.Contains(d, `"amount" changed from number to text`) || strings.Contains(d, "email") {
		t.Fatalf("got %q", d)
	}
}

func TestTemplateIsAppliedAndSigned(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	r.call("POST", "/v1/endpoints", M{"customer": "acme", "url": s.URL, "template": `{"a":`}, 400)
	_, secret := r.endpoint(M{"customer": "acme", "url": s.URL, "template": `{"text":"{{type}} for {{data.id}}"}`})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "order.paid", "data": M{"id": 9}}, 202)
	eventually(t, "delivery", func() bool { return len(s.all()) == 1 })
	h := s.all()[0]
	if string(h.body) != `{"text":"order.paid for 9"}` {
		t.Fatalf("body %s", h.body)
	}
	if err := providers.Verify("standard", secret, "", h.h, h.body); err != nil {
		t.Fatal(err)
	}
}

func TestKeyRolesAndLimits(t *testing.T) {
	r := start(t)
	full := r.key
	r.call("POST", "/v1/sources", M{"name": "x", "provider": "none"}, 201)
	k := func(role string) string {
		return r.call("POST", "/v1/keys", M{"name": role, "role": role}, 201)["api_key"].(string)
	}
	read, send := k("read"), k("send")
	ev := M{"customer": "a", "type": "t", "data": 1}
	r.key = read
	if u := r.call("GET", "/v1/sources", nil, 200)["data"].([]any)[0].(M)["ingest_url"]; u != nil {
		t.Fatal("a read-only key can see an address that accepts events")
	}
	r.call("POST", "/v1/events", ev, 403)
	r.call("POST", "/v1/keys", M{"name": "x", "role": "full"}, 403)
	r.call("POST", "/v1/portal-links", M{"customer": "a"}, 403)
	r.key = send
	r.call("POST", "/v1/events", ev, 202)
	r.call("GET", "/v1/events", nil, 403)
	r.call("POST", "/v1/keys", M{"name": "x", "role": "full"}, 403)
	r.key = full
	for _, x := range r.call("GET", "/v1/keys", nil, 200)["data"].([]any) {
		want := 204
		if x.(M)["role"] == "full" {
			want = 409
		}
		r.call("DELETE", "/v1/keys/"+x.(M)["id"].(string), nil, want)
	}
	r.key = send
	r.call("POST", "/v1/events", ev, 401)

	r.key = admin
	id := r.call("GET", "/admin/projects", nil, 200)["data"].([]any)[0].(M)["id"].(string)
	r.call("PATCH", "/admin/projects/"+id, M{"monthly_limit": 2}, 200)
	r.key = full
	r.call("POST", "/v1/events", ev, 202)
	r.call("POST", "/v1/events", ev, 429)
	src := r.call("GET", "/v1/sources", nil, 200)["data"].([]any)[0].(M)
	q, _ := http.NewRequest("POST", src["ingest_url"].(string), strings.NewReader(`{}`))
	r.do(q, 200) // receiving must carry on
	r.tick(monitor.New(r.store, r.vault, r.url, 30))
	u := r.call("GET", "/v1/usage", nil, 200)
	if u["sent"] != 2.0 || u["received"] != 1.0 || r.issue("limit_reached") == "" {
		t.Fatalf("usage %v", u)
	}
}

func TestPortalIsLimitedToItsCustomer(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	mine, _ := r.endpoint(M{"customer": "acme", "url": s.URL})
	other, _ := r.endpoint(M{"customer": "globex", "url": s.URL})
	a := r.call("POST", "/v1/events", M{"customer": "acme", "type": "a", "data": 1}, 202)["id"].(string)
	b := r.call("POST", "/v1/events", M{"customer": "globex", "type": "b", "data": "private"}, 202)["id"].(string)
	eventually(t, "deliveries", func() bool { return len(s.all()) == 2 })
	dlv := func(ev string) string {
		return r.call("GET", "/v1/deliveries?event_id="+ev, nil, 200)["data"].([]any)[0].(M)["id"].(string)
	}
	da, db := dlv(a), dlv(b)
	eventually(t, "recorded", func() bool {
		return r.call("GET", "/v1/stats", nil, 200)["last_24_hours"].(M)["succeeded"] == 2.0
	})
	link := r.call("POST", "/v1/portal-links", M{"customer": "acme", "hours": 1}, 201)["url"].(string)
	project := r.key
	r.key = link[strings.Index(link, "#")+1:]
	if n := len(r.call("GET", "/portal-api/home", nil, 200)["endpoints"].([]any)); n != 1 {
		t.Fatalf("sees %d endpoints", n)
	}
	for _, q := range []string{"", "?customer=globex", "?after=", "?after=&customer=globex", "?before="} {
		for _, e := range r.call("GET", "/portal-api/events"+q, nil, 200)["data"].([]any) {
			if e.(M)["id"] != a {
				t.Fatalf("leak through %q", q)
			}
		}
	}
	r.call("GET", "/portal-api/events/"+a, nil, 200)
	r.call("GET", "/portal-api/events/"+b, nil, 404)
	r.call("PATCH", "/portal-api/endpoints/"+other, M{"url": s.URL}, 404)
	r.call("DELETE", "/portal-api/endpoints/"+other, nil, 404)
	r.call("POST", "/portal-api/endpoints/"+other+"/rotate-secret", nil, 404)
	r.call("POST", "/portal-api/deliveries/"+db+"/replay", nil, 404)
	r.call("POST", "/portal-api/deliveries/"+da+"/replay", nil, 202)
	if e := r.call("PATCH", "/portal-api/endpoints/"+mine, M{"status": "paused", "max_attempts": 30, "customer": "globex"}, 200); e["status"] != "paused" || e["max_attempts"] != 10.0 || e["customer"] != "acme" {
		t.Fatalf("patch %v", e)
	}
	if e := r.call("POST", "/portal-api/endpoints", M{"url": s.URL, "customer": "globex"}, 201)["endpoint"].(M); e["customer"] != "acme" {
		t.Fatal("created for someone else")
	}
	r.call("GET", "/v1/events", nil, 401) // a portal link isn't an API key
	good := r.key
	for _, bad := range []string{"", project, good[:len(good)-1] + "x", "." + good, strings.Replace(good, ".", "A.", 1)} {
		r.key = bad
		r.call("GET", "/portal-api/home", nil, 401)
	}
}
