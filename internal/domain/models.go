package domain

import "time"

// AlertsCustomer is the reserved customer whose endpoints receive Hookento's own alerts.
const AlertsCustomer = "_alerts"

// Source is a place webhooks come in from.
type Source struct {
	ID                string            `db:"id" json:"id"`
	ProjectID         string            `db:"project_id" json:"-"`
	Name              string            `db:"name" json:"name"`
	Provider          string            `db:"provider" json:"provider"`
	Token             string            `db:"token" json:"-"`
	SecretEnc         []byte            `db:"secret_enc" json:"-"`
	SignatureHeader   string            `db:"signature_header" json:"signature_header,omitempty"`
	IDHeader          string            `db:"id_header" json:"id_header,omitempty"`
	ExpectedTypes     []string          `db:"expected_types" json:"expected_types"`
	PollKeyEnc        []byte            `db:"poll_key_enc" json:"-"`
	PollCursor        *time.Time        `db:"poll_cursor" json:"poll_cursor,omitempty"`
	MaxSilenceSeconds int               `db:"max_silence_seconds" json:"max_silence_seconds"`
	LastEventAt       *time.Time        `db:"last_event_at" json:"last_event_at"`
	CreatedAt         time.Time         `db:"created_at" json:"created_at"`
	Connection        map[string]string `db:"connection" json:"connection"`
	SubscribedTypes   []string          `db:"subscribed_types" json:"subscribed_types"`
	ShapeCursor       string            `db:"shape_cursor" json:"-"`
	IngestURL         string            `db:"-" json:"ingest_url,omitempty"`
}

// Endpoint is a URL we deliver to. It listens to one source, or to one customer's events.
type Endpoint struct {
	ID                   string              `db:"id" json:"id"`
	ProjectID            string              `db:"project_id" json:"-"`
	SourceID             *string             `db:"source_id" json:"source_id,omitempty"`
	Customer             string              `db:"customer" json:"customer,omitempty"`
	URL                  string              `db:"url" json:"url"`
	EventTypes           []string            `db:"event_types" json:"event_types"`
	Filter               map[string][]string `db:"filter" json:"filter"`
	Ordered              bool                `db:"ordered" json:"ordered"`
	RatePerSecond        int                 `db:"rate_per_second" json:"rate_per_second"`
	MaxAttempts          int                 `db:"max_attempts" json:"max_attempts"`
	TimeoutSeconds       int                 `db:"timeout_seconds" json:"timeout_seconds"`
	ConfirmWithinSeconds int                 `db:"confirm_within_seconds" json:"confirm_within_seconds"`
	Template             string              `db:"template" json:"template"`
	Status               string              `db:"status" json:"status"`
	ConsecutiveFailures  int                 `db:"consecutive_failures" json:"consecutive_failures"`
	HeldUntil            *time.Time          `db:"held_until" json:"held_until,omitempty"`
	CreatedAt            time.Time           `db:"created_at" json:"created_at"`
}

// Event is one webhook, received or sent.
type Event struct {
	ID          string            `db:"id" json:"id"`
	ProjectID   string            `db:"project_id" json:"-"`
	SourceID    *string           `db:"source_id" json:"source_id,omitempty"`
	Customer    string            `db:"customer" json:"customer,omitempty"`
	Type        string            `db:"type" json:"type"`
	ExternalID  *string           `db:"external_id" json:"external_id,omitempty"`
	ContentType string            `db:"content_type" json:"content_type"`
	Headers     map[string]string `db:"headers" json:"headers,omitempty"`
	Body        []byte            `db:"body" json:"-"`
	Recovered   bool              `db:"recovered" json:"recovered"`
	ReceivedAt  time.Time         `db:"received_at" json:"received_at"`
	// Deliveries counts deliveries by status. Only set when listing events.
	Deliveries map[string]int `db:"-" json:"deliveries,omitempty"`
}

// Delivery is one event on its way to one endpoint.
type Delivery struct {
	ID            string     `db:"id" json:"id"`
	EventID       string     `db:"event_id" json:"event_id"`
	EndpointID    string     `db:"endpoint_id" json:"endpoint_id"`
	Status        string     `db:"status" json:"status"`
	Attempts      int        `db:"attempts" json:"attempts"`
	NextAttemptAt time.Time  `db:"next_attempt_at" json:"next_attempt_at"`
	LastStatus    int        `db:"last_status" json:"last_status"`
	LastError     string     `db:"last_error" json:"last_error,omitempty"`
	ConfirmBy     *time.Time `db:"confirm_by" json:"confirm_by,omitempty"`
	ConfirmedAt   *time.Time `db:"confirmed_at" json:"confirmed_at,omitempty"`
	CreatedAt     time.Time  `db:"created_at" json:"created_at"`
	CompletedAt   *time.Time `db:"completed_at" json:"completed_at,omitempty"`
}

