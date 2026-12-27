-- Only runs when initializing a new PostgreSQL volume. The application runs
-- migrations and creates the reporting roles without a superuser login.
\set ON_ERROR_STOP on
DO $setup$
DECLARE
    app_password text := rtrim(pg_read_file('/run/secrets/app_password'), E'\r\n');
BEGIN
    IF length(app_password) < 32 OR app_password ~ E'[\r\n]' THEN
        RAISE EXCEPTION 'Invalid FinOps database secret';
    END IF;
    EXECUTE format('CREATE ROLE finops LOGIN CREATEROLE PASSWORD %L', app_password);
END
$setup$;
GRANT USAGE, CREATE ON SCHEMA public TO finops;
