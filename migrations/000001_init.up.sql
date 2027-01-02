CREATE TABLE IF NOT EXISTS projects (
  id text PRIMARY KEY, name text NOT NULL, created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS api_keys (
  id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  hash bytea NOT NULL UNIQUE, created_at timestamptz NOT NULL DEFAULT now(), revoked_at timestamptz);
CREATE TABLE IF NOT EXISTS sources (
  id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  name text NOT NULL, provider text NOT NULL, token text NOT NULL UNIQUE, secret_enc bytea,
  signature_header text NOT NULL DEFAULT '', id_header text NOT NULL DEFAULT '',
  expected_types text[] NOT NULL DEFAULT '{}', poll_key_enc bytea, poll_cursor timestamptz,
  max_silence_seconds int NOT NULL DEFAULT 0, last_event_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS endpoints (
  id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  source_id text REFERENCES sources ON DELETE CASCADE, customer text NOT NULL DEFAULT '',
  url text NOT NULL, event_types text[] NOT NULL DEFAULT '{}', filter jsonb NOT NULL DEFAULT '{}',
  secret_enc bytea NOT NULL, prev_secret_enc bytea, prev_secret_until timestamptz,
  ordered boolean NOT NULL DEFAULT false, rate_per_second int NOT NULL DEFAULT 0, next_slot_at timestamptz,
  max_attempts int NOT NULL DEFAULT 10, timeout_seconds int NOT NULL DEFAULT 15,
  confirm_within_seconds int NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused')),
  consecutive_failures int NOT NULL DEFAULT 0, held_until timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((source_id IS NULL) <> (customer = '')));
CREATE INDEX IF NOT EXISTS endpoints_match ON endpoints (project_id, source_id, customer);
CREATE TABLE IF NOT EXISTS events (
  id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  source_id text REFERENCES sources ON DELETE CASCADE, customer text NOT NULL DEFAULT '',
  type text NOT NULL, external_id text, content_type text NOT NULL,
  headers jsonb NOT NULL DEFAULT '{}', body bytea NOT NULL, recovered boolean NOT NULL DEFAULT false,
  received_at timestamptz NOT NULL DEFAULT now());
CREATE UNIQUE INDEX IF NOT EXISTS events_dedupe ON events (project_id, coalesce(source_id,''), customer, external_id);
CREATE INDEX IF NOT EXISTS events_list ON events (project_id, id DESC);
CREATE INDEX IF NOT EXISTS events_age ON events (received_at);
CREATE TABLE IF NOT EXISTS deliveries (
  id text PRIMARY KEY, seq bigserial NOT NULL,
  project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  event_id text NOT NULL REFERENCES events ON DELETE CASCADE,
  endpoint_id text NOT NULL REFERENCES endpoints ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivering','succeeded','failed')),
  attempts int NOT NULL DEFAULT 0, runs int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(), lease_until timestamptz,
  slot_reserved boolean NOT NULL DEFAULT false,
  last_status int NOT NULL DEFAULT 0, last_error text NOT NULL DEFAULT '',
  confirm_by timestamptz, confirmed_at timestamptz, unconfirmed_flagged boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(), completed_at timestamptz,
  UNIQUE (event_id, endpoint_id));
CREATE INDEX IF NOT EXISTS deliveries_due ON deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS deliveries_active ON deliveries (endpoint_id, seq) WHERE status IN ('pending','delivering');
CREATE INDEX IF NOT EXISTS deliveries_leased ON deliveries (lease_until) WHERE status = 'delivering';
CREATE INDEX IF NOT EXISTS deliveries_list ON deliveries (project_id, id DESC);
CREATE INDEX IF NOT EXISTS deliveries_confirm ON deliveries (confirm_by)
  WHERE status = 'succeeded' AND confirmed_at IS NULL AND NOT unconfirmed_flagged;
CREATE TABLE IF NOT EXISTS attempts (
  id bigserial PRIMARY KEY, delivery_id text NOT NULL REFERENCES deliveries ON DELETE CASCADE,
  status_code int NOT NULL, error text NOT NULL, response text NOT NULL, duration_ms int NOT NULL,
  at timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS attempts_delivery ON attempts (delivery_id);
CREATE TABLE IF NOT EXISTS issues (
  id text PRIMARY KEY, project_id text NOT NULL REFERENCES projects ON DELETE CASCADE,
  kind text NOT NULL, subject text NOT NULL, detail text NOT NULL, count int NOT NULL DEFAULT 1,
  opened_at timestamptz NOT NULL DEFAULT now(), last_seen_at timestamptz NOT NULL DEFAULT now(),
  resolved_at timestamptz);
CREATE UNIQUE INDEX IF NOT EXISTS issues_open ON issues (project_id, kind, subject) WHERE resolved_at IS NULL;

-- Added after the first release. Every statement must be safe to run again.
ALTER TABLE projects ADD COLUMN IF NOT EXISTS monthly_limit bigint NOT NULL DEFAULT 0;
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS name text NOT NULL DEFAULT 'First key';
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS role text NOT NULL DEFAULT 'full';
ALTER TABLE sources ADD COLUMN IF NOT EXISTS connection jsonb NOT NULL DEFAULT '{}';
ALTER TABLE sources ADD COLUMN IF NOT EXISTS subscribed_types text[] NOT NULL DEFAULT '{}';
ALTER TABLE sources ADD COLUMN IF NOT EXISTS shape_cursor text NOT NULL DEFAULT '';
ALTER TABLE endpoints ADD COLUMN IF NOT EXISTS template text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS events_source ON events (source_id, id) WHERE source_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS usage (
  project_id text NOT NULL REFERENCES projects ON DELETE CASCADE, month date NOT NULL, shard int NOT NULL,
  received bigint NOT NULL DEFAULT 0, sent bigint NOT NULL DEFAULT 0, PRIMARY KEY (project_id, month, shard));
CREATE TABLE IF NOT EXISTS shapes (
  source_id text NOT NULL REFERENCES sources ON DELETE CASCADE, type text NOT NULL,
  samples int NOT NULL, fields jsonb NOT NULL, PRIMARY KEY (source_id, type));

CREATE TABLE IF NOT EXISTS users (
  id text PRIMARY KEY, email text NOT NULL UNIQUE, password_hash bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS sessions (
  hash bytea PRIMARY KEY, user_id text NOT NULL REFERENCES users ON DELETE CASCADE, expires_at timestamptz NOT NULL);
CREATE TABLE IF NOT EXISTS login_failures (
  email_hash bytea NOT NULL, at timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS login_failures_recent ON login_failures (email_hash, at);
CREATE TABLE IF NOT EXISTS members (
  project_id text NOT NULL REFERENCES projects ON DELETE CASCADE, user_id text NOT NULL REFERENCES users ON DELETE CASCADE,
  role text NOT NULL CHECK (role IN ('owner','member','viewer')), created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, user_id));
CREATE INDEX IF NOT EXISTS members_user ON members (user_id);
-- One-time links: invitations to a project, and password resets.
CREATE TABLE IF NOT EXISTS links (
  hash bytea PRIMARY KEY, kind text NOT NULL CHECK (kind IN ('invite','reset')),
  project_id text REFERENCES projects ON DELETE CASCADE, role text, user_id text REFERENCES users ON DELETE CASCADE,
  expires_at timestamptz NOT NULL);
