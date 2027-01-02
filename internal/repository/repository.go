// Package repository is the Postgres store. Postgres is also the delivery queue.
package repository

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/dhawalhost/hookento/internal/domain"
	"github.com/dhawalhost/hookento/internal/security"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store keeps everything in Postgres.
type Store struct{ DB *pgxpool.Pool }

// New returns a store on an open pool.
func New(db *pgxpool.Pool) *Store { return &Store{DB: db} }

// HealthCheck lets the readiness probe watch the database.
func (s *Store) HealthCheck(ctx context.Context) error { return s.DB.Ping(ctx) }

// Exclusive runs f while holding a lock, so that only one instance does. If another
// instance has the lock, it returns without running f.
func (s *Store) Exclusive(ctx context.Context, f func(context.Context) error) error {
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var mine bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(727002)`).Scan(&mine); err != nil || !mine {
		return err
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(727002)`) //nolint:errcheck // released with the connection anyway
	return f(ctx)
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
		err = domain.ErrNotFound
	}
	return v, err
}

func (s *Store) exec(ctx context.Context, sql string, args ...any) error {
	t, err := s.DB.Exec(ctx, sql, args...)
	if err == nil && t.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return err
}

// --- projects ---

// CreateProject makes a project with its first API key.
func (s *Store) CreateProject(ctx context.Context, name string) (id, key string, err error) {
	id, key = security.NewID("prj"), "hk_"+security.NewToken()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO projects (id,name) VALUES ($1,$2)`, id, name); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO api_keys (id,project_id,hash) VALUES ($1,$2,$3)`, security.NewID("key"), id, security.Hash(key))
		return err
	})
	return
}

// ProjectForKey finds the project and role behind an API key.
func (s *Store) ProjectForKey(ctx context.Context, key string) (id, role string, err error) {
	err = s.DB.QueryRow(ctx, `SELECT project_id,role FROM api_keys WHERE hash=$1 AND revoked_at IS NULL`, security.Hash(key)).Scan(&id, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.ErrNotFound
	}
	return
}

// --- sources ---

const sourceCols = `id,project_id,name,provider,token,secret_enc,signature_header,id_header,expected_types,poll_key_enc,poll_cursor,max_silence_seconds,last_event_at,created_at,connection,subscribed_types,shape_cursor`

// CreateSource stores a source with a new private address.
func (s *Store) CreateSource(ctx context.Context, x domain.Source) (domain.Source, error) {
	return one[domain.Source](ctx, s, `INSERT INTO sources
		(id,project_id,name,provider,token,secret_enc,signature_header,id_header,expected_types,poll_key_enc,max_silence_seconds,connection)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING `+sourceCols,
		security.NewID("src"), x.ProjectID, x.Name, x.Provider, security.NewToken(), x.SecretEnc, x.SignatureHeader,
		x.IDHeader, nn(x.ExpectedTypes), x.PollKeyEnc, x.MaxSilenceSeconds, x.Connection)
}

// Sources lists a project's sources.
func (s *Store) Sources(ctx context.Context, project string) ([]domain.Source, error) {
	return many[domain.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE project_id=$1 ORDER BY id`, project)
}

// Source returns one source.
func (s *Store) Source(ctx context.Context, project, id string) (domain.Source, error) {
	return one[domain.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE project_id=$1 AND id=$2`, project, id)
}

// SourceByToken finds the source behind an address.
func (s *Store) SourceByToken(ctx context.Context, token string) (domain.Source, error) {
	return one[domain.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE token=$1`, token)
}

// PolledSources lists sources that can be checked for missed events.
func (s *Store) PolledSources(ctx context.Context) ([]domain.Source, error) {
	return many[domain.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE poll_key_enc IS NOT NULL ORDER BY id`)
}

// SilentSources lists sources that have been quiet for too long.
func (s *Store) SilentSources(ctx context.Context) ([]domain.Source, error) {
	return many[domain.Source](ctx, s, `SELECT `+sourceCols+` FROM sources WHERE max_silence_seconds > 0
		AND coalesce(last_event_at,created_at) < now() - make_interval(secs => max_silence_seconds)`)
}

