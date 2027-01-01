package app_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dhawalhost/gokit/logger"
	"github.com/dhawalhost/hookento/config"
	"github.com/dhawalhost/hookento/internal/app"
	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
	"github.com/dhawalhost/hookento/internal/repository"
	"github.com/dhawalhost/hookento/internal/security"
	"github.com/dhawalhost/hookento/internal/worker"
	"github.com/jackc/pgx/v5/pgxpool"
)

type M = map[string]any

type rig struct {
	t   *testing.T
	url string
	key string
	db  *pgxpool.Pool
	cfg config.Config
}

const admin = "admin-token-admin-token-admin-token"

// start runs the whole service: API plus two competing workers.
func start(t *testing.T) *rig {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `TRUNCATE projects, users, login_failures CASCADE`); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, db: db, key: admin, cfg: config.Config{SecretKey: "test-secret-test-secret-test-secret", AdminToken: admin, AllowPrivate: true, Workers: 20, RetentionDays: 30}}
	r.serve()
	var wg sync.WaitGroup
	for range 2 {
		d := r.app().Deliverer
		d.Backoff = func(int) time.Duration { return 20 * time.Millisecond }
		wg.Go(func() { d.Run(ctx) })
	}
	t.Cleanup(func() { cancel(); wg.Wait(); db.Close() })
	r.key = r.call("POST", "/admin/projects", M{"name": "test"}, 201)["api_key"].(string)
	return r
}

func (r *rig) app() *app.App {
	r.t.Helper()
	return app.New(&r.cfg, r.db, logger.NewNop())
}

// serve starts an HTTP server with the current config and points the rig at it.
func (r *rig) serve() {
	r.t.Helper()
	var h http.Handler
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { h.ServeHTTP(w, q) }))
	r.t.Cleanup(s.Close)
	r.url, r.cfg.PublicURL = s.URL, s.URL
	h = r.app().Handler
}

func (r *rig) monitor() *worker.Monitor { return r.app().Monitor }

// unwrap drops the envelope from a single result, and keeps it around a list.
func unwrap(b []byte) M {
	m := M{}
	_ = json.Unmarshal(b, &m)
	if d, ok := m["data"].(M); ok {
		return d
	}
	return m
}

func (r *rig) call(method, path string, body any, want int) M {
	r.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, r.url+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+r.key)
	return r.do(req, want)
}

func (r *rig) do(req *http.Request, want int) M {
	r.t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		r.t.Fatalf("%s %s: got %d want %d: %s", req.Method, req.URL.Path, res.StatusCode, want, b)
	}
	return unwrap(b)
}

func (r *rig) endpoint(in M) (id, secret string) {
	r.t.Helper()
	o := r.call("POST", "/v1/endpoints", in, 201)
	return o["endpoint"].(M)["id"].(string), o["signing_secret"].(string)
}

func (r *rig) hasIssue(kind string) bool {
	for _, i := range r.call("GET", "/v1/issues", nil, 200)["data"].([]any) {
		if i.(M)["kind"] == kind {
			return true
		}
	}
	return false
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}

type hit struct {
	h    http.Header
	body []byte
	at   time.Time
}

// sink is a customer's server. answer decides the status of the nth request, from 1.
type sink struct {
	*httptest.Server
	mu   sync.Mutex
	hits []hit
}

