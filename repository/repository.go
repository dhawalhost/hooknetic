// Package repository is the Postgres store. Postgres is also the delivery queue.
package repository

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/models"
	"github.com/dhawalhost/hookento/utility"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

var ErrNotFound = errors.New("not found")

type Store struct{ DB *pgxpool.Pool }

func Open(ctx context.Context, url string) (*Store, error) {
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db}
	// The lock stops two instances from creating the schema at once.
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(727001)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func many[T any](ctx context.Context, s *Store, sql string, args ...any) ([]T, error) {
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[T])
	if out == nil {
		out = []T{}
	}
	return out, err
}

func one[T any](ctx context.Context, s *Store, sql string, args ...any) (T, error) {
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		var z T
		return z, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[T])
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return v, err
}

func (s *Store) exec(ctx context.Context, sql string, args ...any) error {
	t, err := s.DB.Exec(ctx, sql, args...)
	if err == nil && t.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// --- projects ---

func (s *Store) CreateProject(ctx context.Context, name string) (id, key string, err error) {
	id, key = utility.NewID("prj"), "hk_"+utility.NewToken()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO projects (id,name) VALUES ($1,$2)`, id, name); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO api_keys (id,project_id,hash) VALUES ($1,$2,$3)`, utility.NewID("key"), id, utility.Hash(key))
		return err
	})
	return
}

