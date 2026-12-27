"""Bundle a tested image with just the files needed by the deployment team."""

import argparse
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile


ROOT = Path(__file__).resolve().parents[1]
# Do not glob deploy/ or copy a worktree. Those can contain real credentials,
# provider caches, Terraform state or customer configuration.
FILES = [
    "LICENSE",
    "SECURITY.md",
    "THIRD_PARTY_NOTICES.txt",
    "deploy/docker-compose.production.yml",
    "deploy/postgres/production.sql",
    "deploy/prepare-production.sh",
    "deploy/gcp/README.md",
    "deploy/gcp/terraform.tfvars.example",
    "deploy/gcp/variables.tf",
    "deploy/gcp/rollout.tftest.hcl",
    "deploy/gcp/aws-reader/reader.tftest.hcl",
    "deploy/gcp/azure-reader/reader.tftest.hcl",
    "examples/pilot.toml",
    "examples/allocation.toml",
    "examples/inventory-rates.json",
    "examples/ci-rates.json",
    "examples/ci-policy.json",
    "examples/ci-run.json",
    "examples/ci-plan.json",
    "examples/insights-policy.json",
    "docs/pilot.md",
    "docs/deployment.md",
    "docs/ci.md",
    "docs/inventory.md",
    "docs/billing-coverage.md",
    "docs/insights.md",
    "docs/savings-prices.md",
    "docs/slack.md",
    "deploy/slack/manifest.yaml",
]
for module in ["deploy/gcp", "deploy/gcp/aws-reader", "deploy/gcp/azure-reader"]:
    for filename in (".terraform.lock.hcl", "main.tf", "versions.tf", "inventory.tf"):
        FILES.append(f"{module}/{filename}")


def add_text(tar, path, data):
    raw = data.replace(b"\r\n", b"\n")
    info = tarfile.TarInfo(path)
    info.mode = 0o755 if path.endswith(".sh") else 0o644
    info.size = len(raw)
    tar.addfile(info, io.BytesIO(raw))


def package(image, output):
    if not re.fullmatch(r"[a-z0-9][a-z0-9./_-]*:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}", image):
        raise ValueError("Supply a tagged image, such as finops-dashboard:git-abcdef123456")
    version = image.rsplit(":", 1)[1]
    if version == "latest":
        raise ValueError("Select an explicit release or build tag")
    metadata = json.loads(subprocess.check_output(["docker", "image", "inspect", image]))[0]
    if (metadata["Os"], metadata["Architecture"]) != ("linux", "amd64"):
        raise ValueError("The deployment kit requires a Linux amd64 image")
    actual = subprocess.check_output(
        ["docker", "run", "--rm", "--pull=never", "--network=none", image, "version"],
        text=True,
    ).strip()
    if actual != f"finops version {version}":
        raise ValueError(f"{actual} does not match the requested tag {version}")
    output.mkdir(parents=True, exist_ok=True)
    archive = output / f"finops-deploy-{version}-linux-amd64.tar.gz"
    with tempfile.TemporaryDirectory(dir=output) as tmp:
        saved = Path(tmp) / "finops-image.tar"
        subprocess.run(["docker", "image", "save", "-o", str(saved), image], check=True)
        with tarfile.open(archive, "w:gz", compresslevel=5) as tar:
            for name in FILES:
                path = ROOT / name
                if path.is_symlink() or path.resolve() != path:
                    raise ValueError(f"Unexpected symlink in {name}")
                add_text(tar, name, path.read_bytes())
            add_text(tar, "README.md", b"Start with [the deployment guide](docs/deployment.md).\n")
            add_text(tar, "deploy/production.env", f"FINOPS_IMAGE={image}\n".encode())
            add_text(tar, "image-id.txt", (metadata["Id"] + "\n").encode())
            tar.add(saved, arcname="finops-image.tar")
    with archive.open("rb") as src:
        digest = hashlib.file_digest(src, "sha256").hexdigest()
    archive.with_suffix(".gz.sha256").write_bytes(f"{digest}  {archive.name}\n".encode())
    print(f"{archive}  {digest}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image")
    parser.add_argument("--output", type=Path, default=ROOT / "output" / "release")
    args = parser.parse_args()
    package(args.image, args.output)
