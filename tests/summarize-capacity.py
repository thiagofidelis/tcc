#!/usr/bin/env python3

import argparse
import csv
import json
import math
import re
import statistics
from collections import defaultdict
from pathlib import Path


METRIC_FIELDS = (
    "throughput",
    "read_p95_ms",
    "write_p95_ms",
    "read_failure_rate",
    "write_failure_rate",
    "read_dropped",
    "write_dropped",
    "projection_p95_ms",
)


def parse_args():
    parser = argparse.ArgumentParser(description="Consolida resultados dos testes de capacidade.")
    parser.add_argument(
        "results_dir",
        nargs="?",
        default=None,
        type=Path,
    )
    return parser.parse_args()


def read_environment(path):
    values = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key] = value
    return values


def find_metric(metrics, base_name, expected_tags):
    for name, value in metrics.items():
        if name == base_name and not expected_tags:
            return value
        if not name.startswith(f"{base_name}{{") or not name.endswith("}"):
            continue
        tag_values = {}
        for entry in name[name.index("{") + 1 : -1].split(","):
            key, tag_value = entry.split(":", 1)
            tag_values[key] = tag_value
        if all(tag_values.get(key) == expected for key, expected in expected_tags.items()):
            return value
    return {}


def metric_number(metric, key, fallback=0.0):
    value = metric.get(key, fallback)
    return float(value) if value is not None else fallback


def duration_seconds(value):
    units = {"h": 3600.0, "m": 60.0, "s": 1.0, "ms": 0.001}
    parts = re.findall(r"([0-9]+(?:\.[0-9]+)?)(ms|h|m|s)", value)
    if not parts:
        raise ValueError(f"unsupported duration: {value}")
    return sum(float(number) * units[unit] for number, unit in parts)


def read_run(campaign_dir, level_dir):
    environment = read_environment(campaign_dir / "campaign.env")
    summary_path = level_dir / "summary.json"
    if not summary_path.exists():
        return None

    summary = json.loads(summary_path.read_text(encoding="utf-8"))
    metrics = summary.get("metrics", {})
    load_level = level_dir.name.removeprefix("rate-")
    measure_read = {"phase": "measure", "endpoint": "read"}
    measure_write = {"phase": "measure", "endpoint": "write"}

    read_requests = find_metric(metrics, "http_reqs", measure_read)
    write_requests = find_metric(metrics, "http_reqs", measure_write)
    read_duration = find_metric(metrics, "http_req_duration", measure_read)
    write_duration = find_metric(metrics, "http_req_duration", measure_write)
    read_failures = find_metric(metrics, "http_req_failed", measure_read)
    write_failures = find_metric(metrics, "http_req_failed", measure_write)
    read_dropped = find_metric(
        metrics, "dropped_iterations", {"scenario": "measured_read"}
    )
    write_dropped = find_metric(
        metrics, "dropped_iterations", {"scenario": "measured_write"}
    )
    projection = find_metric(metrics, "projection_lag_ms", {})
    measured_seconds = duration_seconds(environment["TEST_DURATION"])
    read_count = int(metric_number(read_requests, "count"))
    write_count = int(metric_number(write_requests, "count"))
    read_rate = math.floor(int(load_level) * 0.8)
    write_rate = int(load_level) - read_rate
    expected_read_count = math.floor(read_rate * measured_seconds)
    expected_write_count = math.floor(write_rate * measured_seconds)

    exit_code_path = level_dir / "exit-code"
    exit_code = int(exit_code_path.read_text(encoding="utf-8").strip()) if exit_code_path.exists() else -1
    consistency_ok = not (level_dir / "consistency-failed").exists()

    return {
        "campaign": campaign_dir.name,
        "scenario": environment["SCENARIO"],
        "history_per_account": int(environment["TRANSACTIONS_PER_ACCOUNT"]),
        "resource_profile": environment["RESOURCE_PROFILE"],
        "run_label": environment["RUN_LABEL"],
        "rate": int(load_level),
        "throughput": (read_count + write_count) / measured_seconds,
        "read_requests": read_count,
        "write_requests": write_count,
        "read_p95_ms": metric_number(read_duration, "p(95)"),
        "write_p95_ms": metric_number(write_duration, "p(95)"),
        "read_failure_rate": metric_number(read_failures, "value"),
        "write_failure_rate": metric_number(write_failures, "value"),
        "read_dropped": max(
            int(metric_number(read_dropped, "count")),
            expected_read_count - read_count,
        ),
        "write_dropped": max(
            int(metric_number(write_dropped, "count")),
            expected_write_count - write_count,
        ),
        "projection_p95_ms": metric_number(projection, "p(95)"),
        "exit_code": exit_code,
        "consistency_ok": consistency_ok,
        "passed": exit_code == 0 and consistency_ok,
        "path": str(level_dir),
    }


