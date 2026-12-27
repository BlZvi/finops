# Deploy FinOps from a built image

Use **one** of the following per environment. No Go installation or application build is required.

- **Cloud Run** runs the dashboard and collector together with Cloud SQL. Use this for the GCP pilot.
- **Docker Compose** runs the same service with persistent PostgreSQL on one Linux amd64 VM. The managed worker expects an attached Google service account that can obtain Google identity tokens for AWS and Azure. Use a dedicated Compute Engine VM with the approved identity, scopes and access to the metadata server.

Both options collect bills from multiple accounts. Inventory is optional. Everyone with dashboard access sees all configured accounts. Confirm access, costs and billing exports with the [pilot checklist](pilot.md#plan-the-pilot) before starting collection.

## Load and check the kit

Use the supplied `finops-deploy-*-linux-amd64.tar.gz` and matching `.sha256` file. The same pair is produced by [CI](https://github.com/BlZvi/finops-dashboard/actions/workflows/ci.yml) on main and attached to [tagged releases](https://github.com/BlZvi/finops-dashboard/releases). For a CI download, extract the outer artifact ZIP first. Use a fresh directory containing one pair. In a POSIX shell with Docker, run

```sh
sha256sum -c finops-deploy-*.tar.gz.sha256
tar -xzf finops-deploy-*.tar.gz
docker load -i finops-image.tar
IMAGE=$(cut -d= -f2 deploy/production.env)
docker run --rm --pull never --network none "$IMAGE" version
docker run --rm --pull never --network none -v "$PWD/examples:/examples:ro" \
  "$IMAGE" pilot check -C /examples/pilot.toml
```

Stop if verification fails. The example reports four billing sources and three inventory sources. The check performs no provider queries. The kit contains the application image, Compose, Terraform modules, examples and instructions. It excludes credentials, Terraform state, customer data and the PostgreSQL image.

On Windows, compare `(Get-FileHash .\finops-deploy-*.tar.gz).Hash` with the first field in the matching checksum file. Then use PowerShell with Docker in Linux container mode.

```powershell
tar -xzf (Get-Item .\finops-deploy-*.tar.gz).FullName
docker load -i finops-image.tar
$sourceImage = (Get-Content deploy/production.env).Split('=')[1]
docker run --rm --pull never --network none -v "$($PWD.Path)/examples:/examples:ro" $sourceImage pilot check -C /examples/pilot.toml
```

For a published release you can also pull the image using the `ghcr.io/…@sha256:…` reference in `image-digest.txt`. Use [GitHub Container Registry read access](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) for private packages. The kit lets you skip registry login for the application image.

## Cloud Run

Follow the [host and target setup](../deploy/gcp/README.md#before-provisioning) from the extracted directory. Bootstrap the host with a blank image. Configure target readers using the numeric `google_subject`. Once approved, [copy the loaded image to the host Artifact Registry](../deploy/gcp/README.md#3-publish-the-reviewed-image-and-start-the-service). Set the Terraform `image` input to the destination digest and review the plan before applying. No GitHub token is needed at runtime.

## Docker Compose

Use a current Docker Compose v2, OpenSSL and a dedicated VM. The service binds only to `127.0.0.1:8080`. Use an SSH tunnel or an authenticated TLS proxy for viewers. This deployment runs one instance on one VM. Arrange disk backups and a restore drill before adopting it long term.

1. Grant the VM identity access to the intended targets. The [reader setup](../deploy/gcp/README.md#2-connect-the-authorized-billing-sources) describes the grants. Use the VM service account’s numeric subject for federation and grant BigQuery access to its job project and export views. No host Cloud Run or Cloud SQL resources are needed for this option.
2. From the extracted directory run `sh deploy/prepare-production.sh` **once**. It creates `deploy/production/` with two random database passwords and a sample `config.toml`. Store a protected backup of this directory. The script refuses to replace an existing directory.
3. Edit `deploy/production/config.toml`. Remove unused connections and replace all sample values. Keep `worker = "billing"`, match the billing tag keys and use only approved AWS regions. Keep the directory private and retain read access for the container users. Never put cloud credentials into the example.
4. Check the edited file offline. Then start the stack when approved. The first start downloads `postgres:16-alpine` if absent, initializes the database and immediately attempts collection. Cloud queries can incur charges.

```sh
docker run --rm --pull never --network none \
  -v "$PWD/deploy/production/config.toml:/etc/finops/config.toml:ro" \
  "$IMAGE" pilot check -C /etc/finops/config.toml

docker compose --env-file deploy/production.env -f deploy/docker-compose.production.yml up -d --wait
curl -sS -i http://127.0.0.1:8080/readyz
```

Open [the dashboard](http://127.0.0.1:8080). A healthy container means the UI responds. Expect `/readyz` to return 503 until all required data arrives. Review [the acceptance checks](pilot.md#accept-the-rollout), using port 8080. For errors, run `docker compose --env-file deploy/production.env -f deploy/docker-compose.production.yml logs --tail=100 finops`.

## Updates and rollback

Keep the same Compose project name (`finops-production` by default) to retain the database volume. Before upgrading, save the configuration, passwords and a fresh database backup outside the VM. For example, on Linux

```sh
umask 077
docker compose --env-file deploy/production.env -f deploy/docker-compose.production.yml \
  exec -T postgres pg_dump -U postgres -Fc finops > "finops-$(date -u +%Y%m%dT%H%M%SZ).dump"
```

Load the next kit in a new directory. Set `FINOPS_PRODUCTION_DIR` to the absolute path of the existing configuration directory and run the same Compose startup command. The passwords initialize the database on the first start only. Changing files alone does not rotate existing database passwords. Avoid `down -v` because it removes the database volume. To roll back, load the previous image and matching configuration, check database migration compatibility and restore the backup if needed.

## Standalone CLI

Tagged releases include Linux, macOS and Windows binaries for amd64 and arm64. Check the selected archive against `checksums.txt`, extract it and run `finops version` or `finops dashboard --demo --addr 127.0.0.1:8097`. The local demo needs no database or cloud credentials.