// SetPollCursor records how far a source has been checked.
func (s *Store) SetPollCursor(ctx context.Context, id string, t time.Time) error {
	return s.exec(ctx, `UPDATE sources SET poll_cursor=$2 WHERE id=$1`, id, t)
}

// DeleteSource removes a source and everything that belongs to it.
func (s *Store) DeleteSource(ctx context.Context, project, id string) error {
	return s.exec(ctx, `DELETE FROM sources WHERE project_id=$1 AND id=$2`, project, id)
}

// --- endpoints ---

const endpointCols = `id,project_id,source_id,customer,url,event_types,filter,ordered,rate_per_second,max_attempts,timeout_seconds,confirm_within_seconds,status,consecutive_failures,held_until,created_at,template`

// CreateEndpoint stores an endpoint.
func (s *Store) CreateEndpoint(ctx context.Context, e domain.Endpoint, secretEnc []byte) (domain.Endpoint, error) {
	return one[domain.Endpoint](ctx, s, `INSERT INTO endpoints
		(id,project_id,source_id,customer,url,event_types,filter,ordered,rate_per_second,max_attempts,timeout_seconds,confirm_within_seconds,secret_enc,status,template)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING `+endpointCols,
		security.NewID("ep"), e.ProjectID, e.SourceID, e.Customer, e.URL, nn(e.EventTypes), nm(e.Filter), e.Ordered,
		e.RatePerSecond, e.MaxAttempts, e.TimeoutSeconds, e.ConfirmWithinSeconds, secretEnc, e.Status, e.Template)
}

// Endpoints lists endpoints, narrowed by customer or source when given.
func (s *Store) Endpoints(ctx context.Context, project, customer, source string) ([]domain.Endpoint, error) {
	return many[domain.Endpoint](ctx, s, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1
		AND ($2='' OR customer=$2) AND ($3='' OR source_id=$3) ORDER BY id`, project, customer, source)
}

// Endpoint returns one endpoint.
func (s *Store) Endpoint(ctx context.Context, project, id string) (domain.Endpoint, error) {
	return one[domain.Endpoint](ctx, s, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1 AND id=$2`, project, id)
}

// UpdateEndpoint saves an endpoint's settings and lifts any hold on it.
func (s *Store) UpdateEndpoint(ctx context.Context, e domain.Endpoint) (domain.Endpoint, error) {
	return one[domain.Endpoint](ctx, s, `UPDATE endpoints SET url=$3,event_types=$4,filter=$5,ordered=$6,
		rate_per_second=$7,max_attempts=$8,timeout_seconds=$9,confirm_within_seconds=$10,status=$11,template=$12,
		held_until=NULL WHERE project_id=$1 AND id=$2 RETURNING `+endpointCols,
		e.ProjectID, e.ID, e.URL, nn(e.EventTypes), nm(e.Filter), e.Ordered, e.RatePerSecond, e.MaxAttempts,
		e.TimeoutSeconds, e.ConfirmWithinSeconds, e.Status, e.Template)
}

// DeleteEndpoint removes an endpoint and its deliveries.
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

