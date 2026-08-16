# Waybill

A reliable webhook delivery service: signed, retried, and observable delivery
of events from your backend to customer-registered HTTP endpoints.

**Status**: feature-complete through Phase 8 of 9 (scaffolding, identity,
ingestion, delivery, reliability, security hardening, observability, admin
API). Phase 9 (graceful shutdown, migration-round-trip CI gate, load testing)
remains.

## The problem

Any backend that notifies third parties of events (`order.created`,
`payment.failed`, ...) runs into the same hard sub-problems every time:
retrying a failing endpoint without hammering it forever, proving delivery
actually happened, not losing events on a crash mid-dispatch, keeping one slow
customer endpoint from backing up delivery to everyone else, and not turning
"let customers register a URL" into an SSRF hole.

Waybill solves those once, generically, so a backend team doesn't have to
rebuild this machinery for every product that needs to call out to customer
webhooks.

## Architecture

```mermaid
flowchart LR
    Caller -->|"Bearer API key"| API
    API -->|"write event + fan out<br/>(one transaction)"| PG[(Postgres)]
    Worker -->|"SELECT ... FOR UPDATE<br/>SKIP LOCKED"| PG
    Worker -->|"signed HTTP POST"| Endpoint["Customer endpoint"]
    Worker -->|"rate limit +<br/>circuit breaker state"| Redis[(Redis)]
    API -->|"per-tenant<br/>rate limit"| Redis
    API -.->|"/metrics"| Prometheus
    Worker -.->|"/metrics"| Prometheus
    Prometheus --> Grafana
```

Postgres is the delivery queue itself (`SELECT ... FOR UPDATE SKIP LOCKED`)
— no separate broker, one durability boundary instead of two. Redis is used
narrowly: rate-limit token buckets and circuit-breaker state, never anything
that needs to survive a restart.

## What it does

- **Ingest & fan out** — `POST /v1/events` writes the event and creates one
  delivery per matching, enabled endpoint in the same transaction. Idempotent
  on `idempotency_key`: a retried POST returns the original event and never
  double-delivers.
- **Sign & deliver** — HMAC-SHA256 (Stripe/Svix-style header), a worker pool
  claiming work via Postgres `SELECT ... FOR UPDATE SKIP LOCKED`, exponential
  backoff with full jitter, and dead-lettering after 8 attempts. Manual
  replay via `POST /v1/deliveries/{id}/replay`.
- **Stay safe** — every registered URL is validated against a private/
  loopback/link-local/multicast blocklist twice: once at registration, and
  again at dispatch time via a custom dialer that checks the *resolved* IP
  right before connecting, closing the DNS-rebinding gap a registration-only
  check can't.
- **Stay polite** — a per-tenant ingestion rate limit and a per-endpoint
  dispatch rate limit (same Redis token-bucket primitive, reused), plus a
  circuit breaker that pauses dispatch to a repeatedly-failing endpoint
  instead of retrying against something that's clearly down.
- **Stay observable** — Prometheus metrics on both binaries, structured JSON
  logs throughout, and a handful of hand-placed OpenTelemetry spans around
  ingestion and dispatch.
- **Manage itself** — full endpoint CRUD (soft-disable, not hard delete —
  delivery history stays intact), API-key issuance/revocation for a tenant's
  own application, and delivery-log query/filter endpoints.

## Stack

Go, Postgres (also the delivery queue), Redis (rate limiting + circuit
breaker state only — never the durability-critical path), `chi`, Prometheus
+ Grafana, OpenTelemetry.

## Quickstart

```bash
cp .env.example .env
docker compose up -d
```

That's the whole stack: Postgres, Redis, a one-shot `migrate` job, `api`
(`:8080`), `worker` (metrics on `:9091`), Prometheus (`:9090`), and Grafana
(`:3000`, anonymous viewer access, a "Waybill" dashboard pre-provisioned).

```bash
go run ./cmd/seed          # prints an application_id and a one-time API key
```

```bash
curl -X POST localhost:8080/v1/endpoints \
  -H "Authorization: Bearer <key>" -H "Content-Type: application/json" \
  -d '{"url":"https://example.com/hook","subscribed_event_types":["order.created"]}'

curl -X POST localhost:8080/v1/events \
  -H "Authorization: Bearer <key>" -H "Content-Type: application/json" \
  -d '{"type":"order.created","payload":{"order_id":"o_1"},"idempotency_key":"demo-1"}'
```

The worker picks up the delivery on its next poll and signs/POSTs it to the
endpoint. Watch it happen in `docker compose logs -f worker`, or open Grafana.

## API surface

| Route | What it does |
|---|---|
| `POST /v1/endpoints` | Register a delivery target. Returns its signing secret once. |
| `GET /v1/endpoints` | List the caller's endpoints. |
| `GET /v1/endpoints/{id}` | Get one endpoint (never includes the secret). |
| `PUT /v1/endpoints/{id}` | Update URL/description/subscriptions — re-validated through the same SSRF checks as creation. |
| `DELETE /v1/endpoints/{id}` | Soft-disable; delivery history stays intact. |
| `POST /v1/endpoints/{id}/rotate-secret` | Issue a new secret; the old one keeps verifying for 24h. |
| `POST /v1/api-keys` | Mint another key for the caller's own application. Returns the key once. |
| `GET /v1/api-keys` | List the caller's keys (never includes the key value). |
| `DELETE /v1/api-keys/{id}` | Revoke a key immediately. |
| `POST /v1/events` | Ingest an event, fan out to matching endpoints. |
| `GET /v1/events` | List ingested events for the caller's application. |
| `GET /v1/deliveries` | List deliveries, filterable by `status` and `endpoint_id`. |
| `GET /v1/deliveries/{id}` | Delivery detail plus its full attempt history. |
| `POST /v1/deliveries/{id}/replay` | Re-deliver (fresh row; original's history is untouched). |
| `GET /v1/ping` | Auth check. |
| `GET /healthz` | Liveness — checks Postgres and Redis. |
| `GET /metrics` | Prometheus exposition (both `api` and `worker`, unauthenticated). |

All `/v1/*` routes require `Authorization: Bearer <api key>`.

## Local development (without Docker)

```bash
docker compose up -d postgres redis
go run ./cmd/migrate up
go run ./cmd/api      # separate terminal
go run ./cmd/worker   # separate terminal
```

## Before opening a PR

```bash
go vet ./...
golangci-lint run ./...
go test -race -cover ./...
go test -race -tags=integration ./tests/integration/...   # needs Postgres+Redis running
```

CI runs the same checks, plus `gitleaks`, `gosec`, `govulncheck`, and a Docker
build for both the `api` and `worker` images — see `.github/workflows/ci.yml`.

## Roadmap / not implemented

- Graceful in-flight-dispatch draining on shutdown, tested migration
  round-trips as a CI gate, load testing (Phase 9)
- Exactly-once delivery (impossible to guarantee here — at-least-once is the
  honest contract; dedupe on `delivery_id`)
- Strict per-endpoint ordering (best-effort only)
- Per-key scoped permissions (every key for an application can do everything
  that application can, including minting further keys)
- mTLS to customer endpoints
- Multi-region/HA
