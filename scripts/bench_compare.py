#!/usr/bin/env python3
"""Compare GoSpider v1 (original binary) with GoSpider 2026 on a local fixture.

Measures wall time, CPU time, peak RSS and requests/sec using wait4(2) rusage
for each child process. Everything runs against scripts/benchserver on
127.0.0.1 via lvh.me (which resolves to loopback so original GoSpider can
derive an eTLD+1).

Usage:
    python3 scripts/bench_compare.py --original /path/to/gospider-v1 \
        --new /path/to/gospider-2026 [--repeats 5] [--pages 500]

Example:
    go build -o /tmp/gospider ./cmd/gospider
    go build -o /tmp/gospider-original github.com/jaeles-project/gospider@v1.1.6
    python3 scripts/bench_compare.py --original /tmp/gospider-original --new /tmp/gospider
"""
import argparse
import json
import os
import statistics
import subprocess
import sys
import time
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def http_get(url, timeout=3.0):
    with urllib.request.urlopen(url, timeout=timeout) as resp:
        return resp.read()


def wait_server(base_url, deadline=15.0):
    end = time.time() + deadline
    last_err = None
    while time.time() < end:
        try:
            http_get(base_url + "/__stats", timeout=1.0)
            return
        except Exception as exc:  # noqa: BLE001
            last_err = exc
            time.sleep(0.05)
    raise RuntimeError(f"benchserver did not start: {last_err}")


