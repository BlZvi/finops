#!/bin/sh
# Restore a dump produced by backup.sh into an EMPTY database (or one you are replacing).
# Usage: restore.sh /backups/finops-YYYYmmddTHHMMSSZ.dump
# The roles finops_grafana / finops_ai must exist (deploy/postgres/init.sh creates them).
set -eu
: "${PGHOST:=postgres}" "${PGUSER:=finops}" "${PGDATABASE:=finops}"
[ $# -eq 1 ] || { echo "usage: $0 DUMPFILE" >&2; exit 2; }
pg_restore --clean --if-exists --no-owner --dbname="$PGDATABASE" "$1"
# Table grants come back with the dump; schema USAGE does not when the schema was recreated.
psql -v ON_ERROR_STOP=1 -q -d "$PGDATABASE" -c "GRANT USAGE ON SCHEMA public TO finops_grafana, finops_ai;"
echo "restored $1"