func (s *Store) ProjectForKey(ctx context.Context, key string) (id, role string, err error) {
	err = s.DB.QueryRow(ctx, `SELECT project_id,role FROM api_keys WHERE hash=$1 AND revoked_at IS NULL`, utility.Hash(key)).Scan(&id, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// --- sources ---

const sourceCols = `id,project_id,name,provider,token,secret_enc,signature_header,id_header,expected_types,poll_key_enc,poll_cursor,max_silence_seconds,last_event_at,created_at,connection,subscribed_types,shape_cursor`

func (s *Store) CreateSource(ctx context.Context, x models.Source) (models.Source, error) {
	return one[models.Source](ctx, s, `INSERT INTO sources
		(id,project_id,name,provider,token,secret_enc,signature_header,id_header,expected_types,poll_key_enc,max_silence_seconds,connection)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING `+sourceCols,
		utility.NewID("src"), x.ProjectID, x.Name, x.Provider, utility.NewToken(), x.SecretEnc, x.SignatureHeader,
		x.IDHeader, nn(x.ExpectedTypes), x.PollKeyEnc, x.MaxSilenceSeconds, x.Connection)
}

func (s *Store) Sources(ctx context.Context, project string) ([]models.Source, error) {
	return many[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE project_id=$1 ORDER BY id`, project)
}

func (s *Store) Source(ctx context.Context, project, id string) (models.Source, error) {
	return one[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE project_id=$1 AND id=$2`, project, id)
}

func (s *Store) SourceByToken(ctx context.Context, token string) (models.Source, error) {
	return one[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE token=$1`, token)
}

func (s *Store) PolledSources(ctx context.Context) ([]models.Source, error) {
	return many[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE poll_key_enc IS NOT NULL ORDER BY id`)
}

func (s *Store) SilentSources(ctx context.Context) ([]models.Source, error) {
	return many[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE max_silence_seconds > 0
		AND coalesce(last_event_at,created_at) < now() - make_interval(secs => max_silence_seconds)`)
}

func (s *Store) SetPollCursor(ctx context.Context, id string, t time.Time) error {
	return s.exec(ctx, `UPDATE sources SET poll_cursor=$2 WHERE id=$1`, id, t)
}

func (s *Store) DeleteSource(ctx context.Context, project, id string) error {
	return s.exec(ctx, `DELETE FROM sources WHERE project_id=$1 AND id=$2`, project, id)
}

// --- endpoints ---

const endpointCols = `id,project_id,source_id,customer,url,event_types,filter,ordered,rate_per_second,max_attempts,timeout_seconds,confirm_within_seconds,status,consecutive_failures,held_until,created_at,template`

func (s *Store) CreateEndpoint(ctx context.Context, e models.Endpoint, secretEnc []byte) (models.Endpoint, error) {
	return one[models.Endpoint](ctx, s, `INSERT INTO endpoints
		(id,project_id,source_id,customer,url,event_types,filter,ordered,rate_per_second,max_attempts,timeout_seconds,confirm_within_seconds,secret_enc,status,template)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING `+endpointCols,
		utility.NewID("ep"), e.ProjectID, e.SourceID, e.Customer, e.URL, nn(e.EventTypes), nm(e.Filter), e.Ordered,
		e.RatePerSecond, e.MaxAttempts, e.TimeoutSeconds, e.ConfirmWithinSeconds, secretEnc, e.Status, e.Template)
}

func (s *Store) Endpoints(ctx context.Context, project, customer, source string) ([]models.Endpoint, error) {
	return many[models.Endpoint](ctx, s, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1
		AND ($2='' OR customer=$2) AND ($3='' OR source_id=$3) ORDER BY id`, project, customer, source)
}

func (s *Store) Endpoint(ctx context.Context, project, id string) (models.Endpoint, error) {
	return one[models.Endpoint](ctx, s, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1 AND id=$2`, project, id)
}

func (s *Store) UpdateEndpoint(ctx context.Context, e models.Endpoint) (models.Endpoint, error) {
	return one[models.Endpoint](ctx, s, `UPDATE endpoints SET url=$3,event_types=$4,filter=$5,ordered=$6,
		rate_per_second=$7,max_attempts=$8,timeout_seconds=$9,confirm_within_seconds=$10,status=$11,template=$12,
		held_until=NULL WHERE project_id=$1 AND id=$2 RETURNING `+endpointCols,
		e.ProjectID, e.ID, e.URL, nn(e.EventTypes), nm(e.Filter), e.Ordered, e.RatePerSecond, e.MaxAttempts,
		e.TimeoutSeconds, e.ConfirmWithinSeconds, e.Status, e.Template)
}

func (s *Store) DeleteEndpoint(ctx context.Context, project, id string) error {
	return s.exec(ctx, `DELETE FROM endpoints WHERE project_id=$1 AND id=$2`, project, id)
}

// RotateSecret keeps the old secret signing alongside the new one for a day.
func (s *Store) RotateSecret(ctx context.Context, project, id string, enc []byte) error {
	return s.exec(ctx, `UPDATE endpoints SET prev_secret_enc=secret_enc, prev_secret_until=now()+interval '24 hours',
		secret_enc=$3 WHERE project_id=$1 AND id=$2`, project, id, enc)
}

// --- events ---

const eventCols = `id,project_id,source_id,customer,type,external_id,content_type,headers,body,recovered,received_at`

type Result struct {
	EventID    string `json:"id"`
	Duplicate  bool   `json:"duplicate"`
	Deliveries int    `json:"deliveries"`
}

// Ingest stores an event and queues its deliveries in one transaction, so an
// acknowledged event can't be lost between the two.
func (s *Store) Ingest(ctx context.Context, ev models.Event) (r Result, err error) {
	r.EventID = utility.NewID("evt")
	if ev.Headers == nil {
		ev.Headers = map[string]string{}
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO events (id,project_id,source_id,customer,type,external_id,content_type,headers,body,recovered)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT DO NOTHING`,
			r.EventID, ev.ProjectID, ev.SourceID, ev.Customer, ev.Type, ev.ExternalID, ev.ContentType, ev.Headers, ev.Body, ev.Recovered)
		if err != nil {
			return err
		}
		if ev.SourceID != nil && !ev.Recovered {
			// Skipping very recent updates avoids contention on busy sources.
			if _, err := tx.Exec(ctx, `UPDATE sources SET last_event_at=now() WHERE id=$1
				AND (last_event_at IS NULL OR last_event_at < now()-interval '5 seconds')`, *ev.SourceID); err != nil {
				return err
			}
		}
		if tag.RowsAffected() == 0 {
			r.Duplicate = true
			return tx.QueryRow(ctx, `SELECT id FROM events WHERE project_id=$1 AND coalesce(source_id,'')=coalesce($2::text,'')
				AND customer=$3 AND external_id=$4`, ev.ProjectID, ev.SourceID, ev.Customer, ev.ExternalID).Scan(&r.EventID)
		}
		if ev.Customer != models.AlertsCustomer {
			// Spread over several rows so that busy projects don't queue for one.
			received, sent := 1, 0
			if ev.SourceID == nil {
				received, sent = 0, 1
			}
			if _, err := tx.Exec(ctx, `INSERT INTO usage (project_id,month,shard,received,sent)
				VALUES ($1,date_trunc('month',now() AT TIME ZONE 'UTC')::date,$2,$3,$4)
				ON CONFLICT (project_id,month,shard) DO UPDATE SET received=usage.received+excluded.received, sent=usage.sent+excluded.sent`,
				ev.ProjectID, rand.IntN(16), received, sent); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1
			AND source_id IS NOT DISTINCT FROM $2 AND customer=$3 ORDER BY id`, ev.ProjectID, ev.SourceID, ev.Customer)
		if err != nil {
			return err
		}
		eps, err := pgx.CollectRows(rows, pgx.RowToStructByName[models.Endpoint])
		if err != nil {
			return err
		}
		for _, ep := range eps {
			if !MatchType(ep.EventTypes, ev.Type) || !MatchFilter(ep.Filter, ev.Body) {
				continue
			}
			if ep.Ordered {
				// Sequence numbers must commit in the order they are handed out.
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, ep.ID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO deliveries (id,project_id,event_id,endpoint_id) VALUES ($1,$2,$3,$4)`,
				utility.NewID("dlv"), ev.ProjectID, r.EventID, ep.ID); err != nil {
				return err
			}
			r.Deliveries++
		}
		return nil
	})
	return
}