def run_measured(cmd):
    """Spawn cmd with stdout/stderr to /dev/null and measure it via wait4."""
    devnull = os.open(os.devnull, os.O_WRONLY)
    try:
        start = time.perf_counter()
        pid = os.posix_spawn(
            cmd[0],
            cmd,
            os.environ,
            file_actions=[
                (os.POSIX_SPAWN_DUP2, devnull, 1),
                (os.POSIX_SPAWN_DUP2, devnull, 2),
            ],
        )
        _, status, ru = os.wait4(pid, 0)
        elapsed = time.perf_counter() - start
    finally:
        os.close(devnull)
    code = os.waitstatus_to_exitcode(status)
    return {
        "exit": code,
        "wall": elapsed,
        "cpu": ru.ru_utime + ru.ru_stime,
        "rss_kb": ru.ru_maxrss,
    }


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--original", help="path to original GoSpider v1 binary")
    ap.add_argument("--new", required=True, help="path to modernized gospider binary")
    ap.add_argument("--repeats", type=int, default=5)
    ap.add_argument("--pages", type=int, default=500)
    ap.add_argument("--endpoints", type=int, default=20)
    ap.add_argument("--port", type=int, default=18090)
    ap.add_argument("--json-out", help="optional path to write raw JSON results")
    ap.add_argument("--server-bin", help="path to prebuilt benchserver binary")
    ap.add_argument("--max-seconds", type=float, default=120.0, help="timeout per run")
    args = ap.parse_args()

    if args.port < 1024:
        ap.error("--port must be >= 1024")
    host = f"lvh.me:{args.port}"
    base_url = f"http://127.0.0.1:{args.port}"

    server_bin = args.server_bin
    if not server_bin:
        server_bin = "/tmp/opencode/benchserver"
        subprocess.run(
            ["go", "build", "-o", server_bin, "./scripts/benchserver"],
            cwd=ROOT, check=True,
        )

    server = subprocess.Popen(
        [server_bin, "-addr", f"127.0.0.1:{args.port}", "-pages", str(args.pages), "-endpoints", str(args.endpoints)],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    try:
        wait_server(base_url)
        implementations = [("new", args.new)]
        if args.original:
            implementations.insert(0, ("original", args.original))

        # Scenarios chosen so both implementations perform the same requests:
        # - static_cN: HTML index + N-1 pages at depth 2 (v1 depth 2 == 2026 depth 2:
        #   seed depth 1, direct links depth 2).
        # - js_discovery: SPA page + app.js + API endpoints extracted from JS at -d 1.
        scenarios = []
        for c in (1, 5, 20):
            scenarios.append({
                "id": f"static_c{c}",
                "expected_requests": args.pages + 1,
                "cmds": {
                    "original": lambda c=c: [
                        args.original, "-s", f"http://{host}/", "-B", "-q", "-d", "2",
                        "-c", str(c), "-m", "30",
                    ],
                    "new": lambda c=c: [
                        args.new, "-s", f"http://{host}/", "-B", "-q", "-d", "2",
                        "-c", str(c), "-m", "30",
                    ],
                },
            })
        scenarios.append({
            "id": "js_discovery_c10",
            "expected_requests": 2 + args.endpoints,
            "cmds": {
                "original": lambda: [
                    args.original, "-s", f"http://{host}/spa/", "--robots=false", "--js",
                    "-q", "-d", "1", "-c", "10", "-m", "30",
                ],
                "new": lambda: [
                    args.new, "-s", f"http://{host}/spa/", "--robots=false",
                    "-q", "-d", "1", "-c", "10", "-m", "30",
                ],
            },
        })

        raw = {}
        header = (
            f"| Scenario | Impl | Requests | Wall (s) | Req/s | CPU (s) | CPU util | Peak RSS (MiB) |"
        )
        sep = "|---|---|---:|---:|---:|---:|---:|---:|"
        table = [header, sep]
        print(f"Fixture: pages={args.pages} endpoints={args.endpoints} repeats={args.repeats}")
        print(f"Server: {base_url} via {host}")
        print()
        for sc in scenarios:
            sid = sc["id"]
            raw[sid] = {}
            for impl, _ in implementations:
                cmd = sc["cmds"][impl]()
                runs = []
                for rep in range(args.repeats):
                    http_get(base_url + "/__reset")
                    res = run_measured(cmd)
                    stats = json.loads(http_get(base_url + "/__stats"))
                    res["requests"] = stats["requests"]
                    res["rep"] = rep
                    if res["exit"] != 0:
                        print(f"ERROR: {sid}/{impl} exited {res['exit']}", file=sys.stderr)
                        sys.exit(1)
                    runs.append(res)
                walls = [r["wall"] for r in runs]
                reqs = [r["requests"] for r in runs]
                cpus = [r["cpu"] for r in runs]
                rss = [r["rss_kb"] for r in runs]
                med_wall = statistics.median(walls)
                med_req = statistics.median(reqs)
                med_cpu = statistics.median(cpus)
                med_rss = statistics.median(rss)
                summary = {
                    "requests": reqs,
                    "wall": walls,
                    "cpu": cpus,
                    "rss_kb": rss,
                    "wall_median": med_wall,
                    "requests_median": med_req,
                    "cpu_median": med_cpu,
                    "rss_median_kb": med_rss,
                    "rps_median": (med_req / med_wall) if med_wall > 0 else 0.0,
                    "cpu_util": (med_cpu / med_wall) if med_wall > 0 else 0.0,
                }
                raw[sid][impl] = summary
                if med_req != sc["expected_requests"]:
                    print(
                        f"WARNING: {sid}/{impl} made {med_req} requests, expected {sc['expected_requests']}",
                        file=sys.stderr,
                    )
                table.append(
                    f"| {sid} | {impl} | {int(med_req)} | {med_wall:.3f} | {summary['rps_median']:.1f} | "
                    f"{med_cpu:.3f} | {summary['cpu_util']*100:.0f}% | {med_rss/1024:.1f} |"
                )
                print(
                    f"{sid:18s} {impl:8s} requests={int(med_req):4d} wall={med_wall:.3f}s "
                    f"rps={summary['rps_median']:.1f} cpu={med_cpu:.3f}s rss={med_rss/1024:.1f}MiB",
                    flush=True,
                )
        print()
        print("\n".join(table))
        if args.json_out:
            with open(args.json_out, "w", encoding="utf-8") as fh:
                json.dump(raw, fh, indent=2)
            print(f"\nRaw results written to {args.json_out}")
    finally:
        server.terminate()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()


if __name__ == "__main__":
    main()
