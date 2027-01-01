package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
)

type listener struct {
	base, key, to string
	query         url.Values
	client        *http.Client
	out           io.Writer
}

// listen copies new events to a local address, so nobody needs a public URL to develop.
func listen() error {
	f := flag.NewFlagSet("listen", flag.ExitOnError)
	base := f.String("url", "http://localhost:8080", "address of the Hookento service")
	to := f.String("to", "http://localhost:3000/webhooks", "local address to forward to")
	source := f.String("source", "", "only events from this source ID")
	customer := f.String("customer", "", "only events for this customer")
	if err := f.Parse(os.Args[2:]); err != nil {
		return err
	}
	key := os.Getenv("HOOKENTO_API_KEY")
	if key == "" {
		return errors.New("set HOOKENTO_API_KEY to a project API key; a read-only key is enough")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	l := &listener{base: strings.TrimRight(*base, "/"), key: key, to: *to, query: url.Values{}, client: &http.Client{Timeout: 30 * time.Second}, out: os.Stdout}
	if *source != "" {
		l.query.Set("source_id", *source)
	}
	if *customer != "" {
		l.query.Set("customer", *customer)
	}
	return l.run(ctx, time.Second)
}

func (l *listener) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+l.key)
	res, err := l.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 500))
		return fmt.Errorf("hookento answered %d: %s", res.StatusCode, b)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

type listed struct {
	Data []struct {
		ID, Type   string
		ReceivedAt time.Time `json:"received_at"`
	}
}

func (l *listener) run(ctx context.Context, every time.Duration) error {
	var latest listed
	if err := l.get(ctx, "/v1/events?limit=100&"+l.query.Encode(), &latest); err != nil {
		return err
	}
	after := ""
	seen := map[string]bool{}
	for _, e := range latest.Data {
		seen[e.ID] = true
	}
	if n := len(latest.Data); n > 0 {
		after = latest.Data[n-1].ID
	}
	fmt.Fprintf(l.out, "Forwarding new events to %s. Press Ctrl+C to stop.\n", l.to)
	for {
		var page listed
		q := url.Values{"after": {after}, "limit": {"200"}}
		for k, v := range l.query {
			q[k] = v
		}
		if err := l.get(ctx, "/v1/events?"+q.Encode(), &page); err != nil && ctx.Err() == nil {
			fmt.Fprintln(l.out, "Can't reach Hookento, trying again:", err)
		}
		for i, e := range page.Data {
			if !seen[e.ID] {
				seen[e.ID] = true
				l.forward(ctx, e.ID, e.Type)
			}
			// Events can appear slightly out of order, so keep looking back a few seconds,
			// unless the page is full and there is more to catch up on.
			if i+1 < len(page.Data) && time.Since(e.ReceivedAt) > 15*time.Second || len(page.Data) == 200 {
				after = e.ID
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

func (l *listener) forward(ctx context.Context, id, typ string) {
	var d struct {
		Event struct {
			ContentType string            `json:"content_type"`
			Headers     map[string]string `json:"headers"`
		}
		Body []byte `json:"body_base64"`
	}
	if err := l.get(ctx, "/v1/events/"+id, &d); err != nil {
		fmt.Fprintf(l.out, "%s  %s  couldn't fetch: %v\n", time.Now().Format(time.TimeOnly), typ, err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.to, bytes.NewReader(d.Body))
	if err != nil {
		fmt.Fprintln(l.out, err)
		return
	}
	for k, v := range d.Event.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", d.Event.ContentType)
	req.Header.Set("Hookento-Event-Type", typ)
	if req.Header.Get("webhook-id") == "" {
		req.Header.Set("webhook-id", id)
	}
	result := ""
	if res, err := l.client.Do(req); err != nil {
		result = "nothing is listening at " + l.to
	} else {
		res.Body.Close()
		result = res.Status
	}
	// %q keeps control characters in an event type from reaching the terminal.
	fmt.Fprintf(l.out, "%s  %q  %s\n", time.Now().Format(time.TimeOnly), typ, result)
}
