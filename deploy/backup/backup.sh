#!/bin/sh
# Dump the finops database to $BACKUP_DIR (default /backups), keep the newest $BACKUP_KEEP files.
# Secrets inside the dump stay encrypted with FINOPS_MASTER_KEY: back that key up SEPARATELY
# (Secret Manager or similar); a dump without it cannot restore any connection.
set -eu
: "${PGHOST:=postgres}" "${PGUSER:=finops}" "${PGDATABASE:=finops}"
BACKUP_DIR="${BACKUP_DIR:-/backups}"
KEEP="${BACKUP_KEEP:-14}"
mkdir -p "$BACKUP_DIR"
out="$BACKUP_DIR/finops-$(date -u +%Y%m%dT%H%M%SZ).dump"
pg_dump --format=custom --no-owner --file="$out.tmp"
mv "$out.tmp" "$out"
echo "backup written: $out ($(wc -c < "$out") bytes)"
# prune (newest first, drop beyond KEEP)
ls -1t "$BACKUP_DIR"/finops-*.dump 2>/dev/null | tail -n +"$((KEEP + 1))" | while read -r f; do rm -f "$f"; echo "pruned $f"; done
