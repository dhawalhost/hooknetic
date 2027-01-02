// Package worker runs the background jobs: delivering events and watching for missing ones.
package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/provider"
	"github.com/dhawalhost/hookento/internal/transform"
)

// schedule spaces the default ten attempts over roughly two days.
var schedule = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute,
	time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// Queue hands out deliveries and records how they went.
type Queue interface {
	Claim(ctx context.Context, limit int) ([]domain.Job, error)
	ReserveSlot(ctx context.Context, j domain.Job) (bool, error)
	Finish(ctx context.Context, j domain.Job, o domain.Outcome) (domain.Finished, error)
}

// Issues opens and closes issues.
type Issues interface {
	Open(ctx context.Context, project, kind, subject, detail string) error
	Resolve(ctx context.Context, project, kind, subject string) error
}

// Vault reads stored secrets and signs links.
type Vault interface {
	Open(b []byte) (string, error)
	Sign(s string) string
}

// Doer sends an HTTP request.
type Doer interface {
	Do(r *http.Request) (*http.Response, error)
}

// Deliverer sends queued events to endpoints.
type Deliverer struct {
	queue     Queue
	issues    Issues
	vault     Vault
	client    Doer
	publicURL string
	size      int
	log       *zap.Logger
	// Backoff is replaceable so tests don't wait.
	Backoff func(attempt int) time.Duration
}

// NewDeliverer returns a Deliverer that sends up to size requests at once.
func NewDeliverer(q Queue, i Issues, v Vault, c Doer, publicURL string, size int, log *zap.Logger) *Deliverer {
	return &Deliverer{queue: q, issues: i, vault: v, client: c, publicURL: publicURL, size: size, log: log, Backoff: Backoff}
}

// Backoff returns how long to wait after a failed attempt.
func Backoff(attempt int) time.Duration {
	d := schedule[min(max(attempt, 1), len(schedule))-1]
	return time.Duration(float64(d) * (0.85 + 0.3*rand.Float64())) //nolint:gosec // jitter, not a secret
}

