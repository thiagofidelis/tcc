#!/usr/bin/env python3
"""Export selected benchmark evidence without publishing host or application logs."""

import argparse
import gzip
import hashlib
import json
import re
import runpy
import shutil
import tarfile
import tempfile
from pathlib import Path


SCRIPT_DIR = Path(__file__).resolve().parent
STUDY_KEYS = {
    "STUDY_ID", "ACCOUNT_COUNT", "HISTORIES", "RESOURCE_PROFILES",
    "DISCOVERY_RATES", "REPETITIONS",
}
CAMPAIGN_KEYS = {
    "SCENARIO", "ACCOUNT_COUNT", "TRANSACTIONS_PER_ACCOUNT", "RESOURCE_PROFILE",
    "RATES", "WARMUP_DURATION", "TEST_DURATION", "RUN_LABEL",
}
LEVEL_FILES = (
    "summary.json", "docker-stats.csv", "dbstats.jsonl", "consistency.log",
    "exit-code",
)
CPU_FIELDS = {
    "Architecture", "CPU(s)", "Vendor ID", "Model name", "Thread(s) per core",
    "Core(s) per socket", "Socket(s)", "CPU max MHz", "CPU min MHz",
    "L1d cache", "L1i cache", "L2 cache", "L3 cache",
}
SENSITIVE = re.compile(
    rb"BEGIN (?:[A-Z]+ )*PRIVATE KEY|"
    rb"gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|"
    rb"AKIA[A-Z0-9]{16}|sk-[A-Za-z0-9_-]{20,}|"
    rb"(?:password|passwd|secret|token)\s*[=:]\s*[^\s,}]+|"
    rb"(?:postgres(?:ql)?|mongodb|amqps?)://[^\s]+@|"
    rb"/home/|/Users/",
    re.IGNORECASE,
)


def write_bytes(path, content):
    if SENSITIVE.search(content):
        raise ValueError(f"potential sensitive content in {path.name}; review before export")
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(content)


def copy_selected(source, destination):
    if source.is_symlink():
        raise ValueError(f"symbolic links are not exported: {source.name}")
    write_bytes(destination, source.read_bytes())


def copy_environment(source, destination, allowed_keys, read_environment):
    values = read_environment(source)
    if set(values) != allowed_keys:
        raise ValueError(f"unexpected environment keys in {source.name}")
    if any(not re.fullmatch(r"[A-Za-z0-9_.,-]+", value) for value in values.values()):
        raise ValueError(f"unexpected environment value in {source.name}")
    copy_selected(source, destination)
    return values


def host_metadata(campaign):
    lines = (campaign / "system.log").read_text(encoding="utf-8").splitlines()
    cpu = {}
    for line in lines[1:]:
        key, separator, value = line.partition(":")
        if separator and key in CPU_FIELDS:
            cpu[key] = value.strip()
    memory = (campaign / "memory-system.log").read_text(encoding="utf-8")
    memory_line = next(line for line in memory.splitlines() if line.startswith("Mem:"))
    versions = (campaign / "docker-version.log").read_text(encoding="utf-8")
    versions = "\n".join(line for line in versions.splitlines() if "Context:" not in line)
    return {
        "kernel": lines[0].split()[2],
        "cpu": cpu,
        "ram_total_as_recorded_by_free_h": memory_line.split()[1],
        "docker_versions_as_recorded": versions,
        "go_builder_image": "golang:1.25-alpine",
        "database_and_broker_images": [
            "postgres:15-alpine", "mongo:7.0", "rabbitmq:3-management-alpine",
        ],
        "k6_image": "grafana/k6",
        "limitations": [
            "Image digests and the exact K6 and Go compiler versions were not recorded.",
            "Distribution release and disk model were not recorded by the campaign.",
            "RAM is the rounded value recorded by free -h, not an exact byte count.",
        ],
    }