func newSink(t *testing.T, answer func(n int, h http.Header) int) *sink {
	s := &sink{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		s.mu.Lock()
		s.hits = append(s.hits, hit{q.Header.Clone(), b, time.Now()})
		n := len(s.hits)
		s.mu.Unlock()
		w.WriteHeader(answer(n, q.Header))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *sink) all() []hit { s.mu.Lock(); defer s.mu.Unlock(); return append([]hit(nil), s.hits...) }

func ok(int, http.Header) int { return 200 }

func TestSendRetriesAndSigns(t *testing.T) {
	r := start(t)
	s := newSink(t, func(n int, _ http.Header) int {
		if n < 3 {
			return 500
		}
		return 200
	})
	id, secret := r.endpoint(M{"customer": "acme", "url": s.URL, "event_types": []string{"invoice.*"}, "filter": M{"data.currency": []string{"inr"}}})
	old := secret
	secret = r.call("POST", "/v1/endpoints/"+id+"/rotate-secret", nil, 200)["signing_secret"].(string)

	if n := r.call("POST", "/v1/events", M{"customer": "acme", "type": "user.created", "data": M{"currency": "inr"}}, 202)["deliveries"]; n != 0.0 {
		t.Fatal("type filter ignored")
	}
	if n := r.call("POST", "/v1/events", M{"customer": "acme", "type": "invoice.paid", "data": M{"currency": "usd"}}, 202)["deliveries"]; n != 0.0 {
		t.Fatal("payload filter ignored")
	}
	send := M{"id": "inv-1", "customer": "acme", "type": "invoice.paid", "data": M{"currency": "inr"}}
	first := r.call("POST", "/v1/events", send, 202)
	again := r.call("POST", "/v1/events", send, 202)
	if again["duplicate"] != true || again["id"] != first["id"] {
		t.Fatalf("not idempotent: %v", again)
	}
	eventually(t, "success", func() bool {
		return r.call("GET", "/v1/stats", nil, 200)["last_24_hours"].(M)["succeeded"] == 1.0
	})
	hits := s.all()
	if len(hits) != 3 {
		t.Fatalf("got %d attempts", len(hits))
	}
	for _, h := range hits {
		if h.h.Get("webhook-id") != first["id"] {
			t.Fatal("webhook-id must stay the same across retries")
		}
		for _, sec := range []string{old, secret} {
			if err := provider.Verify("standard", sec, "", h.h, h.body); err != nil {
				t.Fatalf("signature: %v", err)
			}
		}
	}
	if at := r.call("GET", "/v1/events/"+first["id"].(string), nil, 200)["attempts"].([]any); len(at) != 3 {
		t.Fatalf("attempt log has %d rows", len(at))
	}
}

func TestReceiveVerifiesDedupesForwards(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	src := r.call("POST", "/v1/sources", M{"name": "GH", "provider": "github", "secret": "shh"}, 201)
	r.endpoint(M{"source_id": src["id"], "url": s.URL})
	body := []byte(`{ "action":"opened",  "n":1 }`)
	post := func(secret string, want int) M {
		q, _ := http.NewRequest("POST", src["ingest_url"].(string), bytes.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Cookie", "private")
		q.Header.Set("X-GitHub-Event", "issues")
		q.Header.Set("X-GitHub-Delivery", "guid-1")
		q.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(security.HMAC([]byte(secret), body)))
		return r.do(q, want)
	}
	post("wrong", 401)
	if !r.hasIssue("bad_signature") {
		t.Fatal("no bad_signature issue")
	}
	post("shh", 200)
	if post("shh", 200)["duplicate"] != true {
		t.Fatal("duplicate accepted twice")
	}
	eventually(t, "forward", func() bool { return len(s.all()) > 0 })
	time.Sleep(300 * time.Millisecond)
	h := s.all()
	if len(h) != 1 || !bytes.Equal(h[0].body, body) {
		t.Fatalf("want one byte-identical forward, got %d", len(h))
	}
	if h[0].h.Get("Cookie") != "" || h[0].h.Get("X-Hub-Signature-256") == "" || h[0].h.Get("Hookento-Event-Type") != "issues.opened" {
		t.Fatalf("headers: %v", h[0].h)
	}
}

func TestOrderedDelivery(t *testing.T) {
	r := start(t)
	s := newSink(t, func(n int, _ http.Header) int {
		if n%3 == 1 {
			return 503
		}
		return 200
	})
	r.endpoint(M{"customer": "acme", "url": s.URL, "ordered": true})
	for i := range 12 {
		r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": i}, 202)
	}
	eventually(t, "all delivered", func() bool {
		return r.call("GET", "/v1/stats", nil, 200)["last_24_hours"].(M)["succeeded"] == 12.0
	})
	want, last := 0, -1
	for _, h := range s.all() {
		var b struct{ Data int }
		_ = json.Unmarshal(h.body, &b)
		if b.Data == last { // a retry
			continue
		}
		if b.Data != want {
			t.Fatalf("got %d, want %d", b.Data, want)
		}
		last, want = b.Data, want+1
	}
}

func TestRateLimit(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	r.endpoint(M{"customer": "acme", "url": s.URL, "rate_per_second": 5})
	for i := range 10 {
		r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": i}, 202)
	}
	eventually(t, "all delivered", func() bool { return len(s.all()) == 10 })
	h := s.all()
	if d := h[9].at.Sub(h[0].at); d < 1500*time.Millisecond || d > 4*time.Second {
		t.Fatalf("10 events at 5/s took %v", d)
	}
}

func TestExhaustAlertAndReplay(t *testing.T) {
	r := start(t)
	var mu sync.Mutex
	broken := true
	s := newSink(t, func(int, http.Header) int {
		mu.Lock()
		defer mu.Unlock()
		if broken {
			return 500
		}
		return 200
	})
	alerts := newSink(t, ok)
	r.endpoint(M{"customer": domain.AlertsCustomer, "url": alerts.URL})
	ep, _ := r.endpoint(M{"customer": "acme", "url": s.URL, "max_attempts": 2})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 1}, 202)
	eventually(t, "issue", func() bool { return r.hasIssue("delivery_failed") })
	eventually(t, "alert webhook", func() bool {
		a := alerts.all()
		return len(a) == 1 && strings.Contains(string(a[0].body), "delivery_failed")
	})
	mu.Lock()
	broken = false
	mu.Unlock()
	if n := r.call("POST", "/v1/replay", M{"endpoint_id": ep, "status": "failed", "since": time.Now().Add(-time.Hour)}, 202)["replayed"]; n != 1.0 {
		t.Fatalf("replayed %v", n)
	}
	eventually(t, "replay", func() bool { return len(s.all()) == 3 })
}

