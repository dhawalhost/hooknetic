package repository

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dhawalhost/hookento/models"
	"github.com/dhawalhost/hookento/utility"
	"github.com/jackc/pgx/v5"
)

// --- keys, limits and usage ---

func (s *Store) CreateKey(ctx context.Context, project, name, role string) (models.Key, string, error) {
	key := "hk_" + utility.NewToken()
	k, err := one[models.Key](ctx, s, `INSERT INTO api_keys (id,project_id,hash,name,role) VALUES ($1,$2,$3,$4,$5)
		RETURNING id,name,role,created_at,revoked_at`, utility.NewID("key"), project, utility.Hash(key), name, role)
	return k, key, err
}

func (s *Store) Keys(ctx context.Context, project string) ([]models.Key, error) {
	return many[models.Key](ctx, s, `SELECT id,name,role,created_at,revoked_at FROM api_keys WHERE project_id=$1 ORDER BY id`, project)
}

var ErrLastKey = errors.New("this is the only key with full access; create another one first")

// RevokeKey refuses to remove the last full key, which would lock everyone out.
func (s *Store) RevokeKey(ctx context.Context, project, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Locking the project stops two requests from each removing "the other" key.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id=$1 FOR UPDATE`, project); err != nil {
			return err
		}
		t, err := tx.Exec(ctx, `UPDATE api_keys SET revoked_at=now() WHERE project_id=$1 AND id=$2 AND revoked_at IS NULL`, project, id)
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return ErrNotFound
		}
		var left int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM api_keys WHERE project_id=$1 AND role='full' AND revoked_at IS NULL)
			+ (SELECT count(*) FROM members WHERE project_id=$1 AND role='owner')`, project).Scan(&left); err != nil {
			return err
		}
		if left == 0 {
			return ErrLastKey
		}
		return nil
	})
}

const projectCols = `id,name,monthly_limit,created_at`

func (s *Store) Projects(ctx context.Context) ([]models.Project, error) {
	return many[models.Project](ctx, s, `SELECT `+projectCols+` FROM projects ORDER BY id`)
}

func (s *Store) SetLimit(ctx context.Context, project string, limit int64) (models.Project, error) {
	return one[models.Project](ctx, s, `UPDATE projects SET monthly_limit=$2 WHERE id=$1 RETURNING `+projectCols, project, limit)
}

type Usage struct {
	Month    string `json:"month"`
	Received int64  `json:"received"`
	Sent     int64  `json:"sent"`
	Limit    int64  `json:"monthly_limit"`
}

func (u Usage) Over() bool { return u.Limit > 0 && u.Received+u.Sent >= u.Limit }

func (s *Store) Usage(ctx context.Context, project string) (u Usage, err error) {
	err = s.DB.QueryRow(ctx, `SELECT to_char(now() AT TIME ZONE 'UTC','YYYY-MM'), coalesce(sum(u.received),0)::bigint, coalesce(sum(u.sent),0)::bigint, p.monthly_limit
		FROM projects p LEFT JOIN usage u ON u.project_id=p.id AND u.month=date_trunc('month',now() AT TIME ZONE 'UTC')::date
		WHERE p.id=$1 GROUP BY p.id`, project).Scan(&u.Month, &u.Received, &u.Sent, &u.Limit)
	return
}