def export_study(source, destination, summarize):
    read_environment = summarize["read_environment"]
    environment = copy_environment(
        source / "study.env", destination / "study.env", STUDY_KEYS, read_environment,
    )
    campaigns = sorted(path for path in (source / "raw").iterdir() if path.is_dir())
    runs, resources = [], []
    for campaign in campaigns:
        target = destination / "raw" / campaign.name
        copy_environment(
            campaign / "campaign.env", target / "campaign.env", CAMPAIGN_KEYS,
            read_environment,
        )
        for level in sorted(campaign.glob("rate-*")):
            for filename in LEVEL_FILES:
                copy_selected(level / filename, target / level.name / filename)
            marker = level / "consistency-failed"
            if marker.exists():
                copy_selected(marker, target / level.name / marker.name)
            run = summarize["read_run"](campaign, level)
            if run is None:
                raise ValueError(f"missing summary for {campaign.name}/{level.name}")
            run["path"] = f"raw/{campaign.name}/{level.name}"
            runs.append(run)
            resources.extend(summarize["read_resources"](campaign, level, run))

    if not runs:
        raise ValueError("no benchmark runs found")
    summarize["write_csv"](destination / "capacity-runs.csv", runs)
    summarize["write_csv"](destination / "capacity-resources.csv", resources)
    # Historical automatic aggregates combine discovery and formal measurements.
    # The formal-only exports below must be used for inferential comparisons.
    for prefix, selected in (
        ("capacity", runs),
        ("formal-only", [run for run in runs if run["run_label"].startswith("formal-rep-")]),
    ):
        aggregates = summarize["aggregate_runs"](selected)
        summarize["write_csv"](destination / f"{prefix}-aggregate.csv", aggregates)
        summarize["write_markdown"](destination / f"{prefix}-REPORT.md", aggregates)
    summarize["write_formal_rates"](destination / "formal-rates.env", runs)
    metadata = json.dumps(host_metadata(campaigns[0]), indent=2, ensure_ascii=False) + "\n"
    write_bytes(destination / "HOST.json", metadata.encode())
    manifest = {
        "schema_version": 1,
        "study_id": environment["STUDY_ID"],
        "run_count": len(runs),
        "formal_run_count": sum(run["run_label"].startswith("formal-rep-") for run in runs),
        "path_policy": "capacity-runs.csv paths are relative to this study directory",
        "derived_files": "CSVs and reports regenerated using the released summarize-capacity.py",
        "omissions": [
            "Application, K6 console, fixture and Compose logs",
            "Full system inventory, hostname, usernames and local absolute paths",
            "Host mpstat/iostat/vmstat logs and memory snapshots",
            "Credentials, database dumps, profiles and .env",
        ],
        "sha256": {},
    }
    for path in sorted(destination.rglob("*")):
        if path.is_file():
            payload = path.read_bytes()
            if SENSITIVE.search(payload):
                raise ValueError(f"potential sensitive content in {path.name}")
            manifest["sha256"][path.relative_to(destination).as_posix()] = hashlib.sha256(payload).hexdigest()
    (destination / "MANIFEST.json").write_text(
        json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8",
    )
    return len(runs)


def archive_study(source, archive):
    # Stable metadata makes the archive reproducible from the same source data.
    with archive.open("xb") as output:
        with gzip.GzipFile(fileobj=output, mode="wb", filename="", mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode="w") as bundle:
                for path in sorted(source.rglob("*")):
                    if not path.is_file():
                        continue
                    info = bundle.gettarinfo(str(path), arcname=f"{source.name}/{path.relative_to(source).as_posix()}")
                    info.uid, info.gid, info.uname, info.gname = 0, 0, "", ""
                    info.mtime, info.mode = 0, 0o644
                    with path.open("rb") as payload:
                        bundle.addfile(info, payload)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("study_dir", type=Path)
    parser.add_argument("--output-dir", type=Path, default=SCRIPT_DIR / "release-assets")
    args = parser.parse_args()
    source = args.study_dir.resolve()
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", source.name):
        parser.error("invalid study directory name")
    output = args.output_dir.resolve()
    if output == source or source in output.parents:
        parser.error("output directory must be outside the source study")
    archive = output / f"benchmarks-{source.name}.tar.gz"
    checksum = output / f"{archive.name}.sha256"
    if archive.exists() or checksum.exists():
        parser.error("archive or checksum already exists; choose a new output directory")
    summarize = runpy.run_path(str(SCRIPT_DIR / "summarize-capacity.py"))
    output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="tcc-evidence-") as scratch:
        staged = Path(scratch) / source.name
        count = export_study(source, staged, summarize)
        temporary_archive = Path(scratch) / archive.name
        archive_study(staged, temporary_archive)
        digest = hashlib.sha256(temporary_archive.read_bytes()).hexdigest()
        # Exclusive creation prevents silently replacing a published artifact.
        with archive.open("xb") as destination, temporary_archive.open("rb") as payload:
            shutil.copyfileobj(payload, destination)
        with checksum.open("x", encoding="utf-8") as destination:
            destination.write(f"{digest}  {archive.name}\n")
    print(f"Exported {count} runs to {archive}")
    print(f"SHA256 {digest}")


if __name__ == "__main__":
    main()