def read_resources(campaign_dir, level_dir, run):
    path = level_dir / "docker-stats.csv"
    if not path.exists():
        return []

    samples = defaultdict(lambda: {"cpu": [], "memory": []})
    with path.open(encoding="utf-8", newline="") as source:
        for row in csv.DictReader(source):
            try:
                samples[row["name"]]["cpu"].append(float(row["cpu"].rstrip("%")))
                samples[row["name"]]["memory"].append(float(row["mem_percent"].rstrip("%")))
            except (KeyError, ValueError):
                continue

    resources = []
    for name, values in sorted(samples.items()):
        resources.append(
            {
                "campaign": campaign_dir.name,
                "scenario": run["scenario"],
                "history_per_account": run["history_per_account"],
                "resource_profile": run["resource_profile"],
                "run_label": run["run_label"],
                "rate": run["rate"],
                "container": name,
                "samples": len(values["cpu"]),
                "cpu_avg": statistics.fmean(values["cpu"]),
                "cpu_max": max(values["cpu"]),
                "memory_avg_percent": statistics.fmean(values["memory"]),
                "memory_max_percent": max(values["memory"]),
            }
        )
    return resources


def confidence_multiplier(sample_count):
    table = {2: 12.706, 3: 4.303, 4: 3.182, 5: 2.776, 6: 2.571, 7: 2.447, 8: 2.365, 9: 2.306, 10: 2.262}
    return table.get(sample_count, 1.96)


def aggregate_runs(runs):
    groups = defaultdict(list)
    for run in runs:
        key = (
            run["scenario"],
            run["history_per_account"],
            run["resource_profile"],
            run["rate"],
        )
        groups[key].append(run)

    aggregates = []
    for key, group in sorted(groups.items()):
        row = {
            "scenario": key[0],
            "history_per_account": key[1],
            "resource_profile": key[2],
            "rate": key[3],
            "runs": len(group),
            "pass_rate": sum(run["passed"] for run in group) / len(group),
        }
        for field in METRIC_FIELDS:
            values = [float(run[field]) for run in group]
            mean = statistics.fmean(values)
            standard_deviation = statistics.stdev(values) if len(values) > 1 else 0.0
            margin = confidence_multiplier(len(values)) * standard_deviation / math.sqrt(len(values)) if len(values) > 1 else 0.0
            row[f"{field}_mean"] = mean
            row[f"{field}_median"] = statistics.median(values)
            row[f"{field}_stdev"] = standard_deviation
            row[f"{field}_ci95_low"] = mean - margin
            row[f"{field}_ci95_high"] = mean + margin
        aggregates.append(row)
    return aggregates


def write_csv(path, rows):
    if not rows:
        return
    with path.open("w", encoding="utf-8", newline="") as destination:
        writer = csv.DictWriter(destination, fieldnames=list(rows[0].keys()))
        writer.writeheader()
        writer.writerows(rows)