// Ingest stores an event and queues its deliveries in one transaction, so an
// acknowledged event can't be lost between the two.
func (s *Store) Ingest(ctx context.Context, ev domain.Event) (r domain.Ingested, err error) {
	r.EventID = security.NewID("evt")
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
		if ev.Customer != domain.AlertsCustomer {
			// Spread over several rows so that busy projects don't queue for one.
			received, sent := 1, 0
			if ev.SourceID == nil {
				received, sent = 0, 1
			}
			if _, err := tx.Exec(ctx, `INSERT INTO usage (project_id,month,shard,received,sent)
				VALUES ($1,date_trunc('month',now() AT TIME ZONE 'UTC')::date,$2,$3,$4)
				ON CONFLICT (project_id,month,shard) DO UPDATE SET received=usage.received+excluded.received, sent=usage.sent+excluded.sent`,
				ev.ProjectID, rand.IntN(16), received, sent); err != nil { //nolint:gosec // spreads load, guards nothing
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+endpointCols+` FROM endpoints WHERE project_id=$1
			AND source_id IS NOT DISTINCT FROM $2 AND customer=$3 ORDER BY id`, ev.ProjectID, ev.SourceID, ev.Customer)
		if err != nil {
			return err
		}
		eps, err := pgx.CollectRows(rows, pgx.RowToStructByName[domain.Endpoint])
		if err != nil {
			return err
		}
		for _, ep := range eps {
			if !domain.MatchType(ep.EventTypes, ev.Type) || !domain.MatchFilter(ep.Filter, ev.Body) {
				continue
			}
			if ep.Ordered {
				// Sequence numbers must commit in the order they are handed out.
				if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, ep.ID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO deliveries (id,project_id,event_id,endpoint_id) VALUES ($1,$2,$3,$4)`,
				security.NewID("dlv"), ev.ProjectID, r.EventID, ep.ID); err != nil {
				return err
			}
			r.Deliveries++
		}
		return nil
	})
	return
}

// Events lists events, newest first.
func (s *Store) Events(ctx context.Context, project, source, customer, typ, before string, limit int) ([]domain.Event, error) {
	return many[domain.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND ($2='' OR source_id=$2)
		AND ($3='' OR customer=$3) AND ($4='' OR type=$4) AND ($5='' OR id<$5) ORDER BY id DESC LIMIT $6`,
		project, source, customer, typ, before, limit)
}

// EventsAfter lists events oldest first, for clients that follow along.
func (s *Store) EventsAfter(ctx context.Context, project, source, customer, after string, limit int) ([]domain.Event, error) {
	return many[domain.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND ($2='' OR source_id=$2)
		AND ($3='' OR customer=$3) AND id>$4 ORDER BY id LIMIT $5`, project, source, customer, after, limit)
}

// Event returns one event.
func (s *Store) Event(ctx context.Context, project, id string) (domain.Event, error) {
	return one[domain.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE project_id=$1 AND id=$2`, project, id)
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
func (s *Store) MissingExternalIDs(ctx context.Context, source domain.Source, ids []string) (map[string]bool, error) {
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

// Prune deletes old events that have nothing left to deliver.
func (s *Store) Prune(ctx context.Context, days int) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM events e WHERE received_at < now()-make_interval(days => $1)
		AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.event_id=e.id AND d.status IN ('pending','delivering'))`, days)
	return err
}

// --- deliveries ---

const deliveryCols = `id,event_id,endpoint_id,status,attempts,next_attempt_at,last_status,last_error,confirm_by,confirmed_at,created_at,completed_at`

// Deliveries lists deliveries, newest first.
func (s *Store) Deliveries(ctx context.Context, project, event, endpoint, status, before string, limit int) ([]domain.Delivery, error) {
	return many[domain.Delivery](ctx, s, `SELECT `+deliveryCols+` FROM deliveries WHERE project_id=$1 AND ($2='' OR event_id=$2)
		AND ($3='' OR endpoint_id=$3) AND ($4='' OR status=$4) AND ($5='' OR id<$5) ORDER BY id DESC LIMIT $6`,
		project, event, endpoint, status, before, limit)
}

// EventAttempts lists every attempt to deliver an event.
func (s *Store) EventAttempts(ctx context.Context, project, event string) ([]domain.Attempt, error) {
	return many[domain.Attempt](ctx, s, `SELECT a.delivery_id,a.status_code,a.error,a.response,a.duration_ms,a.at FROM attempts a
		JOIN deliveries d ON d.id=a.delivery_id WHERE d.project_id=$1 AND d.event_id=$2 ORDER BY a.id`, project, event)
}

const replaySet = `UPDATE deliveries SET status='pending',attempts=0,next_attempt_at=now(),lease_until=NULL,completed_at=NULL,
	confirm_by=NULL,confirmed_at=NULL,unconfirmed_flagged=false,slot_reserved=false `

// Replay queues one finished delivery again.
func (s *Store) Replay(ctx context.Context, project, id string) error {
	return s.exec(ctx, replaySet+`WHERE project_id=$1 AND id=$2 AND status IN ('succeeded','failed')`, project, id)
}

// BulkReplay queues every matching delivery again.
func (s *Store) BulkReplay(ctx context.Context, project string, f domain.ReplayFilter) (int64, error) {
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
func (s *Store) Claim(ctx context.Context, limit int) ([]domain.Job, error) {
	return many[domain.Job](ctx, s, `WITH due AS (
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
func (s *Store) ReserveSlot(ctx context.Context, j domain.Job) (bool, error) {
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

// Finish records an attempt and decides what happens next. The runs check means a
// worker that lost its lease can't overwrite a newer attempt.
func (s *Store) Finish(ctx context.Context, j domain.Job, o domain.Outcome) (f domain.Finished, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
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
		f.Exhausted = j.Attempts >= j.MaxAttempts && !o.Gone
		status := "pending"
		if f.Exhausted {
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
			WHERE id=$1 RETURNING consecutive_failures`, j.EndpointID, o.Gone, domain.HoldAfter).Scan(&f.Failures)
	})
	return f, err
}

// Confirm records that a receiver finished processing.
func (s *Store) Confirm(ctx context.Context, id string) error {
	return s.exec(ctx, `UPDATE deliveries SET confirmed_at=coalesce(confirmed_at,now()) WHERE id=$1`, id)
}

// FlagUnconfirmed marks deliveries that were accepted but never confirmed as processed.
func (s *Store) FlagUnconfirmed(ctx context.Context) ([]domain.Unconfirmed, error) {
	return many[domain.Unconfirmed](ctx, s, `WITH f AS (UPDATE deliveries SET unconfirmed_flagged=true WHERE status='succeeded'
		AND confirmed_at IS NULL AND NOT unconfirmed_flagged AND confirm_by<now() RETURNING project_id,endpoint_id)
		SELECT project_id,endpoint_id,count(*) AS count FROM f GROUP BY 1,2`)
}

// --- issues ---

// UpsertIssue opens an issue, or bumps the one already open. fresh says which.
func (s *Store) UpsertIssue(ctx context.Context, project, kind, subject, detail string) (id string, fresh bool, err error) {
	err = s.DB.QueryRow(ctx, `INSERT INTO issues (id,project_id,kind,subject,detail) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (project_id,kind,subject) WHERE resolved_at IS NULL
		DO UPDATE SET count=issues.count+1,last_seen_at=now(),detail=excluded.detail RETURNING id,(xmax=0)`,
		security.NewID("iss"), project, kind, subject, detail).Scan(&id, &fresh)
	return
}

// ResolveIssue closes an open issue by what it is about.
func (s *Store) ResolveIssue(ctx context.Context, project, kind, subject string) error {
	_, err := s.DB.Exec(ctx, `UPDATE issues SET resolved_at=now() WHERE project_id=$1 AND kind=$2 AND subject=$3 AND resolved_at IS NULL`, project, kind, subject)
	return err
}

// ResolveIssueByID closes one open issue.
func (s *Store) ResolveIssueByID(ctx context.Context, project, id string) error {
	return s.exec(ctx, `UPDATE issues SET resolved_at=now() WHERE project_id=$1 AND id=$2 AND resolved_at IS NULL`, project, id)
}

// Issues lists issues, newest first.
func (s *Store) Issues(ctx context.Context, project string, all bool) ([]domain.Issue, error) {
	return many[domain.Issue](ctx, s, `SELECT id,kind,subject,detail,count,opened_at,last_seen_at,resolved_at FROM issues
		WHERE project_id=$1 AND ($2 OR resolved_at IS NULL) ORDER BY id DESC LIMIT 200`, project, all)
}

// Stats counts the last day's deliveries by status.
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
