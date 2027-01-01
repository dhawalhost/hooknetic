# Architecture

Hookento follows go-service-template's layers and is built on [gokit](https://github.com/dhawalhost/gokit).

    cmd/server            starts the service
    cmd/hookento          command line: listen, license
    config                gokit's config plus Hookento's settings
    internal/app          wires everything together; the only place that knows every part
    internal/handler      HTTP in and out, and who a request is for
    internal/service      business rules
    internal/worker       background jobs: delivering, and finding missed events
    internal/repository   Postgres
    internal/provider     how Stripe, GitHub, Shopify and others sign and list events
    internal/transform    payload templates
    internal/license      licence keys
    internal/security     tokens, encryption, signed links
    internal/domain       types, rules and errors; imports none of the above
    migrations            schema changes, applied at startup

## Rules

- Calls go one way: handler, then service, then repository. `TestLayersStaySeparate` fails if an import breaks this.
- Services and workers declare the small interface they need, next to where they use it. Tests pass in fakes.
- Nothing is global. Dependencies go in through constructors, in `internal/app`.
- Errors that callers can act on live in `domain/errors.go` as gokit `AppError`s. Anything else is logged and answered as a 500.
- To change the schema, add a numbered pair of files to `migrations`. Never edit one that has been released.
- To add a sender, teach `provider.Verify` and `provider.Describe` about it. To find its missed events too, implement `provider.Connector`.

## What comes from gokit

Server, middleware, metrics, tracing, health checks, rate limiting, config, logging, errors, response envelope, validation,
encryption, password hashing, IDs and migrations.

## Where Hookento differs, and why

- **Delivery queue:** deliveries are Postgres rows, stored in the same transaction as the event, so an accepted webhook
  can't be lost in between. gokit's `jobqueue` runs on memory or Redis, and its `outbox` is for GORM.
- **Signatures:** each sender signs differently, and customers get Standard Webhooks signatures. gokit's `webhook` has one format of its own.
- **Outgoing requests:** the client refuses private addresses once DNS has resolved, so customers can't reach internal services.
- **Request log:** records the route, such as `/in/{token}`. gokit's masks tokens only when a route matches, so a mistyped
  address such as `/in/<token>/` would be logged in full.
- **Sessions:** kept in Postgres so a password change can end them. gokit's `x/session` keeps them in memory or in the cookie.
- **pgx, not GORM:** the queue depends on `SKIP LOCKED` and other Postgres features.
