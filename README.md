# Hookento

Webhook infrastructure for both directions: receive webhooks from other services, send webhooks to your
customers, and find the ones that went missing. One Go binary and Postgres.

## What works today

| Stage | Features |
|---|---|
| Receive | Signature checks for Stripe, GitHub, Shopify, Slack, Razorpay, Standard Webhooks and generic HMAC. Events are stored before they are acknowledged. Duplicates are dropped by the sender's event ID. |
| Send | One API call fans out to every matching endpoint. Idempotency keys, Standard Webhooks signatures, secret rotation with a 24-hour overlap. |
| Route | Event-type wildcards (`invoice.*`), payload filters, and JSON templates that reshape the payload. |
| Deliver | Retries with backoff, `Retry-After`, per-endpoint rate limits, optional strict ordering, a hold on failing endpoints, private-network blocking. |
| Recover | Single and bulk replay. Stripe, GitHub and Shopify orders are checked for events that never arrived; for any other sender, post its event list to `/reconcile`. |
| Watch | Issues for webhooks removed or switched off at the sender, dropped event types, silent sources, changed payload formats, bad signatures, failing endpoints, and events accepted but never confirmed as processed. Alerts go out as webhooks. |
| Manage | Dashboard with user accounts, project roles and invitations, a portal your customers can use for their own endpoints, API keys with roles, monthly limits, and a command that forwards events to your machine. |

## Run it

    for k in POSTGRES_PASSWORD APP_SECRET_KEY APP_ADMIN_TOKEN; do echo "$k=$(openssl rand -hex 32)"; done > .env
    docker compose up --build

Keep `.env`: the database password and encryption key have to stay the same between runs. Open http://localhost:8080 for
the dashboard and create an account with the admin token from `.env`. To use only the API instead:

    . ./.env
    curl localhost:8080/admin/projects -H "Authorization: Bearer $APP_ADMIN_TOKEN" -d '{"name":"demo"}'

Use the returned `api_key` below as `$KEY`.

### Receive

    curl localhost:8080/v1/sources -H "Authorization: Bearer $KEY" -d '{
      "name":"Stripe", "provider":"stripe", "secret":"whsec_...",
      "poll_api_key":"rk_...", "expected_types":["invoice.*"], "max_silence_seconds":86400}'

Give the returned `ingest_url` to the sender, then add an endpoint with that `source_id` to forward to your app.

### Find missed events

Set `poll_api_key` on a source, plus `connection` for GitHub and Shopify. Every five minutes Hookento checks that the
sender's webhook still exists and recovers what never arrived.

| Sender | `connection` | The key needs to read | What is recovered |
|---|---|---|---|
| Stripe | | Events and webhook endpoints | The original event, up to 30 days back |
| GitHub | `{"repo":"owner/name"}` | The repository's webhooks | The original event, up to 3 days back |
| Shopify | `{"shop":"store.myshopify.com"}` | Orders | An `orders/changed` event with the order's ID, so you can fetch its current state |

For Shopify, the key is an Admin API token or `client-id:client-secret`, and `expected_types` must include
`orders/updated` or `orders/create`. Shopify doesn't list subscriptions made in `shopify.app.toml` or in the store's own
settings, so those can't be checked. Organization-wide GitHub webhooks and GitHub App webhooks aren't supported.

### Send

    curl localhost:8080/v1/endpoints -H "Authorization: Bearer $KEY" -d '{
      "customer":"acme", "url":"https://acme.example/hooks", "event_types":["order.*"],
      "filter":{"data.currency":["INR","USD"]}, "ordered":false, "rate_per_second":20, "confirm_within_seconds":300}'
    curl localhost:8080/v1/events -H "Authorization: Bearer $KEY" -d '{
      "id":"order-1", "customer":"acme", "type":"order.paid", "data":{"currency":"INR"}}'

### Confirm processing

With `confirm_within_seconds` set, each request carries a `Hookento-Confirm-Url` header. POST to it when the work
is finished. If that doesn't happen in time, an `unconfirmed` issue opens, and
`POST /v1/replay` with `"status":"unconfirmed"` resends those events.

### Reshape payloads

Set `template` on an endpoint to any JSON. `{{data.id}}` copies a value from the event:

    {"text": "Order {{data.id}} paid"}

`POST /v1/templates/preview` with a `template` and a `payload` shows the result without sending it.

### Let customers manage their own endpoints

    curl localhost:8080/v1/portal-links -H "Authorization: Bearer $KEY" -d '{"customer":"acme","hours":24}'

Create a link when a signed-in customer asks for it. It can't be cancelled early, so keep `hours` low.

### Forward events to your machine

    HOOKENTO_API_KEY=... hookento listen --url https://hooks.example.com --to http://localhost:3000/webhooks

