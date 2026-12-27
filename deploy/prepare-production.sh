#!/bin/sh
# Run once on the VM before first startup. Never regenerate existing credentials.
set -eu
cd "$(dirname "$0")"
umask 077
dir=${FINOPS_PRODUCTION_DIR:-./production}
command -v openssl >/dev/null || { echo "Install openssl to generate random passwords." >&2; exit 1; }
mkdir -m 700 "$dir" || { echo "Use a new private directory. Existing configuration and secrets were left untouched." >&2; exit 1; }
for secret in admin-password app-password; do
    openssl rand -hex 32 > "$dir/$secret"
done
cp ../examples/pilot.toml "$dir/config.toml"
# Only the directory owner can traverse it. File mounts must be readable by
# the non-root database and application users inside their containers.
chmod 444 "$dir/admin-password" "$dir/app-password"
chmod 644 "$dir/config.toml"
echo "Replace the example accounts in $dir/config.toml before startup. Keep the directory private and back it up."
