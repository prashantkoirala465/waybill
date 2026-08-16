# Waybill

A reliable webhook delivery service: signed, retried, and observable delivery
of events from your backend to customer-registered HTTP endpoints.

**Status**: early build (Phase 0 of 9 — scaffolding, config, health checks, CI).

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

## Stack

Go, Postgres (also used as the delivery queue via `SELECT ... FOR UPDATE SKIP
LOCKED` — no separate broker, one durability boundary instead of two), Redis
(per-endpoint rate limiting and shared circuit-breaker state only), `chi`.

## Local development

```bash
cp .env.example .env
docker compose up -d postgres redis
go run ./cmd/api
go run ./cmd/worker
```

## Before opening a PR

```bash
go vet ./...
golangci-lint run ./...
go test -race -cover ./...
```

CI runs the same checks, plus `gitleaks`, `gosec`, `govulncheck`, and a Docker
build for both the `api` and `worker` images — see `.github/workflows/ci.yml`.
