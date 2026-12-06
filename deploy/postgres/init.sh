#!/bin/sh
# Runs once on first start. The NOLOGIN roles are created by `finops db migrate`; create them
# here too (idempotent) so passwords can be assigned before the first migration.
set -e
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<SQL
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='finops_grafana') THEN CREATE ROLE finops_grafana NOLOGIN; END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname='finops_ai') THEN CREATE ROLE finops_ai NOLOGIN; END IF;
END \$\$;
ALTER ROLE finops_grafana LOGIN PASSWORD '${FINOPS_GRAFANA_DB_PASSWORD}';
ALTER ROLE finops_ai LOGIN PASSWORD '${FINOPS_AI_DB_PASSWORD}';
SQL