// Run delivers until ctx ends, then waits for sends in progress.
func (w *Deliverer) Run(ctx context.Context) {
	slots := make(chan struct{}, w.size)
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		free := w.size - len(slots)
		var jobs []domain.Job
		if free > 0 {
			var err error
			if jobs, err = w.queue.Claim(ctx, min(free, 10)); err != nil && ctx.Err() == nil {
				w.log.Error("claim deliveries", zap.Error(err))
			}
		}
		for _, j := range jobs {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-slots; wg.Done() }()
				// Not tied to ctx: a send in progress should finish and be recorded on shutdown.
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 50*time.Second)
				defer cancel()
				if err := w.deliver(c, j); err != nil {
					w.log.Error("deliver", zap.String("delivery", j.ID), zap.Error(err))
				}
			}()
		}
		if len(jobs) == 0 {
			select {
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}

func (w *Deliverer) deliver(ctx context.Context, j domain.Job) error {
	ok, err := w.queue.ReserveSlot(ctx, j)
	if err != nil || !ok {
		return err
	}
	start := time.Now()
	o := w.send(ctx, j)
	o.Attempt.DurationMS = int(time.Since(start).Milliseconds())
	f, err := w.queue.Finish(ctx, j, o)
	if err != nil {
		return err
	}
	return w.report(ctx, j, o, f)
}

// report turns an outcome into the issues people see.
func (w *Deliverer) report(ctx context.Context, j domain.Job, o domain.Outcome, f domain.Finished) error {
	switch {
	case o.Success:
		return w.issues.Resolve(ctx, j.ProjectID, "endpoint_failing", j.EndpointID)
	case o.Gone:
		return w.issues.Open(ctx, j.ProjectID, "endpoint_gone", j.EndpointID, j.URL+" answered 410 Gone. The endpoint is paused and its events are being kept.")
	case f.Exhausted:
		return w.issues.Open(ctx, j.ProjectID, "delivery_failed", j.EndpointID, fmt.Sprintf("Delivery %s gave up after %d failed attempt(s). Replay it once the endpoint is fixed.", j.ID, j.MaxAttempts))
	case f.Failures == domain.HoldAfter:
		return w.issues.Open(ctx, j.ProjectID, "endpoint_failing", j.EndpointID, fmt.Sprintf("%d failures in a row at %s. Deliveries are slowed down until it recovers.", f.Failures, j.URL))
	}
	return nil
}

func (w *Deliverer) send(ctx context.Context, j domain.Job) (o domain.Outcome) {
	o.RetryIn = w.Backoff(j.Attempts)
	if j.Template != "" {
		body, err := transform.Apply(j.Template, j.Body)
		if err != nil {
			o.Attempt.Error = err.Error()
			return
		}
		j.Body, j.ContentType = body, "application/json"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(j.TimeoutSeconds)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL, bytes.NewReader(j.Body))
	if err != nil {
		o.Attempt.Error = err.Error()
		return
	}
	for k, v := range j.Headers {
		req.Header.Set(k, v)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	var sigs []string
	for _, enc := range [][]byte{j.SecretEnc, j.PrevSecretEnc} {
		if len(enc) == 0 {
			continue
		}
		secret, err := w.vault.Open(enc)
		if err == nil {
			var sig string
			if sig, err = provider.SignStandard(secret, j.EventID, ts, j.Body); err == nil {
				sigs = append(sigs, sig)
			}
		}
		if err != nil {
			o.Attempt.Error = "could not sign: " + err.Error()
			return
		}
	}
	req.Header.Set("Content-Type", j.ContentType)
	req.Header.Set("User-Agent", "Hookento/1.0")
	req.Header.Set("webhook-id", j.EventID)
	req.Header.Set("webhook-timestamp", ts)
	req.Header.Set("webhook-signature", strings.Join(sigs, " "))
	req.Header.Set("Hookento-Event-Type", j.EventType)
	req.Header.Set("Hookento-Attempt", strconv.Itoa(j.Attempts))
	if j.ConfirmWithinSeconds > 0 {
		req.Header.Set("Hookento-Confirm-Url", w.publicURL+"/confirm/"+j.ID+"/"+w.vault.Sign(j.ID))
	}
	res, err := w.client.Do(req)
	if err != nil {
		o.Attempt.Error = err.Error()
		return
	}
	defer res.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
	o.Attempt.StatusCode = res.StatusCode
	// Postgres text can't hold NUL bytes or invalid UTF-8.
	o.Attempt.Response = strings.ReplaceAll(strings.ToValidUTF8(string(snippet), ""), "\x00", "")
	o.Success = res.StatusCode >= 200 && res.StatusCode < 300
	if o.Success {
		return
	}
	o.Attempt.Error = "endpoint answered " + strconv.Itoa(res.StatusCode)
	o.Gone = res.StatusCode == http.StatusGone
	if d := retryAfter(res.Header.Get("Retry-After")); d > 0 {
		o.RetryIn = d
	}
	return
}

func retryAfter(v string) time.Duration {
	var d time.Duration
	if n, err := strconv.Atoi(v); err == nil {
		d = time.Duration(min(n, 86400)) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = time.Until(t)
	}
	return min(d, 24*time.Hour)
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"),
}

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// SafeClient refuses private addresses at connect time, after DNS has resolved, so a
// hostname can't be pointed at internal services. It ignores proxy settings for the
// same reason, and doesn't follow redirects.
func SafeClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		d.Control = func(_, addr string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(addr)
			if err != nil || !publicAddr(ap.Addr()) {
				return errors.New("endpoint resolves to a private address")
			}
			return nil
		}
	}
	return &http.Client{
		Transport:     &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConnsPerHost: 10, IdleConnTimeout: 60 * time.Second, ForceAttemptHTTP2: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
