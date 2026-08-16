DO $$
DECLARE
    t TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['delivery_attempts', 'deliveries', 'events', 'endpoints', 'api_keys']
    LOOP
        EXECUTE format('DROP POLICY IF EXISTS tenant_isolation ON %I', t);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', t);
    END LOOP;
END
$$;

REVOKE ALL ON delivery_attempts FROM waybill_app;
REVOKE ALL ON deliveries FROM waybill_app;
REVOKE ALL ON events FROM waybill_app;
REVOKE ALL ON endpoints FROM waybill_app;
REVOKE ALL ON api_keys FROM waybill_app;
REVOKE ALL ON applications FROM waybill_app;
REVOKE USAGE ON SCHEMA public FROM waybill_app;

DO $$
BEGIN
    EXECUTE format('REVOKE CONNECT ON DATABASE %I FROM waybill_app', current_database());
END
$$;

DROP ROLE IF EXISTS waybill_app;

DROP TABLE IF EXISTS delivery_attempts;
DROP TABLE IF EXISTS deliveries;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS endpoints;
DROP TABLE IF EXISTS api_keys;
DROP TABLE IF EXISTS applications;
