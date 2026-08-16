# Contributing

## Setup

```bash
cp .env.example .env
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
go test -race -tags=integration ./tests/integration/...
```

CI runs the same checks, plus `gitleaks`, `gosec`, `govulncheck`, a migration
round-trip (`up` → `down` → `up`), and a Docker build for both the `api` and
`worker` images — see `.github/workflows/ci.yml`. All of it needs to be green.

Migrations: if you touch `migrations/000001_initial_identity_schema.up.sql`
(or add a new pair), write a real `.down.sql`, not a no-op — `migrate down &&
migrate up` is a CI gate, not a suggestion. If you're testing that round-trip
locally against a Postgres instance you're also using for other work, use a
dedicated container — Postgres roles are cluster-wide, not per-database, so
`DROP ROLE waybill_app` in the down migration can fail with a dependency
error if the same role also holds grants in another database on that same
server. This isn't a migration bug; it's what happens when one Postgres
instance is shared across two logical environments that a down-migration
expects to own exclusively. CI never hits this — every run gets a fresh,
single-database Postgres service container.

## Code style

- Type hints via Go's own type system; no `any` where a concrete type
  works.
- Comments explain *why*, not *what* — if removing a comment wouldn't
  confuse a future reader, it shouldn't be there. The codebase leans on this
  a lot for non-obvious tradeoffs (see `internal/ssrf`, `internal/dispatch`,
  `internal/store/rls.go`); match that style rather than narrating what the
  code already says.
- No new dependency for something the standard library or an existing
  dependency already covers.
- RLS-protected tables (`api_keys`, `endpoints`, `events`, `deliveries`,
  `delivery_attempts`) need the same `tenant_isolation` policy pattern as
  the existing ones — see `migrations/000001_initial_identity_schema.up.sql`
  for the canonical policy SQL, and `internal/store/rls.go` for how the app
  sets the session GUCs it reads (`store.WithTenantTx` /
  `store.WithBypassTx` — every RLS-protected query goes through one of
  these, never a bare pool query).
- Metrics: every Prometheus series lives in `internal/metrics`, in one
  file, on purpose — see its package doc before adding a label. No
  `tenant_id`/`endpoint_id` labels; that's an unbounded-cardinality trap,
  not a convenience.

## Tests

- Unit tests live next to the code they test and shouldn't need
  Postgres/Redis where the logic is pure (`internal/dispatch`'s signing and
  backoff math, `internal/ssrf`'s blocklist logic). Where a package
  genuinely needs Redis (`internal/dispatch`'s circuit breaker,
  `internal/ratelimit`'s token bucket), the test reads `REDIS_URL` from the
  environment and calls `t.Skip` if it's unset — CI always has it, local
  runs of `go test ./...` without a Redis nearby just skip those.
- Integration tests (`tests/integration/`, build-tagged `integration`) need
  a running Postgres + Redis (`docker compose up -d postgres redis`) and
  expect `go run ./cmd/migrate up` to have already run.
- A new endpoint or detector without a test isn't done — this project
  verifies everything it claims: RLS isolation is tested by actually
  querying as a different tenant (`TestRLS_BlocksCrossTenantInsert`), the
  circuit breaker is tested by driving it through real state transitions
  against real Redis, SSRF blocking is tested against a real dialer
  refusing a real connection attempt, not just a unit test of the IP-range
  logic in isolation. Prefer that over mocking the thing you're actually
  trying to verify.

## Reporting a security issue

Please don't open a public issue for a vulnerability. Email the address on
the maintainer's GitHub profile instead.