A read-only key is enough. Add `--source` or `--customer` to narrow it down.

### Keys and limits

`POST /v1/keys` takes a `name` and a `role`: `full`, `send` or `read`. Set a project's monthly event limit with the admin
token: `PATCH /admin/projects/{id}` and `{"monthly_limit":100000}`. At the limit, sending stops but webhooks are still received.

### Get alerts

Create an endpoint with `"customer":"_alerts"`.

All routes are in [`internal/handler/routes.go`](internal/handler/routes.go). Results come as `{"success":true,"data":...}` and errors as
`{"code":"...","message":"..."}`. See [ARCHITECTURE.md](ARCHITECTURE.md) for how the code is organised.

## Configuration

| Variable | Default | |
|---|---|---|
| `APP_DATABASE_DSN` | required | Postgres |
| `APP_SECRET_KEY` | required | 32+ characters. Encrypts stored secrets; losing it makes them unreadable. |
| `APP_ADMIN_TOKEN` | required | 32+ characters. Creates projects. |
| `APP_PUBLIC_URL` | `http://localhost:8080` | Used in ingest and confirm links |
| `APP_WORKERS` | `50` | Concurrent sends per instance |
| `APP_RETENTION_DAYS` | `30` | |
| `APP_OPEN_SIGNUP` | `false` | Lets anyone create an account. Otherwise people need an invitation or the admin token. |
| `APP_FREE_EVENTS` | `0` | Monthly event limit for projects that users create. 0 means no limit. |
| `APP_LICENSE` | | Licence key. Without one, sending is limited to 1,000 events a month. |
| `APP_ALLOW_PRIVATE` | `false` | Allows `http://` and private addresses. Development only. |
| `APP_METRICS_ADDR` | | Serves Prometheus metrics at `/metrics` on a separate address, such as `:9090`. Keep it private. |

Settings from gokit also work, such as `APP_SERVER_ADDR`, `APP_LOG_LEVEL`, `APP_DATABASE_MAX_OPEN_CONNS` and `APP_TELEMETRY_ENABLED`.
Health checks are at `/health/live` and `/health/ready`.

## Hosting it for customers

Set `APP_OPEN_SIGNUP=true`, `APP_FREE_EVENTS` to your free tier, and `APP_PUBLIC_URL` to an `https://`
address. Raise one project's limit with `PATCH /admin/projects/{id}`.

No email is sent yet, so addresses aren't verified. When someone forgets their password, check who they are, then make a
one-hour link: `POST /admin/reset-links` with the admin token and `{"email":"..."}`.

Your own hosted copy needs a licence key too, or it stops sending after 1,000 events a month. Issue yourself one as below.

## Licence keys

Every copy of Hookento checks for a licence key. Set up once:

1. Run `go run ./cmd/hookento license keys -private ~/hookento-private.key`. Back that file up somewhere safe, and never commit it.
2. Put the public key it prints in `internal/license/public.key`, and commit that.

Then, for each customer who self-hosts:

    go run ./cmd/hookento license issue -private ~/hookento-private.key -customer "Acme" -days 365

They set the result as `APP_LICENSE` and restart. Keys are checked on the customer's own server and nothing is sent anywhere,
so a key can't be cancelled before it expires. After expiry there are 14 days of grace. Without a current key, sending is
limited to 1,000 events a month, and receiving, forwarding and recovery carry on.

## Guarantees and limits

- Delivery is at least once. Receivers should ignore a `webhook-id` they have already handled.
- With `ordered`, an event waits for earlier ones. One that uses all its attempts is marked failed and the queue moves on.
- After ten failures in a row an endpoint is held for 1 to 15 minutes at a time. Held events don't use up attempts.
- A `410 Gone` pauses the endpoint. Its events are kept and sent when it is set to `active` again.
- Bodies are limited to 5 MB.
- Dedupe and reconciliation only reach back as far as the retention period.

## Not built yet

1. Billing and paid plans
2. Email: verifying addresses, sending invitations, self-service password resets
3. Two-factor sign-in, single sign-on and an audit log
4. SQS, Kafka and Pub/Sub destinations
5. Client SDKs. Any Standard Webhooks library can verify what Hookento sends.
6. Recreating a removed webhook at the sender. Hookento tells you, but only holds read access.
7. Shopify recovery for anything other than orders

## Tests

    TEST_DATABASE_URL=postgres://... go test -race ./...

The tests empty the database they are pointed at.

## Licence

Hookento is source-available under the [Elastic License 2.0](LICENSE). You can read, change and run it. You can't offer it to
others as a hosted or managed service, and you can't remove or get around the licence key check. Versions released before this
change stay under MIT; see [NOTICE](NOTICE).
