package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Listed is one event as reported by the provider's own API.
type Listed struct {
	ID      string
	Type    string
	Payload json.RawMessage
}

// Lister asks a provider what it sent, oldest first.
type Lister interface {
	List(ctx context.Context, apiKey string, from, to time.Time) ([]Listed, error)
}

type Stripe struct {
	Base   string
	Client *http.Client
}

func NewStripe() Stripe {
	return Stripe{Base: "https://api.stripe.com", Client: &http.Client{Timeout: 30 * time.Second}}
}

func (s Stripe) List(ctx context.Context, apiKey string, from, to time.Time) ([]Listed, error) {
	var out []Listed
	after := ""
	for {
		q := url.Values{"limit": {"100"}, "created[gte]": {strconv.FormatInt(from.Unix(), 10)}, "created[lte]": {strconv.FormatInt(to.Unix(), 10)}}
		if after != "" {
			q.Set("starting_after", after)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.Base+"/v1/events?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		var page struct {
			Data    []json.RawMessage `json:"data"`
			HasMore bool              `json:"has_more"`
		}
		res, err := s.Client.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, fmt.Errorf("stripe answered %d when listing events", res.StatusCode)
		}
		err = json.NewDecoder(res.Body).Decode(&page)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Data {
			var e struct{ ID, Type string }
			if err := json.Unmarshal(raw, &e); err != nil {
				return nil, err
			}
			out = append(out, Listed{ID: e.ID, Type: e.Type, Payload: raw})
			after = e.ID
		}
		if !page.HasMore || len(page.Data) == 0 {
			break
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
