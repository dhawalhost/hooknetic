# Hookento

Webhook infrastructure for both directions: receive webhooks from other services, send webhooks to your
customers, and find the ones that went missing. One Go binary and Postgres.

## What works today

| Stage | Features |
|---|---|
| Receive | Signature checks for Stripe, GitHub, Shopify, Slack, Razorpay, Standard Webhooks and generic HMAC. Events are stored before they are acknowledged. Duplicates are dropped by the sender's event ID. |
| Send | One API call fans out to every matching endpoint. Idempotency keys, Standard Webhooks signatures, secret rotation with a 24-hour overlap. |
| Route | Event-type wildcards (`invoice.*`) and payload filters. |
| Deliver | Retries with backoff, `Retry-After`, per-endpoint rate limits, optional strict ordering, a hold on failing endpoints, private-network blocking. |
| Recover | Single and bulk replay. Stripe is polled for events that never arrived; for any other sender, post its event list to `/reconcile`. |
| Watch | Issues for silent sources, missed events, bad signatures, failing endpoints, and events accepted but never confirmed as processed. Alerts go out as webhooks. |

## Run it

    for k in POSTGRES_PASSWORD HOOKENTO_SECRET_KEY HOOKENTO_ADMIN_TOKEN; do echo "$k=$(openssl rand -hex 32)"; done > .env
    docker compose up --build

Keep `.env`: the database password and encryption key have to stay the same between runs. Open http://localhost:8080 for
the dashboard and create a project with the admin token from `.env`, or use the API:

    . ./.env
    curl localhost:8080/admin/projects -H "Authorization: Bearer $HOOKENTO_ADMIN_TOKEN" -d '{"name":"demo"}'

Use the returned `api_key` below as `$KEY`.

### Receive

    curl localhost:8080/v1/sources -H "Authorization: Bearer $KEY" -d '{
      "name":"Stripe", "provider":"stripe", "secret":"whsec_...",
      "poll_api_key":"rk_...", "expected_types":["invoice.*"], "max_silence_seconds":86400}'

Give the returned `ingest_url` to the sender, then add an endpoint with that `source_id` to forward to your app.
`poll_api_key` is optional. Use a restricted Stripe key that can only read events, and set `expected_types` to the
types your Stripe webhook subscribes to, or every other type will be reported as missing.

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

### Get alerts

Create an endpoint with `"customer":"_alerts"`.

All routes are in [`routes/routes.go`](routes/routes.go).

## Configuration

| Variable | Default | |
|---|---|---|
| `DATABASE_URL` | required | Postgres |
| `HOOKENTO_SECRET_KEY` | required | 32+ characters. Encrypts stored secrets; losing it makes them unreadable. |
| `HOOKENTO_ADMIN_TOKEN` | required | 32+ characters. Creates projects. |
| `HOOKENTO_PUBLIC_URL` | `http://localhost:8080` | Used in ingest and confirm links |
| `HOOKENTO_WORKERS` | `50` | Concurrent sends per instance |
| `HOOKENTO_RETENTION_DAYS` | `30` | |
| `HOOKENTO_ALLOW_PRIVATE` | `false` | Allows `http://` and private addresses. Development only. |

## Guarantees and limits

- Delivery is at least once. Receivers should ignore a `webhook-id` they have already handled.
- With `ordered`, an event waits for earlier ones. One that uses all its attempts is marked failed and the queue moves on.
- After ten failures in a row an endpoint is held for 1 to 15 minutes at a time. Held events don't use up attempts.
- A `410 Gone` pauses the endpoint. Its events are kept and sent when it is set to `active` again.
- Bodies are limited to 5 MB.
- Dedupe and reconciliation only reach back as far as the retention period.

## Not built yet

1. An embeddable portal for customers to manage their own endpoints
2. Shopify and GitHub recovery without a manual reconcile call, and checks that subscriptions still exist
3. Payload transformations and schema-change detection
4. CLI to forward webhooks to localhost
5. SQS, Kafka and Pub/Sub destinations; client SDKs
6. Users, roles, API key management, billing and usage limits

## Tests

    TEST_DATABASE_URL=postgres://... go test -race ./...

The tests empty the database they are pointed at.
