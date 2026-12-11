"""Run the pinned Linux/amd64 unified -race gate with exact host source bytes.

Usage:
  python scripts/linux_runner.py --project <name>

Builds the single digest-pinned Linux/amd64 runner image
(deploy/docker/Dockerfile.ci-runner: Go 1.27.4 + PostgreSQL 18.7 tools +
Node.js 22), starts the host-owned NATS restart barrier, mounts this repository
for artifacts, and executes /source/scripts/linux_entry.py inside the container.
"""
import argparse
import os
from pathlib import Path
import re
import subprocess

import contracts
import nats_fixture
import release_manifest
import test_runner

PROJECT_RE = release_manifest.PROJECT_RE


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project", required=True)
    args = parser.parse_args(argv)
    project = args.project
    if not re.fullmatch(PROJECT_RE, project):
        parser.error("dedicated verification project required (pangolin-verify-*, pangolin-ci-*, pangolin-release-*, or pangolin-dev-*)")
    dockerfile = release_manifest.RUNNER_DOCKERFILE_REL
    purpose_value = "ci-test-runner"
    image = project + "-runner"
    build_cmd = [
        "docker", "build", "-f", str(contracts.ROOT / dockerfile),
        "--label", "dev.pangolin.source-commit=" + contracts.revision(),
        "--label", "dev.pangolin.purpose=" + purpose_value,
        "-t", image, str(contracts.ROOT),
    ]
    subprocess.run(build_cmd, check=True)
    runner_id = subprocess.check_output(["docker", "image", "inspect", image, "--format", "{{.Id}}"], text=True).strip()
    network = project + "_default"
    cache = project + "-linux-cache"
    purpose = "dev.pangolin.purpose=" + purpose_value
    subprocess.run(["docker", "volume", "create", "--label", "dev.pangolin.owner=pangolin-framework", "--label", purpose, cache], check=True)
    host_drills = os.getenv("PANGOLIN_DRILLS_DIR") or os.getenv("PANGOLIN_M6_DRILLS_DIR")
    if host_drills:
        drills = Path(host_drills).resolve()
        if not drills.is_relative_to(contracts.ROOT) or not (drills / "release-drills.json").is_file():
            parser.error("host drills require a release-drills.json inside this repository tree")
        host_drills = "/source/" + drills.relative_to(contracts.ROOT).as_posix()
    demo_key = os.getenv("PANGOLIN_REALTIME_DEMO_KEY") or os.getenv("PANGOLIN_M7_DEMO_KEY") or "local-ci-realtime-demo-key"
    barrier_rel = "verify-linux-broker-barrier"
    with nats_fixture.broker_restart(project, contracts.ROOT / "artifacts" / barrier_rel):
        environment = {
            "PANGOLIN_EXPECTED_SOURCE": test_runner.source_hash(),
            "PANGOLIN_VERIFY_PROJECT": project,
            "PANGOLIN_M1_ADMIN_DSN": "postgres://pangolin_bootstrap:local-bootstrap-only@postgres:5432/pangolin_m0?sslmode=disable",
            "PANGOLIN_M1_APP_DSN": "postgres://pangolin_app:local-app-only@postgres:5432/pangolin_m0?sslmode=disable",
            "PANGOLIN_M1_WORKER_DSN": "postgres://pangolin_worker:local-worker-only@postgres:5432/pangolin_m0?sslmode=disable",
            "PANGOLIN_M1_NATS_URL": "nats://nats:4222",
            "PANGOLIN_M1_ISSUER": os.getenv("PANGOLIN_M1_ISSUER", "http://127.0.0.1:18180"),
            "PANGOLIN_M1_TOKEN_URL": "http://test-idp:8080/token",
            "PANGOLIN_JWKS_URL": "http://test-idp:8080/jwks.json",
            "PANGOLIN_M3_BROKER_RESTART_DIR": "/source/artifacts/" + barrier_rel,
            "PANGOLIN_DATABASE_POSTGRES_DSN": "postgres://pangolin_app:local-app-only@postgres:5432/pangolin_m0?sslmode=disable",
            "PANGOLIN_DATABASE_MYSQL_DSN": "pangolin_database:local-database-only@tcp(mysql:3306)/pangolin_db_contracts",
                    "PANGOLIN_TEST_MYSQL_DSN": "root:local-root-only@tcp(mysql:3306)/pangolin_db_contracts?parseTime=true&multiStatements=true",
                    "PANGOLIN_REDIS_ADDR": "redis:6379",
                    "PANGOLIN_S3_ENDPOINT": "http://s3:9000",
                    "PANGOLIN_S3_BUCKET": "pangolin-uc-ci",
                    "PANGOLIN_S3_ACCESS_KEY": "pangolin",
                    "PANGOLIN_S3_SECRET_KEY": "pangolin-local-secret",
                    "PANGOLIN_UC_DISPOSABLE_SERVICES": "1",
            "PANGOLIN_RUNNER_IMAGE_ID": runner_id,
            "PANGOLIN_RUNNER_IMAGE": image,
            "PANGOLIN_REALTIME_DEMO_KEY": demo_key,
            "PANGOLIN_M7_DEMO_KEY": demo_key,
            "npm_config_cache": "/cache/npm-cache",
            "CGO_ENABLED": "1",
            "GOTOOLCHAIN": "local",
        }
        if host_drills:
            environment["PANGOLIN_DRILLS_DIR"] = host_drills
        command = [
            "docker", "run", "--rm", "--name", project + "-linux", "--cpus", "2", "--memory", "4g", "--network", network,
            "--label", "dev.pangolin.owner=pangolin-framework", "--label", purpose,
            "-v", str(contracts.ROOT) + ":/source", "-v", str(contracts.ROOT / ".cache/go-mod") + ":/gomod", "-v", cache + ":/cache",
        ]
        for key, value in environment.items():
            command.extend(["-e", key + "=" + value])
        command.extend([image, "python3", "/source/scripts/linux_entry.py"])
        return subprocess.call(command)


if __name__ == "__main__":
    raise SystemExit(main())
