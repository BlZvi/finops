"""Exercise the production Compose files on isolated networks with disposable data."""

import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import uuid


def check(root, image):
    project = "finops-test-" + uuid.uuid4().hex
    with tempfile.TemporaryDirectory() as tmp:
        stage = Path(tmp)
        deploy = stage / "deploy"
        (deploy / "postgres").mkdir(parents=True)
        (stage / "examples").mkdir()
        for name in ("deploy/docker-compose.production.yml", "deploy/postgres/production.sql",
                     "deploy/prepare-production.sh", "examples/pilot.toml"):
            (stage / name).write_bytes((root / name).read_bytes().replace(b"\r\n", b"\n"))
        # Ignore local .env files, host credentials, port settings and production paths.
        env = dict(os.environ)
        env.pop("FINOPS_PRODUCTION_DIR", None)
        env.update(FINOPS_IMAGE=image, FINOPS_PORT="0")
        config = deploy / "production"
        if os.name == "posix":
            subprocess.run(["sh", "deploy/prepare-production.sh"], check=True, cwd=stage, env=env)
            if subprocess.run(["sh", "deploy/prepare-production.sh"], cwd=stage, env=env).returncode == 0:
                raise RuntimeError("The setup script overwrote an existing installation")
        else:
            config.mkdir(mode=0o700)
            for name in ("admin-password", "app-password"):
                (config / name).write_text(secrets.token_hex(32), encoding="ascii")
        # Only the first project of the example is used. ADC fails locally by design.
        sample = (stage / "examples/pilot.toml").read_text(encoding="utf-8")
        (config / "config.toml").write_text(
            "[[connections]]".join(sample.split("[[connections]]")[:2]), encoding="utf-8"
        )
        (stage / "offline.yml").write_text(
            """services:
  finops:
    environment:
      GOOGLE_APPLICATION_CREDENTIALS: /missing/unused.json
      GCE_METADATA_HOST: 127.0.0.1:1
networks:
  default:
    internal: true
""", encoding="ascii")
        compose = ["docker", "compose", "-p", project, "-f", "deploy/docker-compose.production.yml",
                   "-f", "offline.yml"]

        def run(*args, **kwargs):
            return subprocess.run([*compose, *args], cwd=stage, env=env, check=True, **kwargs)

        def read(*args):
            return run(*args, stdout=subprocess.PIPE, text=True).stdout

        model = json.loads(read("config", "--format", "json"))
        app, db = (model["services"][name] for name in ("finops", "postgres"))
        if (app["image"] != image or "build" in app or db.get("ports")
                or app["ports"][0]["host_ip"] != "127.0.0.1"
                or not all(n.get("internal") for n in model["networks"].values())):
            raise RuntimeError("Unexpected image, published ports or network access")
        try:
            run("up", "-d", "--no-build", "--wait", "--wait-timeout", "150")
            inside = ("exec", "-T", "finops")
            page = read(*inside, "wget", "-qO-", "http://127.0.0.1:8080/")
            if "<html" not in page.lower():
                raise RuntimeError("Missing dashboard")
            probe = subprocess.run([*compose, *inside, "wget", "-S", "-O", "/dev/null",
                                    "http://127.0.0.1:8080/readyz"],
                                   cwd=stage, env=env, text=True, capture_output=True)
            if "503" not in probe.stderr:
                raise RuntimeError("Unavailable data must return HTTP 503")
            state = read("exec", "-T", "postgres", "psql", "-U", "postgres", "-d", "finops",
                         "-Atc", """SELECT r.rolsuper, count(*)
                            FROM pg_roles r, connections c
                            WHERE r.rolname='finops' AND c.enabled AND c.worker='billing'
                              AND c.spec->>'managed'='allocation' GROUP BY r.rolsuper""")
            if state.strip() != "f|1":
                raise RuntimeError("Expected a non-superuser service and one managed account")
            print("Production Compose migration, dashboard, worker and readiness checks passed.")
        except Exception:
            run("logs", "--tail=35")
            raise
        finally:
            # This random project owns only the temporary volumes created by this test.
            run("down", "--volumes", "--timeout", "15")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image")
    parser.add_argument("--root", type=Path, default=Path(__file__).resolve().parents[1])
    args = parser.parse_args()
    check(args.root, args.image)
