"""Run on the Controller host. Compare clocks and sample timing without changing services."""

import argparse
import datetime
import json
import re
import subprocess
import sys
import time
import urllib.request


def timestamp(value):
    # Go RFC3339Nano 的小数位数可变，兼容 Python 3.8～3.10 的 fromisoformat。
    value = re.sub(r"\.(\d+)", lambda m: "." + m[1][:6].ljust(6, "0"), value)
    return datetime.datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp()


def sample_gaps(node):
    sampled = node.get("sampled_at")
    if not sampled:
        return {}
    return {
        key: round(timestamp(node[key]) - timestamp(sampled), 3)
        for key in ("sample_received_at", "last_seen_at")
        if node.get(key)
    }


def ssh(host, command):
    # 目标必须由操作者显式给出，绝不将 API 上报的主机名拼进远端命令。
    return subprocess.run(
        ["ssh", "-T", "-oBatchMode=yes", "-oForwardAgent=no", "-oClearAllForwardings=yes",
         "-oStrictHostKeyChecking=yes", "-oConnectTimeout=5", "--", host, command],
        check=True, timeout=15, capture_output=True, text=True,
    ).stdout.strip()


def compare_clocks(host):
    # 远端读取时间发生在本地发送与接收之间，取耗时最短的一次以缩小偏差区间。
    measurements = []
    for _ in range(3):
        start = time.time()
        remote = float(ssh(host, "date +%s.%N"))
        end = time.time()
        measurements.append((end - start, remote - (start + end) / 2))
    elapsed, offset = min(measurements)
    print(f"Agent 时钟减 Controller 时钟约 {offset:+.3f} s，误差上界 ±{elapsed/2:.3f} s")
    check = "timedatectl show -p NTP -p NTPSynchronized"
    print("Controller", subprocess.run(
        check.split(), capture_output=True, text=True, timeout=5, check=True
    ).stdout.strip())
    print("Agent", ssh(host, check))
    output = ssh(host, "if command -v nvidia-smi >/dev/null; then "
                 "date +%s.%N; timeout 5 nvidia-smi -q -x >/dev/null && date +%s.%N; fi")
    if output:
        start, end = map(float, output.splitlines())
        print(f"nvidia-smi -q -x 耗时 {end-start:.3f} s")
    else:
        print("未找到 nvidia-smi")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("node_id", help="面板详情页的节点 ID")
    parser.add_argument("--ssh", help="可选，已验证主机密钥的 Agent SSH 目标")
    parser.add_argument("--url", default="http://127.0.0.1:8080", help="本机 Controller 地址")
    args = parser.parse_args()
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    for i in range(5):
        if i:
            time.sleep(1)
        with client.open(args.url.rstrip("/") + "/api/v1/nodes", timeout=5) as response:
            nodes = json.load(response)["nodes"]
        node = next((n for n in nodes if n["node_id"] == args.node_id), None)
        if node is None:
            parser.error("Controller 尚未登记该节点")
        print(node["status"], node.get("sampled_at"), "相对采样时刻的秒差", sample_gaps(node),
              "采集耗时(ms)", node.get("collection_ms"))
    if args.ssh:
        compare_clocks(args.ssh)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        sys.exit(getattr(exc, "stderr", None) or str(exc))
