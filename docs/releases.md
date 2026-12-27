# Release FinOps

The [CI workflow](../.github/workflows/ci.yml) builds and tests a Linux amd64 image. The [deployment guide](deployment.md) is for the receiving team. Publishing a release and deploying to a cloud are separate actions.

| Event | Output |
| --- | --- |
| Pull request to `main` | Tests and a disposable Compose deployment with outbound networking disabled for the services. No package is published. |
| Push to `main` | After test, integration, lint and container checks, a downloadable `finops-deploy-<commit>` [Actions artifact](https://docs.github.com/en/actions/tutorials/store-and-share-data) retained for 14 days. The local image tag is `git-<12 hex characters>`. |
| Approved version tag | The deployment kit, six GoReleaser CLI archives, checksums and `image-digest.txt` on GitHub Releases. The job loads the same image from the kit and pushes it to `ghcr.io/blzvi/finops-dashboard:<version>`. |

## Before the first release

For a public launch, confirm permission to distribute the code and review the history and files that will be visible. Check `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT` in each new clone. If the public repository has a different path, update the module path, Go imports and project links before building.

Enable [private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configuring-private-vulnerability-reporting-for-a-repository) on the public repository. Verify that the reporting option in [SECURITY.md](../SECURITY.md) works.

1. Review the changes, including the package allowlist in `scripts/package_deploy.py`, merge them to `main` and verify the CI run. The image contains the Go service and embedded dashboard. The kit adds the image archive, Terraform, production Compose, examples and operator docs.
2. Restrict creation and modification of release tags to approved maintainers. Review package visibility and the deployment team's access. Only the final job requests write access to repository contents and packages. It uses the [repository token](https://docs.github.com/en/actions/tutorials/publish-packages/publish-docker-images). An existing GHCR package must grant this repository write access. No cloud credential is used by the workflow.
3. When publishing is approved, tag the reviewed commit with a new version. Supported examples include `v1.1.0` and `v1.1.0-rc.1`. Numbered `alpha`, `beta` and `rc` versions become prereleases. There is no moving `latest` image. A tag push starts publication automatically.

```sh
git tag -a v1.1.0 REVIEWED_COMMIT -m "FinOps 1.1.0"
git push origin refs/tags/v1.1.0
```

Check the release, download its kit and checksum, and verify `image-digest.txt`. Send the deployment team the release link. If a release fails after the image push, check both GHCR and GitHub Releases before retrying. Never move a released tag. Use the prior approved digest and matching configuration for rollback.

## Dependency notices

After changing Go dependencies or release targets, run `python3 scripts/notices.py` and review [the generated file](../THIRD_PARTY_NOTICES.txt). The script uses `go list` for each supported platform and collects license and notice files from module roots and imported package directories, including the Go standard library. Review new dependencies for additional attribution requirements. Keep the targets in the script and `.goreleaser.yaml` in sync.

CI checks the generated file and compares the license, security policy and notices with the copies in the CLI archives, deployment kit and container. In the image, they are under `/usr/share/doc/finops/`.

## Local checks without publishing

From the source root, with Docker Compose v2, Python 3.11+, the Go version in `go.mod` and GoReleaser v2.20.7 installed, run

```sh
python3 scripts/notices.py --check
go test ./...
docker build --platform linux/amd64 --provenance=false --build-arg VERSION=local-test -t finops-dashboard:local-test .
python3 scripts/test_production.py finops-dashboard:local-test
python3 scripts/package_deploy.py finops-dashboard:local-test
goreleaser check
goreleaser release --snapshot --skip=publish --parallelism 2
```

The kit and checksum appear in `output/release/`. GoReleaser writes snapshot archives to `dist/` and needs an empty output directory. The Compose test uses a randomly named project and removes its own containers and database after the check.
