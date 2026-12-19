"""Run on the Controller host. Compare clocks and sample timing without changing services."""

import argparse
import datetime
import json
import re
import subprocess
import sys
import time
import urllib.parse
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


def watch(read_node, seconds):
    """每 200 ms 取一次节点详情，只打印状态变化，不打印进程和用户信息。"""
    start = time.monotonic()
    previous = None
    polls = unknown = offline = no_gpu = 0
    while True:
        node = read_node()
        elapsed = time.monotonic() - start
        loads = tuple(gpu.get("load") or "unknown" for gpu in node["gpus"])
        status = (node["status"], node.get("agent_version"), node.get("freshness_source"),
                  node.get("sample_status"), node.get("processes_status"), loads)
        if previous != status:
            print(f"{elapsed:.1f}s", *status, flush=True)
            previous = status
        polls += 1
        offline += node["status"] != "online"
        unknown += "unknown" in loads
        no_gpu += not loads
        if elapsed >= seconds:
            break
        time.sleep(min(0.2, seconds - elapsed))
    print(f"观察 {elapsed:.1f} 秒，共 {polls} 次，GPU 未知 {unknown} 次，"
          f"节点非在线 {offline} 次，无 GPU {no_gpu} 次")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("node_id", help="面板详情页的节点 ID")
    parser.add_argument("--ssh", help="可选，已验证主机密钥的 Agent SSH 目标")
    parser.add_argument("--url", default="http://127.0.0.1:8080", help="本机 Controller 地址")
    parser.add_argument("--watch", type=int, metavar="秒", help="连续观察 GPU 状态并统计未知次数")
    args = parser.parse_args()
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    url = args.url.rstrip("/") + "/api/v1/nodes/" + urllib.parse.quote(args.node_id, safe="")

    def read_node():
        with client.open(url, timeout=5) as response:
            return json.load(response)

    if args.watch is not None:
        if args.watch <= 0:
            parser.error("观察时长必须大于零")
        watch(read_node, args.watch)
    else:
        for i in range(5):
            if i:
                time.sleep(1)
            node = read_node()
            print(node["status"], node.get("sampled_at"), "相对采样时刻的秒差", sample_gaps(node),
                  "采集耗时(ms)", node.get("collection_ms"), "时效判定", node.get("freshness_source"),
                  "指标", node.get("sample_status"), "进程快照", node.get("processes_status"))
    if args.ssh:
        compare_clocks(args.ssh)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        sys.exit(getattr(exc, "stderr", None) or str(exc))