// FlagLimits warns about projects at their limit. Receiving carries on regardless:
// a webhook turned away is a webhook lost.
func (s *Store) FlagLimits(ctx context.Context) error {
	rows, err := s.DB.Query(ctx, `SELECT p.id FROM projects p JOIN usage u ON u.project_id=p.id AND u.month=date_trunc('month',now() AT TIME ZONE 'UTC')::date
		WHERE p.monthly_limit>0 GROUP BY p.id HAVING sum(u.received+u.sent)>=p.monthly_limit
		AND NOT EXISTS (SELECT 1 FROM issues i WHERE i.project_id=p.id AND i.kind='limit_reached' AND i.opened_at>=date_trunc('month',now()))`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range ids {
		err = errors.Join(err, s.OpenIssue(ctx, id, "limit_reached", id, "This month's event limit is used up. Sending is blocked until next month or a higher limit. Received webhooks are still accepted."))
	}
	return err
}

// --- portal ---

func (s *Store) DeliveryForCustomer(ctx context.Context, project, customer, id string) (models.Delivery, error) {
	return one[models.Delivery](ctx, s, `SELECT `+deliveryCols+` FROM deliveries WHERE project_id=$1 AND id=$3
		AND endpoint_id IN (SELECT id FROM endpoints WHERE project_id=$1 AND customer=$2)`, project, customer, id)
}

// --- monitoring ---

func (s *Store) SetSubscribedTypes(ctx context.Context, id string, types []string) error {
	return s.exec(ctx, `UPDATE sources SET subscribed_types=$2 WHERE id=$1`, id, nn(types))
}

// ObjectVersions returns the newest updated_at received for each object ID.
func (s *Store) ObjectVersions(ctx context.Context, source, typePrefix string, since time.Time) (map[string]time.Time, error) {
	rows, err := s.DB.Query(ctx, `SELECT body FROM events WHERE source_id=$1 AND received_at>=$2 AND starts_with(type,$3)`, source, since, typePrefix)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var body []byte
	_, err = pgx.ForEachRow(rows, []any{&body}, func() error {
		var o struct {
			ID      json.Number `json:"id"`
			Updated time.Time   `json:"updated_at"`
		}
		if json.Unmarshal(body, &o) == nil && o.ID != "" {
			if old, ok := out[o.ID.String()]; !ok || o.Updated.After(old) {
				out[o.ID.String()] = o.Updated
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) AllSources(ctx context.Context) ([]models.Source, error) {
	return many[models.Source](ctx, s, `SELECT `+sourceCols+` FROM sources ORDER BY id`)
}

// UnstudiedEvents returns a source's events that haven't been checked for format changes.
// It leaves the last few seconds alone, because event IDs can commit slightly out of order.
func (s *Store) UnstudiedEvents(ctx context.Context, src models.Source, limit int) ([]models.Event, error) {
	return many[models.Event](ctx, s, `SELECT `+eventCols+` FROM events WHERE source_id=$1 AND id>$2
		AND received_at < now()-interval '10 seconds' ORDER BY id LIMIT $3`, src.ID, src.ShapeCursor, limit)
}

type Field struct {
	Kind string `json:"k"`
	Seen int    `json:"n"`
}

type Shape struct {
	Samples int
	Fields  map[string]Field
}

const establishedAfter = 20 // samples before a field counts as always present

// Learn folds one payload into the shape and describes anything that changed.
func (sh *Shape) Learn(fields map[string]string) (changes []string) {
	if sh.Fields == nil {
		sh.Fields = map[string]Field{}
	}
	for path, f := range sh.Fields {
		// Optional fields come and go; only a field that was in every sample matters.
		if _, ok := fields[path]; !ok && sh.Samples >= establishedAfter && f.Seen == sh.Samples && !parentGone(path, fields) {
			changes = append(changes, strconv.Quote(path)+" is no longer sent")
		}
	}
	for path, kind := range fields {
		f := sh.Fields[path]
		if f.Kind != "" && f.Kind != "null" && kind != "null" && kind != f.Kind && sh.Samples >= establishedAfter {
			changes = append(changes, strconv.Quote(path)+" changed from "+f.Kind+" to "+kind)
		}
		if kind != "null" || f.Kind == "" {
			f.Kind = kind
		}
		f.Seen++
		sh.Fields[path] = f
	}
	sh.Samples++
	return
}

// parentGone avoids listing every child of a field that went away or became null.
func parentGone(path string, fields map[string]string) bool {
	i := strings.LastIndex(path, ".")
	return i > 0 && fields[path[:i]] != "object"
}

func (s *Store) Shape(ctx context.Context, source, typ string) (sh Shape, err error) {
	err = s.DB.QueryRow(ctx, `SELECT samples,fields FROM shapes WHERE source_id=$1 AND type=$2`, source, typ).Scan(&sh.Samples, &sh.Fields)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return
}

func (s *Store) SaveShapes(ctx context.Context, source, cursor string, shapes map[string]*Shape) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		for typ, sh := range shapes {
			if _, err := tx.Exec(ctx, `INSERT INTO shapes (source_id,type,samples,fields) VALUES ($1,$2,$3,$4)
				ON CONFLICT (source_id,type) DO UPDATE SET samples=excluded.samples, fields=excluded.fields`, source, typ, sh.Samples, sh.Fields); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE sources SET shape_cursor=$2 WHERE id=$1`, source, cursor)
		return err
	})
}
