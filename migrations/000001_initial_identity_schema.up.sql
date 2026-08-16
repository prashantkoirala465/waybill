CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE applications (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    is_active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE api_keys (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id UUID NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    key_id TEXT NOT NULL UNIQUE,
    hashed_secret TEXT NOT NULL,
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ
);
CREATE INDEX ix_api_keys_application_id ON api_keys(application_id);

CREATE TABLE endpoints (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id UUID NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    url TEXT NOT NULL,
    secret TEXT NOT NULL,
    previous_secret TEXT,
    previous_secret_expires_at TIMESTAMPTZ,
    description TEXT NOT NULL DEFAULT '',
    subscribed_event_types TEXT[] NOT NULL DEFAULT '{}',
    is_enabled BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    disabled_at TIMESTAMPTZ
);
CREATE INDEX ix_endpoints_application_id ON endpoints(application_id);

CREATE TABLE events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id UUID NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    idempotency_key TEXT,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ix_events_application_id ON events(application_id);
CREATE INDEX ix_events_event_type ON events(event_type);
CREATE UNIQUE INDEX ux_events_application_idempotency_key
    ON events(application_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

CREATE TABLE deliveries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id UUID NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    event_id UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    endpoint_id UUID NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'pending',
    attempt_count INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_attempt_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ix_deliveries_application_id ON deliveries(application_id);
CREATE INDEX ix_deliveries_claim ON deliveries(status, next_attempt_at);
CREATE INDEX ix_deliveries_endpoint_id ON deliveries(endpoint_id);

CREATE TABLE delivery_attempts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id UUID NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
    delivery_id UUID NOT NULL REFERENCES deliveries(id) ON DELETE CASCADE,
    attempt_number INT NOT NULL,
    status_code INT,
    error TEXT,
    duration_ms INT,
    attempted_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ix_delivery_attempts_delivery_id ON delivery_attempts(delivery_id);

-- Non-superuser runtime role. Migrations run as the `waybill` owner role
-- (MIGRATION_DATABASE_URL); the application connects as waybill_app
-- (DATABASE_URL), which is NOSUPERUSER/NOBYPASSRLS so RLS below actually
-- takes effect — a superuser connection silently ignores RLS entirely.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'waybill_app') THEN
        CREATE ROLE waybill_app LOGIN PASSWORD 'waybill_app'
            NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
    END IF;
END
$$;

DO $$
BEGIN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO waybill_app', current_database());
END
$$;

GRANT USAGE ON SCHEMA public TO waybill_app;
GRANT SELECT, INSERT, UPDATE ON applications TO waybill_app;
GRANT SELECT, INSERT, UPDATE ON api_keys TO waybill_app;
GRANT SELECT, INSERT, UPDATE ON endpoints TO waybill_app;
GRANT SELECT, INSERT ON events TO waybill_app;
GRANT SELECT, INSERT, UPDATE ON deliveries TO waybill_app;
GRANT SELECT, INSERT ON delivery_attempts TO waybill_app;

-- Row-Level Security: tenant isolation as defense-in-depth. Bypass branch
-- (waybill.bypass_rls = 'on') is used narrowly: once, at auth time, to look
-- up an api_keys row by key_id before the tenant is known, and by
-- admin-authenticated request paths that legitimately need cross-tenant
-- visibility.
--
-- Compares application_id::text rather than casting the GUC to ::uuid:
-- Postgres does not guarantee left-to-right short-circuit evaluation of OR,
-- so when bypass_rls is 'on' and waybill.tenant_id is unset (empty string),
-- the ::uuid cast branch can still be evaluated and raise "invalid input
-- syntax for type uuid" even though the bypass branch alone would satisfy
-- the policy. Text comparison never throws.
DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['api_keys', 'endpoints', 'events', 'deliveries', 'delivery_attempts']
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I
             USING (
                 current_setting(''waybill.bypass_rls'', true) = ''on''
                 OR application_id::text = current_setting(''waybill.tenant_id'', true)
             )
             WITH CHECK (
                 current_setting(''waybill.bypass_rls'', true) = ''on''
                 OR application_id::text = current_setting(''waybill.tenant_id'', true)
             )', t
        );
    END LOOP;
END
$$;
