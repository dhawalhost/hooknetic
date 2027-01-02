package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
)

// The fakes embed the interface, so each test implements only what it expects to be called.
type fakeEvents struct {
	EventStore
	usage domain.Usage
	sent  int64
	saved []domain.Event
}

func (f *fakeEvents) Usage(context.Context, string) (domain.Usage, error) { return f.usage, nil }
func (f *fakeEvents) SentThisMonth(context.Context) (int64, error)        { return f.sent, nil }
func (f *fakeEvents) Ingest(_ context.Context, e domain.Event) (domain.Ingested, error) {
	f.saved = append(f.saved, e)
	return domain.Ingested{EventID: "evt"}, nil
}

type capped bool

func (c capped) Limited(time.Time) bool { return bool(c) }

func TestSendLimits(t *testing.T) {
	for name, c := range map[string]struct {
		store   fakeEvents
		licence capped
		in      NewEvent
		want    error
	}{
		"fine":               {in: NewEvent{Customer: "a", Type: "t", Data: []byte("1")}},
		"over the plan":      {store: fakeEvents{usage: domain.Usage{Sent: 5, Received: 5, Limit: 10}}, in: NewEvent{Customer: "a"}, want: domain.ErrMonthlyLimit},
		"unlicensed, early":  {store: fakeEvents{sent: 999}, licence: true, in: NewEvent{Customer: "a", Data: []byte("1")}},
		"unlicensed, capped": {store: fakeEvents{sent: 1000}, licence: true, in: NewEvent{Customer: "a"}, want: domain.ErrUnlicensed},
		"licensed":           {store: fakeEvents{sent: 1e6}, in: NewEvent{Customer: "a", Data: []byte("1")}},
	} {
		_, err := NewEvents(&c.store, nil, c.licence).Send(context.Background(), "p", c.in)
		if !errors.Is(err, c.want) || (c.want == nil) != (len(c.store.saved) == 1) {
			t.Errorf("%s: err %v, saved %d", name, err, len(c.store.saved))
		}
	}
	if _, err := NewEvents(&fakeEvents{}, nil, capped(false)).Send(context.Background(), "p", NewEvent{Customer: domain.AlertsCustomer}); err == nil {
		t.Error("sent to the reserved alerts customer")
	}
}

type fakeSources struct {
	SourceStore
	saved   []domain.Event
	missing map[string]bool
}

func (f *fakeSources) SourceByToken(context.Context, string) (domain.Source, error) {
	return domain.Source{ID: "src", ProjectID: "p", Provider: "none"}, nil
}
func (f *fakeSources) MissingExternalIDs(context.Context, domain.Source, []string) (map[string]bool, error) {
	return f.missing, nil
}
func (f *fakeSources) Ingest(_ context.Context, e domain.Event) (domain.Ingested, error) {
	f.saved = append(f.saved, e)
	return domain.Ingested{}, nil
}

type noSecrets struct{}

func (noSecrets) Seal(string) ([]byte, error) { return nil, nil }
func (noSecrets) Open([]byte) (string, error) { return "", nil }

type issueLog []string

func (l *issueLog) Open(_ context.Context, _, kind, _, _ string) error {
	*l = append(*l, kind)
	return nil
}
func (l *issueLog) Resolve(context.Context, string, string, string) error { return nil }

func TestReceiveDropsPrivateHeaders(t *testing.T) {
	st := &fakeSources{}
	h := http.Header{"Authorization": {"secret"}, "Cookie": {"c"}, "X-Forwarded-For": {"1.2.3.4"}, "X-Sig": {"keep"}}
	if _, err := NewSources(st, noSecrets{}, &issueLog{}, "", zap.NewNop()).Receive(context.Background(), "tok", h, "", []byte(`{"type":"a"}`)); err != nil {
		t.Fatal(err)
	}
	if e := st.saved[0]; len(e.Headers) != 1 || e.Headers["X-Sig"] != "keep" || e.Type != "a" {
		t.Fatalf("stored %+v", e)
	}
}

func TestRecoverOnlyQueuesWhatIsMissing(t *testing.T) {
	st, log := &fakeSources{missing: map[string]bool{"b": true, "c": true}}, &issueLog{}
	s := NewSources(st, noSecrets{}, log, "", zap.NewNop())
	r, err := s.Recover(context.Background(), domain.Source{ID: "src"}, []provider.Listed{{ID: "a", Payload: []byte(`1`)}, {ID: "b", Payload: []byte(`1`)}, {ID: "c"}})
	if err != nil || r.Checked != 3 || len(r.Recovered) != 1 || len(r.Unrecovered) != 1 || len(st.saved) != 1 || !st.saved[0].Recovered {
		t.Fatalf("%+v %v", r, err)
	}
	if len(*log) != 1 || (*log)[0] != "missed_events" {
		t.Fatalf("issues %v", *log)
	}
}
