package repository

import (
	"context"
	"errors"
	"time"

	"github.com/dhawalhost/hookento/utility"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrEmailTaken = errors.New("that email already has an account")
	ErrLastOwner  = errors.New("a project needs at least one owner")
	ErrBadLink    = errors.New("this link has expired or was already used")
	ErrTooMany    = errors.New("you've reached the limit of projects you can create")
)

const SessionLife = 14 * 24 * time.Hour

type User struct {
	ID        string    `db:"id" json:"id"`
	Email     string    `db:"email" json:"email"`
	Hash      []byte    `db:"password_hash" json:"-"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

const userCols = `id,email,password_hash,created_at`

type Link struct {
	Kind      string  `db:"kind"`
	ProjectID *string `db:"project_id"`
	Role      *string `db:"role"`
	UserID    *string `db:"user_id"`
}

// CreateUser adds an account, joining the invited project in the same step if there is one.
func (s *Store) CreateUser(ctx context.Context, email string, hash []byte, invite string) (string, error) {
	id := utility.NewID("usr")
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users (id,email,password_hash) VALUES ($1,$2,$3)`, id, email, hash); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return ErrEmailTaken
			}
			return err
		}
		if invite == "" {
			return nil
		}
		return join(ctx, tx, id, invite)
	})
	return id, err
}

func use(ctx context.Context, tx pgx.Tx, kind, token string) (Link, error) {
	rows, err := tx.Query(ctx, `DELETE FROM links WHERE hash=$1 AND kind=$2 AND expires_at>now() RETURNING kind,project_id,role,user_id`, utility.Hash(token), kind)
	if err != nil {
		return Link{}, err
	}
	l, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[Link])
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrBadLink
	}
	return l, err
}

func join(ctx context.Context, tx pgx.Tx, user, token string) error {
	l, err := use(ctx, tx, "invite", token)
	if err != nil {
		return err
	}
	// Someone who is already in keeps the role they have.
	_, err = tx.Exec(ctx, `INSERT INTO members (project_id,user_id,role) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, l.ProjectID, user, l.Role)
	return err
}

func (s *Store) Join(ctx context.Context, user, token string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return join(ctx, tx, user, token) })
}

func (s *Store) CreateLink(ctx context.Context, l Link, life time.Duration) (string, error) {
	token := utility.NewToken()
	_, err := s.DB.Exec(ctx, `INSERT INTO links (hash,kind,project_id,role,user_id,expires_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		utility.Hash(token), l.Kind, l.ProjectID, l.Role, l.UserID, time.Now().Add(life))
	return token, err
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return one[User](ctx, s, `SELECT `+userCols+` FROM users WHERE email=$1`, email)
}

// SetPassword also signs the user out everywhere.
func (s *Store) SetPassword(ctx context.Context, user string, hash []byte) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return setPassword(ctx, tx, user, hash) })
}

func setPassword(ctx context.Context, tx pgx.Tx, user string, hash []byte) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash=$2 WHERE id=$1`, user, hash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM links WHERE user_id=$1`, user); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, user)
	return err
}

func (s *Store) ResetPassword(ctx context.Context, token string, hash []byte) (user string, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		l, err := use(ctx, tx, "reset", token)
		if err != nil {
			return err
		}
		user = *l.UserID
		return setPassword(ctx, tx, user, hash)
	})
	return
}

// --- sessions ---

func (s *Store) CreateSession(ctx context.Context, user string) (string, error) {
	token := utility.NewToken()
	_, err := s.DB.Exec(ctx, `INSERT INTO sessions (hash,user_id,expires_at) VALUES ($1,$2,$3)`, utility.Hash(token), user, time.Now().Add(SessionLife))
	return token, err
}

func (s *Store) SessionUser(ctx context.Context, token string) (User, error) {
	return one[User](ctx, s, `SELECT `+userCols+` FROM users WHERE id=(SELECT user_id FROM sessions WHERE hash=$1 AND expires_at>now())`, utility.Hash(token))
}

