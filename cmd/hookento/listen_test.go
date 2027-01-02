package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestListenForwardsOnlyNewEventsOnce(t *testing.T) {
	var mu sync.Mutex
	polls := 0
	now := time.Now().Format(time.RFC3339Nano)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/events/evt_2":
			fmt.Fprint(w, `{"data":{"event":{"content_type":"text/plain","headers":{"X-Sig":"abc"}},"body_base64":"eyAiYSI6ICAxIH0="}}`)
		case r.URL.Query().Has("after"):
			polls++
			if polls == 1 {
				http.Error(w, "down", 500) // a blip must not stop it
				return
			}
			fmt.Fprintf(w, `{"data":[{"id":"evt_1","type":"old","received_at":%q},{"id":"evt_2","type":"new","received_at":%q}]}`, now, now)
		default:
			fmt.Fprintf(w, `{"data":[{"id":"evt_1","type":"old","received_at":%q}]}`, now)
		}
	}))
	defer api.Close()
	var got []string
	local := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Header.Get("X-Sig")+"|"+r.Header.Get("Content-Type")+"|"+string(b))
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	l := &listener{base: api.URL, key: "k", to: local.URL, query: url.Values{}, client: http.DefaultClient, out: io.Discard}
	if err := l.run(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	local.Close()
	if len(got) != 1 || got[0] != `abc|text/plain|{ "a":  1 }` {
		t.Fatalf("got %q", got)
	}
}
