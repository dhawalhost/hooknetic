package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Listed is one event as reported by the provider's own API.
type Listed struct {
	ID      string
	Type    string
	Payload json.RawMessage
	// Load fetches the payload when listing doesn't include it.
	Load func(context.Context) (json.RawMessage, error)
}

// Conn is a source's read access to its provider.
type Conn struct {
	Key       string
	Settings  map[string]string
	IngestURL string
	From, To  time.Time
	Expected  func(typ string) bool
	// Seen returns the newest version received of each object, for providers that
	// can list objects but not events.
	Seen func(ctx context.Context, typePrefix string, since time.Time) (map[string]time.Time, error)
}

// Subscription is what the provider says about the webhook pointed at us.
type Subscription struct {
	Found  bool
	Active bool
	Types  []string // empty when the provider doesn't say
	// Partial means "not found" may only mean "not visible to this key".
	Partial bool
}

// Connector asks a provider what it sent, oldest first, and whether it will keep sending.
type Connector interface {
	List(ctx context.Context, c Conn) ([]Listed, error)
	Subscription(ctx context.Context, c Conn) (Subscription, error)
}

// Connectors returns the providers that can be checked for missed events.
func Connectors() map[string]Connector {
	h := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return map[string]Connector{"stripe": Stripe{"https://api.stripe.com", h}, "github": GitHub{"https://api.github.com", h}, "shopify": Shopify{"", h}}
}

var repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var shopName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.myshopify\.com$`)

// CheckSettings validates a connection before it is saved. These values end up in
// URLs that receive the key, so they are matched strictly.
func CheckSettings(provider string, s map[string]string) error {
	allowed := map[string]string{"github": "repo", "shopify": "shop"}[provider]
	for k := range s {
		if k != allowed {
			return fmt.Errorf("connection.%s isn't used for %s", k, provider)
		}
	}
	switch {
	case provider == "github" && (!repoName.MatchString(s["repo"]) || strings.Contains(s["repo"], "..")):
		return errors.New("connection.repo must look like owner/name")
	case provider == "shopify" && !shopName.MatchString(s["shop"]):
		return errors.New("connection.shop must look like your-store.myshopify.com")
	}
	return nil
}

func call(ctx context.Context, h *http.Client, name, method, u string, headers map[string]string, body []byte, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := h.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't reach %s", name)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 401 || res.StatusCode == 403:
		return nil, fmt.Errorf("%s refused the key (%d); check that it is current and can read webhooks", name, res.StatusCode)
	case res.StatusCode != 200:
		return nil, fmt.Errorf("%s answered %d", name, res.StatusCode)
	}
	return res.Header, json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out)
}

func reverse(l []Listed) []Listed {
	for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
		l[i], l[j] = l[j], l[i]
	}
	return l
}

// --- Stripe ---

// Stripe reads events from a Stripe account.
type Stripe struct {
	Base   string
	Client *http.Client
}

func (s Stripe) page(ctx context.Context, c Conn, path string, q url.Values, each func(json.RawMessage) (string, error)) error {
	q.Set("limit", "100")
	for {
		var page struct {
			Data    []json.RawMessage `json:"data"`
			HasMore bool              `json:"has_more"`
		}
		if _, err := call(ctx, s.Client, "Stripe", "GET", s.Base+path+"?"+q.Encode(), map[string]string{"Authorization": "Bearer " + c.Key}, nil, &page); err != nil {
			return err
		}
		last := ""
		for _, raw := range page.Data {
			var err error
			if last, err = each(raw); err != nil {
				return err
			}
		}
		if !page.HasMore || last == "" {
			return nil
		}
		q.Set("starting_after", last)
	}
}

// List implements Connector.
func (s Stripe) List(ctx context.Context, c Conn) ([]Listed, error) {
	var out []Listed
	err := s.page(ctx, c, "/v1/events", url.Values{"created[gte]": {strconv.FormatInt(c.From.Unix(), 10)}, "created[lte]": {strconv.FormatInt(c.To.Unix(), 10)}},
		func(raw json.RawMessage) (string, error) {
			var e struct{ ID, Type string }
			err := json.Unmarshal(raw, &e)
			out = append(out, Listed{ID: e.ID, Type: e.Type, Payload: raw})
			return e.ID, err
		})
	return reverse(out), err
}

// Subscription implements Connector.
func (s Stripe) Subscription(ctx context.Context, c Conn) (sub Subscription, err error) {
	err = s.page(ctx, c, "/v1/webhook_endpoints", url.Values{}, func(raw json.RawMessage) (string, error) {
		var e struct {
			ID, URL, Status string
			EnabledEvents   []string `json:"enabled_events"`
		}
		err := json.Unmarshal(raw, &e)
		if e.URL == c.IngestURL {
			sub = Subscription{Found: true, Active: e.Status == "enabled", Types: e.EnabledEvents}
		}
		return e.ID, err
	})
	return
}

// --- GitHub ---

// GitHub keeps deliveries for three days, so longer outages can't be fully recovered.
type GitHub struct {
	Base   string
	Client *http.Client
}

func (g GitHub) get(ctx context.Context, c Conn, u string, out any) (http.Header, error) {
	return call(ctx, g.Client, "GitHub", "GET", u, map[string]string{"Authorization": "Bearer " + c.Key,
		"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "Hookento"}, nil, out)
}

func (g GitHub) hooks(c Conn) string { return g.Base + "/repos/" + c.Settings["repo"] + "/hooks" }

func (g GitHub) find(ctx context.Context, c Conn) (id int64, sub Subscription, err error) {
	for page := 1; ; page++ {
		var hooks []struct {
			ID     int64
			Active bool
			Events []string
			Config struct{ URL string }
		}
		if _, err = g.get(ctx, c, fmt.Sprintf("%s?per_page=100&page=%d", g.hooks(c), page), &hooks); err != nil {
			return
		}
		for _, h := range hooks {
			if h.Config.URL == c.IngestURL {
				return h.ID, Subscription{Found: true, Active: h.Active, Types: h.Events}, nil
			}
		}
		if len(hooks) < 100 {
			return
		}
	}
}

// Subscription implements Connector.
func (g GitHub) Subscription(ctx context.Context, c Conn) (Subscription, error) {
	_, sub, err := g.find(ctx, c)
	return sub, err
}

// List implements Connector.
func (g GitHub) List(ctx context.Context, c Conn) ([]Listed, error) {
	hook, sub, err := g.find(ctx, c)
	if err != nil || !sub.Found {
		return nil, err // a missing hook is reported by the subscription check
	}
	var out []Listed
	seen := map[string]bool{}
	next := fmt.Sprintf("%s/%d/deliveries?per_page=100", g.hooks(c), hook)
	for next != "" {
		var page []struct {
			ID            int64
			GUID          string
			DeliveredAt   time.Time `json:"delivered_at"`
			Event, Action string
		}
		h, err := g.get(ctx, c, next, &page)
		if err != nil {
			return nil, err
		}
		next = nextLink(h.Get("Link"), g.Base)
		for _, d := range page {
			if d.DeliveredAt.Before(c.From) {
				next = ""
				break
			}
			if d.DeliveredAt.After(c.To) || seen[d.GUID] {
				continue
			}
			seen[d.GUID] = true
			typ := d.Event
			if d.Action != "" {
				typ += "." + d.Action
			}
			u := fmt.Sprintf("%s/%d/deliveries/%d", g.hooks(c), hook, d.ID)
			out = append(out, Listed{ID: d.GUID, Type: typ, Load: func(ctx context.Context) (json.RawMessage, error) {
				var full struct {
					Request struct{ Payload json.RawMessage }
				}
				_, err := g.get(ctx, c, u, &full)
				return full.Request.Payload, err
			}})
		}
	}
	return reverse(out), nil
}

// nextLink reads the next page from a Link header, and only follows it on the same
// host because the request carries the key.
func nextLink(link, base string) string {
	for _, part := range strings.Split(link, ",") {
		u, rel, ok := strings.Cut(part, ";")
		u = strings.Trim(strings.TrimSpace(u), "<>")
		if ok && strings.Contains(rel, `rel="next"`) && strings.HasPrefix(u, base+"/") {
			return u
		}
	}
	return ""
}

// --- Shopify ---

const shopifyVersion = "2026-07"

// Shopify has no list of past events. Orders are compared by when they last changed,
// and a missed change is recovered as a small "orders/changed" event to refetch from.
type Shopify struct {
	Base   string // replaces https://{shop} in tests
	Client *http.Client
}

func (s Shopify) query(ctx context.Context, c Conn, q string, vars map[string]any, out any) error {
	base := s.Base
	if base == "" {
		base = "https://" + c.Settings["shop"]
	}
	token := c.Key
	// Apps from the Dev Dashboard trade a client ID and secret for a short-lived token.
	if id, secret, ok := strings.Cut(c.Key, ":"); ok {
		var t struct {
			AccessToken string `json:"access_token"`
		}
		form := url.Values{"grant_type": {"client_credentials"}, "client_id": {id}, "client_secret": {secret}}
		if _, err := call(ctx, s.Client, "Shopify", "POST", base+"/admin/oauth/access_token",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()), &t); err != nil {
			return err
		}
		token = t.AccessToken
	}
	body, err := json.Marshal(map[string]any{"query": q, "variables": vars})
	if err != nil {
		return err
	}
	var res struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if _, err := call(ctx, s.Client, "Shopify", "POST", base+"/admin/api/"+shopifyVersion+"/graphql.json",
		map[string]string{"Content-Type": "application/json", "X-Shopify-Access-Token": token}, body, &res); err != nil {
		return err
	}
	if len(res.Errors) > 0 {
		return errors.New("Shopify: " + res.Errors[0].Message)
	}
	return json.Unmarshal(res.Data, out)
}

// Subscription implements Connector.
func (s Shopify) Subscription(ctx context.Context, c Conn) (Subscription, error) {
	var r struct {
		WebhookSubscriptions struct{ Nodes []struct{ Topic string } }
	}
	if err := s.query(ctx, c, `query($uri:String!){webhookSubscriptions(first:250,uri:$uri){nodes{topic}}}`, map[string]any{"uri": c.IngestURL}, &r); err != nil {
		return Subscription{}, err
	}
	// Subscriptions set in shopify.app.toml or the store admin aren't listed.
	sub := Subscription{Partial: true}
	for _, n := range r.WebhookSubscriptions.Nodes {
		sub.Found, sub.Active = true, true
		sub.Types = append(sub.Types, strings.ToLower(strings.Replace(n.Topic, "_", "/", 1)))
	}
	return sub, nil
}

// List implements Connector.
func (s Shopify) List(ctx context.Context, c Conn) ([]Listed, error) {
	field, sort := "updated_at", "UPDATED_AT"
	if !c.Expected("orders/updated") {
		if !c.Expected("orders/create") {
			return nil, nil
		}
		field, sort = "created_at", "CREATED_AT"
	}
	got, err := c.Seen(ctx, "orders/", c.From.Add(-time.Minute))
	if err != nil {
		return nil, err
	}
	var out []Listed
	vars := map[string]any{"cursor": nil, "q": fmt.Sprintf("%s:>='%s' AND %s:<='%s'", field, c.From.UTC().Format(time.RFC3339), field, c.To.UTC().Format(time.RFC3339))}
	for {
		var r struct {
			Orders struct {
				Nodes []struct {
					ID, LegacyResourceID string
					UpdatedAt            time.Time
				}
				PageInfo struct {
					HasNextPage bool
					EndCursor   string
				}
			}
		}
		if err := s.query(ctx, c, `query($cursor:String,$q:String!){orders(first:250,after:$cursor,sortKey:`+sort+`,query:$q){nodes{id legacyResourceId updatedAt} pageInfo{hasNextPage endCursor}}}`, vars, &r); err != nil {
			return nil, err
		}
		for _, o := range r.Orders.Nodes {
			at, ok := got[o.LegacyResourceID]
			if ok && (field == "created_at" || !at.Before(o.UpdatedAt.Truncate(time.Second))) {
				continue
			}
			stamp := o.UpdatedAt.UTC().Format(time.RFC3339)
			id := "order:" + o.LegacyResourceID
			if field == "updated_at" {
				id += ":" + stamp
			}
			p, err := json.Marshal(map[string]any{"id": json.Number(o.LegacyResourceID), "admin_graphql_api_id": o.ID, "updated_at": stamp, "recovered": true})
			if err != nil {
				return nil, err
			}
			out = append(out, Listed{ID: id, Type: "orders/changed", Payload: p})
		}
		if !r.Orders.PageInfo.HasNextPage {
			return out, nil
		}
		vars["cursor"] = r.Orders.PageInfo.EndCursor
	}
}