func TestOutageHoldsEndpoint(t *testing.T) {
	r := start(t)
	s := newSink(t, func(int, http.Header) int { return 500 })
	r.endpoint(M{"customer": "acme", "url": s.URL, "max_attempts": 30})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 1}, 202)
	eventually(t, "issue", func() bool { return r.hasIssue("endpoint_failing") })
	time.Sleep(600 * time.Millisecond)
	if n := len(s.all()); n != 10 {
		t.Fatalf("held endpoint got %d requests", n)
	}
}

func TestGonePausesWithoutLoss(t *testing.T) {
	r := start(t)
	s := newSink(t, func(n int, _ http.Header) int {
		if n == 1 {
			return 410
		}
		return 200
	})
	ep, _ := r.endpoint(M{"customer": "acme", "url": s.URL, "max_attempts": 1})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 1}, 202)
	eventually(t, "pause", func() bool { return r.call("GET", "/v1/endpoints/"+ep, nil, 200)["status"] == "paused" })
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 2}, 202)
	time.Sleep(500 * time.Millisecond)
	if len(s.all()) != 1 {
		t.Fatal("paused endpoint was called")
	}
	r.call("PATCH", "/v1/endpoints/"+ep, M{"status": "active"}, 200)
	eventually(t, "both delivered", func() bool {
		return r.call("GET", "/v1/stats", nil, 200)["last_24_hours"].(M)["succeeded"] == 2.0
	})
}