def write_markdown(path, aggregates):
    lines = [
        "# Relatório consolidado de capacidade",
        "",
        "| Cenário | Histórico/conta | Recursos | Taxa alvo | Execuções | Aprovação | Throughput médio | p95 leitura | p95 escrita | p95 projeção |",
        "|---|---:|---|---:|---:|---:|---:|---:|---:|---:|",
    ]
    for row in aggregates:
        lines.append(
            "| {scenario} | {history_per_account} | {resource_profile} | {rate} | {runs} | {pass_rate:.0%} | "
            "{throughput_mean:.2f} | {read_p95_ms_mean:.2f} ms | {write_p95_ms_mean:.2f} ms | "
            "{projection_p95_ms_mean:.2f} ms |".format(**row)
        )

    lines.extend(
        [
            "",
            "Os arquivos CSV ao lado deste relatório contêm média, mediana, desvio padrão e intervalo de confiança de 95% para cada métrica.",
            "",
        ]
    )
    path.write_text("\n".join(lines), encoding="utf-8")


def write_formal_rates(path, runs):
    discovery = [run for run in runs if run["run_label"].startswith("discovery")]
    combinations = sorted(
        {(run["history_per_account"], run["resource_profile"]) for run in discovery}
    )
    lines = ["# Gerado por summarize-capacity.py a partir das campanhas discovery."]

    for history, resource_profile in combinations:
        relevant = [
            run
            for run in discovery
            if run["history_per_account"] == history
            and run["resource_profile"] == resource_profile
        ]
        rates = sorted({run["rate"] for run in relevant})
        selected = None
        highest_shared_pass = None
        for rate in rates:
            relational = [
                run["passed"]
                for run in relevant
                if run["scenario"] == "relational" and run["rate"] == rate
            ]
            polyglot = [
                run["passed"]
                for run in relevant
                if run["scenario"] == "polyglot" and run["rate"] == rate
            ]
            if not relational or not polyglot:
                continue
            relational_passed = all(relational)
            polyglot_passed = all(polyglot)
            if relational_passed and polyglot_passed:
                highest_shared_pass = rate
            if selected is None and not relational_passed and polyglot_passed:
                selected = rate

        if selected is None:
            selected = highest_shared_pass
        if selected is None:
            continue

        variable = f"FORMAL_RATE_{history}_{resource_profile.upper()}"
        lines.append(f"{variable}={selected}")

    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def main():
    args = parse_args()
    if args.results_dir is None:
        results_base = Path(__file__).resolve().parent / "results-capacity"
        latest_study_file = results_base / ".latest-study"
        if not latest_study_file.exists():
            raise SystemExit("no study selected: run discovery or provide a study directory")
        study_id = latest_study_file.read_text(encoding="utf-8").strip()
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", study_id):
            raise SystemExit(f"invalid study ID in {latest_study_file}")
        results_dir = (results_base / study_id).resolve()
    else:
        results_dir = args.results_dir.resolve()
    if not results_dir.is_dir():
        raise SystemExit(f"study directory does not exist: {results_dir}")

    runs = []
    resources = []
    raw_results_dir = results_dir / "raw"
    campaign_root = raw_results_dir if raw_results_dir.is_dir() else results_dir
    for campaign_dir in sorted(campaign_root.iterdir()):
        if not campaign_dir.is_dir() or not (campaign_dir / "campaign.env").exists():
            continue
        for level_dir in sorted(campaign_dir.glob("rate-*")):
            run = read_run(campaign_dir, level_dir)
            if run is None:
                continue
            runs.append(run)
            resources.extend(read_resources(campaign_dir, level_dir, run))

    aggregates = aggregate_runs(runs)
    write_csv(results_dir / "capacity-runs.csv", runs)
    write_csv(results_dir / "capacity-aggregate.csv", aggregates)
    write_csv(results_dir / "capacity-resources.csv", resources)
    write_markdown(results_dir / "CAPACITY-REPORT.md", aggregates)
    write_formal_rates(results_dir / "formal-rates.env", runs)
    print(f"Consolidated {len(runs)} runs into {results_dir}")


if __name__ == "__main__":
    main()