func (s *Store) Events(ctx context.Context, project, source, customer, typ, before string, limit int) ([]models.Event, error) {
	return many[models.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND ($2='' OR source_id=$2)
		AND ($3='' OR customer=$3) AND ($4='' OR type=$4) AND ($5='' OR id<$5) ORDER BY id DESC LIMIT $6`,
		project, source, customer, typ, before, limit)
}

// EventsAfter lists events oldest first, for clients that follow along.
func (s *Store) EventsAfter(ctx context.Context, project, source, customer, after string, limit int) ([]models.Event, error) {
	return many[models.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND ($2='' OR source_id=$2)
		AND ($3='' OR customer=$3) AND id>$4 ORDER BY id LIMIT $5`, project, source, customer, after, limit)
}

func (s *Store) Event(ctx context.Context, project, id string) (models.Event, error) {
	return one[models.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND id=$2`, project, id)
}

// DeliveryCounts returns deliveries per status for each event.
func (s *Store) DeliveryCounts(ctx context.Context, events []string) (map[string]map[string]int, error) {
	rows, err := s.DB.Query(ctx, `SELECT event_id,status,count(*) FROM deliveries WHERE event_id=ANY($1) GROUP BY 1,2`, events)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]int{}
	var id, status string
	var n int
	_, err = pgx.ForEachRow(rows, []any{&id, &status, &n}, func() error {
		if out[id] == nil {
			out[id] = map[string]int{}
		}
		out[id][status] = n
		return nil
	})
	return out, err
}

// MissingExternalIDs returns the given provider IDs that this source never received.
func (s *Store) MissingExternalIDs(ctx context.Context, source models.Source, ids []string) (map[string]bool, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT x FROM unnest($3::text[]) x WHERE NOT EXISTS (SELECT 1 FROM events
		WHERE project_id=$1 AND coalesce(source_id,'')=$2 AND customer='' AND external_id=x)`, source.ProjectID, source.ID, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := map[string]bool{}
	for _, x := range list {
		out[x] = true
	}
	return out, err
}

func (s *Store) Prune(ctx context.Context, days int) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM events e WHERE received_at < now()-make_interval(days => $1)
		AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.event_id=e.id AND d.status IN ('pending','delivering'))`, days)
	return err
}

// --- deliveries ---

const deliveryCols = `id,event_id,endpoint_id,status,attempts,next_attempt_at,last_status,last_error,confirm_by,confirmed_at,created_at,completed_at`

func (s *Store) Deliveries(ctx context.Context, project, event, endpoint, status, before string, limit int) ([]models.Delivery, error) {
	return many[models.Delivery](ctx, s, `SELECT `+deliveryCols+` FROM deliveries WHERE project_id=$1 AND ($2='' OR event_id=$2)
		AND ($3='' OR endpoint_id=$3) AND ($4='' OR status=$4) AND ($5='' OR id<$5) ORDER BY id DESC LIMIT $6`,
		project, event, endpoint, status, before, limit)
}

func (s *Store) EventAttempts(ctx context.Context, project, event string) ([]models.Attempt, error) {
	return many[models.Attempt](ctx, s, `SELECT a.delivery_id,a.status_code,a.error,a.response,a.duration_ms,a.at FROM attempts a
		JOIN deliveries d ON d.id=a.delivery_id WHERE d.project_id=$1 AND d.event_id=$2 ORDER BY a.id`, project, event)
}

const replaySet = `UPDATE deliveries SET status='pending',attempts=0,next_attempt_at=now(),lease_until=NULL,completed_at=NULL,
	confirm_by=NULL,confirmed_at=NULL,unconfirmed_flagged=false,slot_reserved=false `

func (s *Store) Replay(ctx context.Context, project, id string) error {
	return s.exec(ctx, replaySet+`WHERE project_id=$1 AND id=$2 AND status IN ('succeeded','failed')`, project, id)
}

type ReplayFilter struct {
	EndpointID string    `json:"endpoint_id" binding:"required"`
	Status     string    `json:"status" binding:"required,oneof=failed succeeded unconfirmed"`
	Since      time.Time `json:"since" binding:"required"`
	Until      time.Time `json:"until"`
}

func (s *Store) BulkReplay(ctx context.Context, project string, f ReplayFilter) (int64, error) {
	if f.Until.IsZero() {
		f.Until = time.Now()
	}
	cond := `status=$5`
	if f.Status == "unconfirmed" {
		cond = `status='succeeded' AND confirmed_at IS NULL AND confirm_by < now() AND $5<>''`
	}
	t, err := s.DB.Exec(ctx, replaySet+`WHERE project_id=$1 AND endpoint_id=$2 AND created_at>=$3 AND created_at<=$4 AND `+cond,
		project, f.EndpointID, f.Since, f.Until, f.Status)
	return t.RowsAffected(), err
}

// Claim leases due deliveries. A crashed worker's lease expires and the delivery
// is picked up again, so delivery is at least once.
func (s *Store) Claim(ctx context.Context, limit int) ([]models.Job, error) {
	return many[models.Job](ctx, s, `WITH due AS (
		SELECT d.id FROM deliveries d JOIN endpoints e ON e.id=d.endpoint_id
		WHERE ((d.status='pending' AND d.next_attempt_at<=now()) OR (d.status='delivering' AND d.lease_until<now()))
		AND e.status='active' AND (e.held_until IS NULL OR e.held_until<=now())
		AND (SELECT count(*) FROM deliveries b WHERE b.endpoint_id=e.id AND b.status='delivering' AND b.lease_until>now()) < 20
		AND (NOT e.ordered OR NOT EXISTS (SELECT 1 FROM deliveries p WHERE p.endpoint_id=d.endpoint_id
			AND p.seq<d.seq AND p.status IN ('pending','delivering')))
		ORDER BY d.next_attempt_at, d.seq LIMIT $1 FOR UPDATE OF d SKIP LOCKED)
		UPDATE deliveries d SET status='delivering',attempts=d.attempts+1,runs=d.runs+1,lease_until=now()+interval '60 seconds'
		FROM due, events ev, endpoints e WHERE d.id=due.id AND ev.id=d.event_id AND e.id=d.endpoint_id
		RETURNING d.id,d.project_id,d.event_id,d.endpoint_id,d.attempts,d.runs,d.slot_reserved,ev.type AS event_type,
		ev.content_type,ev.headers,ev.body,e.url,e.secret_enc,
		CASE WHEN e.prev_secret_until>now() THEN e.prev_secret_enc END AS prev_secret_enc,
		e.rate_per_second,e.max_attempts,e.timeout_seconds,e.confirm_within_seconds,e.template`, limit)
}

// ReserveSlot enforces the endpoint's rate limit across every instance. It returns
// false after rescheduling a delivery whose turn hasn't come yet.
func (s *Store) ReserveSlot(ctx context.Context, j models.Job) (bool, error) {
	if j.RatePerSecond <= 0 || j.SlotReserved {
		return true, nil
	}
	var slot time.Time
	var wait bool
	err := s.DB.QueryRow(ctx, `UPDATE endpoints SET next_slot_at=greatest(coalesce(next_slot_at,now()),now())+interval '1 second'/$2::int
		WHERE id=$1 RETURNING next_slot_at-interval '1 second'/$2::int, next_slot_at-interval '1 second'/$2::int > now()`,
		j.EndpointID, j.RatePerSecond).Scan(&slot, &wait)
	if err != nil || !wait {
		return err == nil, err
	}
	_, err = s.DB.Exec(ctx, `UPDATE deliveries SET status='pending',attempts=attempts-1,next_attempt_at=$3,slot_reserved=true,
		lease_until=NULL WHERE id=$1 AND runs=$2 AND status='delivering'`, j.ID, j.Runs, slot)
	return false, err
}

type Outcome struct {
	Attempt models.Attempt
	Success bool
	Gone    bool
	RetryIn time.Duration
}

const holdAfter = 10 // consecutive failures before an endpoint is rested

// Finish records an attempt and decides what happens next. The runs check means a
// worker that lost its lease can't overwrite a newer attempt.
func (s *Store) Finish(ctx context.Context, j models.Job, o Outcome) error {
	exhausted, failures := false, 0
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO attempts (delivery_id,status_code,error,response,duration_ms) VALUES ($1,$2,$3,$4,$5)`,
			j.ID, o.Attempt.StatusCode, o.Attempt.Error, o.Attempt.Response, o.Attempt.DurationMS); err != nil {
			return err
		}
		if o.Success {
			if _, err := tx.Exec(ctx, `UPDATE deliveries SET status='succeeded',completed_at=now(),lease_until=NULL,slot_reserved=false,
				last_status=$3,last_error='',confirm_by=CASE WHEN $4::int>0 THEN now()+make_interval(secs => $4::int) END
				WHERE id=$1 AND runs=$2 AND status='delivering'`, j.ID, j.Runs, o.Attempt.StatusCode, j.ConfirmWithinSeconds); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE endpoints SET consecutive_failures=0,held_until=NULL WHERE id=$1 AND consecutive_failures>0`, j.EndpointID)
			return err
		}
		exhausted = j.Attempts >= j.MaxAttempts && !o.Gone
		status := "pending"
		if exhausted {
			status = "failed"
		}
		if _, err := tx.Exec(ctx, `UPDATE deliveries SET status=$3,last_status=$4,last_error=$5,lease_until=NULL,slot_reserved=false,
			next_attempt_at=now()+make_interval(secs => $6),completed_at=CASE WHEN $3='failed' THEN now() END
			WHERE id=$1 AND runs=$2 AND status='delivering'`,
			j.ID, j.Runs, status, o.Attempt.StatusCode, o.Attempt.Error, o.RetryIn.Seconds()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `UPDATE endpoints SET consecutive_failures=consecutive_failures+1,
			status=CASE WHEN $2 THEN 'paused' ELSE status END,
			held_until=CASE WHEN consecutive_failures+1>=$3
				THEN now()+make_interval(secs => least(60*power(2,least(consecutive_failures+1-$3,10)),900)) END
			WHERE id=$1 RETURNING consecutive_failures`, j.EndpointID, o.Gone, holdAfter).Scan(&failures)
	})
	if err != nil {
		return err
	}
	switch {
	case o.Success:
		return s.ResolveIssue(ctx, j.ProjectID, "endpoint_failing", j.EndpointID)
	case o.Gone:
		return s.OpenIssue(ctx, j.ProjectID, "endpoint_gone", j.EndpointID, j.URL+" answered 410 Gone. The endpoint is paused and its events are being kept.")
	case exhausted:
		return s.OpenIssue(ctx, j.ProjectID, "delivery_failed", j.EndpointID, fmt.Sprintf("Delivery %s gave up after %d failed attempt(s). Replay it once the endpoint is fixed.", j.ID, j.MaxAttempts))
	case failures == holdAfter:
		return s.OpenIssue(ctx, j.ProjectID, "endpoint_failing", j.EndpointID, fmt.Sprintf("%d failures in a row at %s. Deliveries are slowed down until it recovers.", failures, j.URL))
	}
	return nil
}

func (s *Store) Confirm(ctx context.Context, id string) error {
	return s.exec(ctx, `UPDATE deliveries SET confirmed_at=coalesce(confirmed_at,now()) WHERE id=$1`, id)
}

// FlagUnconfirmed finds deliveries that were accepted but never confirmed as processed.
func (s *Store) FlagUnconfirmed(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `WITH f AS (UPDATE deliveries SET unconfirmed_flagged=true WHERE status='succeeded'
		AND confirmed_at IS NULL AND NOT unconfirmed_flagged AND confirm_by<now() RETURNING project_id,endpoint_id)
		SELECT project_id,endpoint_id,count(*) FROM f GROUP BY 1,2`)
	if err != nil {
		return err
	}
	type hit struct {
		Project, Endpoint string
		N                 int
	}
	hits, err := pgx.CollectRows(rows, pgx.RowToStructByPos[hit])
	if err != nil {
		return err
	}
	for _, h := range hits {
		if err := s.OpenIssue(ctx, h.Project, "unconfirmed", h.Endpoint,
			fmt.Sprintf("%d accepted deliveries were never confirmed as processed.", h.N)); err != nil {
			return err
		}
	}
	return nil
}

// --- issues ---

// OpenIssue raises an issue, or bumps the one already open. A new issue is also
// published to the project's _alerts endpoints.
func (s *Store) OpenIssue(ctx context.Context, project, kind, subject, detail string) error {
	var id string
	var fresh bool
	err := s.DB.QueryRow(ctx, `INSERT INTO issues (id,project_id,kind,subject,detail) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (project_id,kind,subject) WHERE resolved_at IS NULL
		DO UPDATE SET count=issues.count+1,last_seen_at=now(),detail=excluded.detail RETURNING id,(xmax=0)`,
		utility.NewID("iss"), project, kind, subject, detail).Scan(&id, &fresh)
	if err != nil || !fresh {
		return err
	}
	body, err := Envelope("issue.opened", map[string]string{"id": id, "kind": kind, "subject": subject, "detail": detail})
	if err != nil {
		return err
	}
	_, err = s.Ingest(ctx, models.Event{ProjectID: project, Customer: models.AlertsCustomer, Type: "issue.opened",
		ExternalID: &id, ContentType: "application/json", Body: body})
	return err
}

func (s *Store) ResolveIssue(ctx context.Context, project, kind, subject string) error {
	_, err := s.DB.Exec(ctx, `UPDATE issues SET resolved_at=now() WHERE project_id=$1 AND kind=$2 AND subject=$3 AND resolved_at IS NULL`, project, kind, subject)
	return err
}

func (s *Store) ResolveIssueByID(ctx context.Context, project, id string) error {
	return s.exec(ctx, `UPDATE issues SET resolved_at=now() WHERE project_id=$1 AND id=$2 AND resolved_at IS NULL`, project, id)
}

func (s *Store) Issues(ctx context.Context, project string, all bool) ([]models.Issue, error) {
	return many[models.Issue](ctx, s, `SELECT id,kind,subject,detail,count,opened_at,last_seen_at,resolved_at FROM issues
		WHERE project_id=$1 AND ($2 OR resolved_at IS NULL) ORDER BY id DESC LIMIT 200`, project, all)
}

func (s *Store) Stats(ctx context.Context, project string) (map[string]int64, error) {
	out := map[string]int64{"pending": 0, "delivering": 0, "succeeded": 0, "failed": 0}
	rows, err := s.DB.Query(ctx, `SELECT status,count(*) FROM deliveries WHERE project_id=$1 AND created_at>now()-interval '24 hours' GROUP BY 1`, project)
	if err != nil {
		return nil, err
	}
	var k string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&k, &n}, func() error { out[k] = n; return nil })
	return out, err
}

// --- matching ---

// Envelope is the Standard Webhooks payload shape.
func Envelope(typ string, data any) ([]byte, error) {
	return json.Marshal(map[string]any{"type": typ, "timestamp": time.Now().UTC(), "data": data})
}

// MatchType accepts exact names and trailing wildcards such as "invoice.*".
func MatchType(patterns []string, typ string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if p == typ || (strings.HasSuffix(p, "*") && strings.HasPrefix(typ, strings.TrimSuffix(p, "*"))) {
			return true
		}
	}
	return false
}

// MatchFilter requires every dotted path to hold one of its allowed values.
func MatchFilter(filter map[string][]string, body []byte) bool {
	if len(filter) == 0 {
		return true
	}
	var root any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if dec.Decode(&root) != nil {
		return false
	}
next:
	for path, allowed := range filter {
		cur := root
		for _, key := range strings.Split(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return false
			}
			if cur, ok = m[key]; !ok {
				return false
			}
		}
		for _, a := range allowed {
			if fmt.Sprint(cur) == a {
				continue next
			}
		}
		return false
	}
	return true
}

func nn(x []string) []string {
	if x == nil {
		return []string{}
	}
	return x
}

func nm(x map[string][]string) map[string][]string {
	if x == nil {
		return map[string][]string{}
	}
	return x
}