func TestConfirmation(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	r.endpoint(M{"customer": "acme", "url": s.URL, "confirm_within_seconds": 1})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "a", "data": 1}, 202)
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "b", "data": 2}, 202)
	eventually(t, "delivery", func() bool {
		return r.call("GET", "/v1/stats", nil, 200)["last_24_hours"].(M)["succeeded"] == 2.0
	})
	for _, h := range s.all() {
		if h.h.Get("Hookento-Event-Type") == "a" {
			q, _ := http.NewRequest("POST", h.h.Get("Hookento-Confirm-Url"), nil)
			r.do(q, 204)
			q, _ = http.NewRequest("POST", h.h.Get("Hookento-Confirm-Url")+"0", nil)
			r.do(q, 404)
		}
	}
	time.Sleep(1200 * time.Millisecond)
	if err := r.monitor().Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := r.call("GET", "/v1/issues", nil, 200)["data"].([]any)
	if len(list) != 1 || !strings.HasPrefix(list[0].(M)["detail"].(string), "1 accepted") {
		t.Fatalf("issues: %v", list)
	}
}

func TestStripeRecoveryAndSilence(t *testing.T) {
	r := start(t)
	ctx := context.Background()
	s := newSink(t, ok)
	src := r.call("POST", "/v1/sources", M{"name": "Stripe", "provider": "stripe", "secret": "whsec", "poll_api_key": "rk_test",
		"expected_types": []string{"charge.*"}, "max_silence_seconds": 60}, 201)
	r.endpoint(M{"source_id": src["id"], "url": s.URL})
	// evt_2 arrives normally.
	body := []byte(`{"id":"evt_2","type":"charge.succeeded"}`)
	ts := fmt.Sprint(time.Now().Unix())
	q, _ := http.NewRequest("POST", src["ingest_url"].(string), bytes.NewReader(body))
	q.Header.Set("Stripe-Signature", "t="+ts+",v1="+hex.EncodeToString(security.HMAC([]byte("whsec"), []byte(ts+"."+string(body)))))
	r.do(q, 200)
	// Stripe lists two pages, newest first.
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer rk_test" {
			w.WriteHeader(401)
			return
		}
		if q.URL.Query().Get("starting_after") == "" {
			fmt.Fprint(w, `{"has_more":true,"data":[{"id":"evt_3","type":"charge.refunded"},{"id":"evt_2","type":"charge.succeeded"}]}`)
		} else {
			fmt.Fprint(w, `{"has_more":false,"data":[{"id":"evt_1","type":"charge.succeeded"},{"id":"evt_0","type":"customer.created"}]}`)
		}
	}))
	defer fake.Close()
	if _, err := r.db.Exec(ctx, `UPDATE sources SET created_at=now()-interval '1 day', last_event_at=now()-interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	m := r.monitor()
	m.Connectors["stripe"] = provider.Stripe{Base: fake.URL, Client: http.DefaultClient}
	for range 2 {
		if err := m.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "recovered deliveries", func() bool { return len(s.all()) == 3 })
	if !r.hasIssue("missed_events") || !r.hasIssue("source_silent") {
		t.Fatal("expected missed_events and source_silent issues")
	}
	rep := r.call("POST", "/v1/sources/"+src["id"].(string)+"/reconcile", M{"events": []M{{"id": "evt_1", "type": "charge.succeeded"}, {"id": "evt_9", "type": "charge.failed"}}}, 200)
	if rep["checked"] != 2.0 || len(rep["unrecovered"].([]any)) != 1 {
		t.Fatalf("report: %v", rep)
	}
}

func TestCrashedWorkerLeaseIsRecovered(t *testing.T) {
	r := start(t)
	s := newSink(t, ok)
	ep, _ := r.endpoint(M{"customer": "acme", "url": s.URL, "status": "paused"})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 1}, 202)
	if _, err := r.db.Exec(context.Background(), `UPDATE deliveries SET status='delivering',attempts=1,runs=1,lease_until=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	r.call("PATCH", "/v1/endpoints/"+ep, M{"status": "active"}, 200)
	eventually(t, "redelivery", func() bool { return len(s.all()) == 1 })
}