// Attempt is one try at a delivery.
type Attempt struct {
	DeliveryID string    `db:"delivery_id" json:"delivery_id"`
	StatusCode int       `db:"status_code" json:"status_code"`
	Error      string    `db:"error" json:"error,omitempty"`
	Response   string    `db:"response" json:"response,omitempty"`
	DurationMS int       `db:"duration_ms" json:"duration_ms"`
	At         time.Time `db:"at" json:"at"`
}

// Issue is a problem someone should know about.
type Issue struct {
	ID         string     `db:"id" json:"id"`
	Kind       string     `db:"kind" json:"kind"`
	Subject    string     `db:"subject" json:"subject"`
	Detail     string     `db:"detail" json:"detail"`
	Count      int        `db:"count" json:"count"`
	OpenedAt   time.Time  `db:"opened_at" json:"opened_at"`
	LastSeenAt time.Time  `db:"last_seen_at" json:"last_seen_at"`
	ResolvedAt *time.Time `db:"resolved_at" json:"resolved_at,omitempty"`
}

// Key describes an API key, without the key itself.
type Key struct {
	ID        string     `db:"id" json:"id"`
	Name      string     `db:"name" json:"name"`
	Role      string     `db:"role" json:"role"`
	CreatedAt time.Time  `db:"created_at" json:"created_at"`
	RevokedAt *time.Time `db:"revoked_at" json:"revoked_at,omitempty"`
}

// Project holds its own sources, endpoints and events.
type Project struct {
	ID           string    `db:"id" json:"id"`
	Name         string    `db:"name" json:"name"`
	MonthlyLimit int64     `db:"monthly_limit" json:"monthly_limit"`
	CreatedAt    time.Time `db:"created_at" json:"created_at"`
}

// Job is a claimed delivery with everything needed to send it.
type Job struct {
	ID                   string            `db:"id"`
	ProjectID            string            `db:"project_id"`
	EventID              string            `db:"event_id"`
	EndpointID           string            `db:"endpoint_id"`
	Attempts             int               `db:"attempts"`
	Runs                 int               `db:"runs"`
	SlotReserved         bool              `db:"slot_reserved"`
	EventType            string            `db:"event_type"`
	ContentType          string            `db:"content_type"`
	Headers              map[string]string `db:"headers"`
	Body                 []byte            `db:"body"`
	URL                  string            `db:"url"`
	SecretEnc            []byte            `db:"secret_enc"`
	PrevSecretEnc        []byte            `db:"prev_secret_enc"`
	RatePerSecond        int               `db:"rate_per_second"`
	MaxAttempts          int               `db:"max_attempts"`
	TimeoutSeconds       int               `db:"timeout_seconds"`
	ConfirmWithinSeconds int               `db:"confirm_within_seconds"`
	Template             string            `db:"template"`
}

// User is a person with an account.
type User struct {
	ID        string    `db:"id" json:"id"`
	Email     string    `db:"email" json:"email"`
	Hash      []byte    `db:"password_hash" json:"-"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// Link is a one-time link, to join a project or reset a password.
type Link struct {
	Kind      string  `db:"kind"`
	ProjectID *string `db:"project_id"`
	Role      *string `db:"role"`
	UserID    *string `db:"user_id"`
}

// Membership is a project a user belongs to.
type Membership struct {
	ID   string `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
	Role string `db:"role" json:"role"`
}

// Member is a person in a project.
type Member struct {
	UserID string `db:"user_id" json:"id"`
	Email  string `db:"email" json:"email"`
	Role   string `db:"role" json:"role"`
}

// Usage is a project's event count for one month.
type Usage struct {
	Month    string `json:"month"`
	Received int64  `json:"received"`
	Sent     int64  `json:"sent"`
	Limit    int64  `json:"monthly_limit"`
}

// Over reports whether the limit is used up.
func (u Usage) Over() bool { return u.Limit > 0 && u.Received+u.Sent >= u.Limit }

// Ingested says what happened to an event that was stored.
type Ingested struct {
	EventID    string `json:"id"`
	Duplicate  bool   `json:"duplicate"`
	Deliveries int    `json:"deliveries"`
}

// ReplayFilter picks the deliveries to send again.
type ReplayFilter struct {
	EndpointID string    `json:"endpoint_id" validate:"required"`
	Status     string    `json:"status" validate:"required,oneof=failed succeeded unconfirmed"`
	Since      time.Time `json:"since" validate:"required"`
	Until      time.Time `json:"until"`
}

// Outcome is how one attempt went.
type Outcome struct {
	Attempt Attempt
	Success bool
	Gone    bool
	RetryIn time.Duration
}

// HoldAfter is how many failures in a row it takes before an endpoint is rested.
const HoldAfter = 10

// Finished says what recording an attempt led to.
type Finished struct {
	Exhausted bool
	Failures  int
}

// Unconfirmed counts an endpoint's deliveries that were accepted but never confirmed.
type Unconfirmed struct {
	ProjectID  string `db:"project_id"`
	EndpointID string `db:"endpoint_id"`
	Count      int    `db:"count"`
}