func (s *Store) DeleteSession(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM sessions WHERE hash=$1`, utility.Hash(token))
	return err
}

// LoginBlocked slows down password guessing against one account.
func (s *Store) LoginBlocked(ctx context.Context, email string) (blocked bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT count(*)>=10 FROM login_failures WHERE email_hash=$1 AND at>now()-interval '15 minutes'`, utility.Hash(email)).Scan(&blocked)
	return
}

func (s *Store) LoginFailed(ctx context.Context, email string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO login_failures (email_hash) VALUES ($1)`, utility.Hash(email))
	return err
}

func (s *Store) PruneAccounts(ctx context.Context) error {
	for _, q := range []string{`DELETE FROM sessions WHERE expires_at<now()`, `DELETE FROM links WHERE expires_at<now()`, `DELETE FROM login_failures WHERE at<now()-interval '1 day'`} {
		if _, err := s.DB.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// --- projects and members ---

type Membership struct {
	ID   string `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
	Role string `db:"role" json:"role"`
}

func (s *Store) UserProjects(ctx context.Context, user string) ([]Membership, error) {
	return many[Membership](ctx, s, `SELECT p.id,p.name,m.role FROM members m JOIN projects p ON p.id=m.project_id WHERE m.user_id=$1 ORDER BY p.name,p.id`, user)
}

func (s *Store) MemberRole(ctx context.Context, project, user string) (role string, err error) {
	err = s.DB.QueryRow(ctx, `SELECT role FROM members WHERE project_id=$1 AND user_id=$2`, project, user).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// CreateProjectFor makes a project owned by a user. It has no API key until they create one.
func (s *Store) CreateProjectFor(ctx context.Context, user, name string, monthlyLimit int64, most int) (string, error) {
	id := utility.NewID("prj")
	return id, pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id=$1 FOR UPDATE`, user); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM members WHERE user_id=$1 AND role='owner'`, user).Scan(&have); err != nil {
			return err
		}
		if have >= most {
			return ErrTooMany
		}
		if _, err := tx.Exec(ctx, `INSERT INTO projects (id,name,monthly_limit) VALUES ($1,$2,$3)`, id, name, monthlyLimit); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO members (project_id,user_id,role) VALUES ($1,$2,'owner')`, id, user)
		return err
	})
}

type Member struct {
	UserID string `db:"user_id" json:"id"`
	Email  string `db:"email" json:"email"`
	Role   string `db:"role" json:"role"`
}

func (s *Store) Members(ctx context.Context, project string) ([]Member, error) {
	return many[Member](ctx, s, `SELECT m.user_id,u.email,m.role FROM members m JOIN users u ON u.id=m.user_id WHERE m.project_id=$1 ORDER BY u.email`, project)
}

// ChangeMember sets a role, or removes the member when role is empty.
func (s *Store) ChangeMember(ctx context.Context, project, user, role string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id=$1 FOR UPDATE`, project); err != nil {
			return err
		}
		q, args := `UPDATE members SET role=$3 WHERE project_id=$1 AND user_id=$2`, []any{project, user, role}
		if role == "" {
			q, args = `DELETE FROM members WHERE project_id=$1 AND user_id=$2`, args[:2]
		}
		t, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return ErrNotFound
		}
		var owners int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM members WHERE project_id=$1 AND role='owner'`, project).Scan(&owners); err != nil {
			return err
		}
		if owners == 0 {
			return ErrLastOwner
		}
		return nil
	})
}

// SentThisMonth counts events sent by every project, for the unlicensed limit.
func (s *Store) SentThisMonth(ctx context.Context) (n int64, err error) {
	err = s.DB.QueryRow(ctx, `SELECT coalesce(sum(sent),0)::bigint FROM usage WHERE month=date_trunc('month',now() AT TIME ZONE 'UTC')::date`).Scan(&n)
	return
}