func TestProjectsAreIsolated(t *testing.T) {
	r := start(t)
	src := r.call("POST", "/v1/sources", M{"name": "x", "provider": "none"}, 201)["id"].(string)
	ep, _ := r.endpoint(M{"customer": "acme", "url": "http://localhost:1"})
	ev := r.call("POST", "/v1/events", M{"customer": "nobody", "type": "t", "data": 1}, 202)["id"].(string)
	r.key = admin
	r.key = r.call("POST", "/admin/projects", M{"name": "other"}, 201)["api_key"].(string)
	for _, p := range []string{"/v1/sources/" + src, "/v1/endpoints/" + ep, "/v1/events/" + ev} {
		r.call("GET", p, nil, 404)
	}
	r.call("DELETE", "/v1/endpoints/"+ep, nil, 404)
	r.call("POST", "/v1/endpoints", M{"source_id": src, "url": "http://localhost:1"}, 404)
	r.key = "nope"
	r.call("GET", "/v1/sources", nil, 401)
	r.call("POST", "/admin/projects", M{"name": "x"}, 401)
}

func TestProviderSignatures(t *testing.T) {
	b, ts := []byte(`{}`), fmt.Sprint(time.Now().Unix())
	k := []byte("k")
	hx := func(m string) string { return hex.EncodeToString(security.HMAC(k, []byte(m))) }
	for p, h := range map[string]http.Header{
		"stripe":   {"Stripe-Signature": {"t=" + ts + ",v1=00,v1=" + hx(ts+".{}")}},
		"github":   {"X-Hub-Signature-256": {"sha256=" + hx("{}")}},
		"shopify":  {"X-Shopify-Hmac-Sha256": {base64.StdEncoding.EncodeToString(security.HMAC(k, b))}},
		"razorpay": {"X-Razorpay-Signature": {hx("{}")}},
		"slack":    {"X-Slack-Request-Timestamp": {ts}, "X-Slack-Signature": {"v0=" + hx("v0:"+ts+":{}")}},
		"hmac":     {"X-Sig": {hx("{}")}},
	} {
		if err := provider.Verify(p, "k", "X-Sig", h, b); err != nil {
			t.Errorf("%s rejected a good signature: %v", p, err)
		}
		if provider.Verify(p, "k", "X-Sig", h, []byte(`{"x":1}`)) == nil {
			t.Errorf("%s accepted a changed body", p)
		}
		if provider.Verify(p, "k", "X-Sig", http.Header{}, b) == nil {
			t.Errorf("%s accepted an unsigned request", p)
		}
	}
	old := fmt.Sprint(time.Now().Add(-time.Hour).Unix())
	if provider.Verify("stripe", "k", "", http.Header{"Stripe-Signature": {"t=" + old + ",v1=" + hx(old+".{}")}}, b) == nil {
		t.Error("accepted an old timestamp")
	}
}

func TestPrivateAddressesAreBlocked(t *testing.T) {
	s := newSink(t, ok)
	c := worker.SafeClient(false)
	port := s.URL[strings.LastIndex(s.URL, ":"):]
	for _, u := range []string{s.URL, "http://localhost" + port, "http://[::ffff:127.0.0.1]" + port, "http://169.254.169.254", "http://10.0.0.1", "http://100.64.0.1"} {
		if _, err := c.Get(u); err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestDashboardAndEventCounts(t *testing.T) {
	r := start(t)
	res, err := http.Get(r.url + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("dashboard: %d %v", res.StatusCode, res.Header)
	}
	s := newSink(t, ok)
	r.endpoint(M{"customer": "acme", "url": s.URL})
	r.call("POST", "/v1/events", M{"customer": "acme", "type": "t", "data": 1}, 202)
	eventually(t, "delivery count", func() bool {
		d, _ := r.call("GET", "/v1/events", nil, 200)["data"].([]any)[0].(M)["deliveries"].(M)
		return d["succeeded"] == 1.0
	})
}
