"""用构建出的 Linux 二进制检查日志写入故障，测试不会写满宿主机磁盘。"""

from contextlib import ExitStack
import errno
import json
import os
from pathlib import Path
import socket
from subprocess import Popen, TimeoutExpired
import time
import unittest
from urllib.error import HTTPError, URLError
from urllib.request import build_opener, ProxyHandler

BIN = Path(__file__).resolve().parents[2] / "bin"
HTTP = build_opener(ProxyHandler({}))


def stop(proc):
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=4)
        except TimeoutExpired:
            proc.kill()
            proc.wait()
            raise


class DiskFullTest(unittest.TestCase):
    def start(self, output, mounts=None, *, nvidia_smi="/bin/false"):
        with socket.socket() as grpc, socket.socket() as http:
            grpc.bind(("127.0.0.1", 0))
            http.bind(("127.0.0.1", 0))
            addr = f"127.0.0.1:{grpc.getsockname()[1]}"
            http_addr = f"127.0.0.1:{http.getsockname()[1]}"
            self.url = "http://" + http_addr
        self.procs = []
        for role, args in (
            ("controller", [f"-listen={addr}", f"-http-listen={http_addr}"]),
            ("agent", [f"-controller={addr}", "-node-id=check", "-interval=50ms",
                       f"-nvidia-smi={nvidia_smi}"]),
        ):
            cmd = [BIN / f"labherd-{role}", "-log-level=debug", *args]
            if mounts and role == "agent":
                # 在隔离命名空间中仅替换这个 PID 的挂载表。statfs 仍查实际的限容盘。
                cmd = ["bash", "-ec", 'mount --bind "$1" "/proc/$$/mounts"; shift; exec "$@"',
                       "test-agent", mounts, *cmd]
            proc = Popen(cmd,
                         stderr=output, env=dict(os.environ, LABHERD_WEB_DIR=""))
            self.addCleanup(stop, proc)
            self.procs.append(proc)
            if role == "controller":
                self.wait_for("/")

    def wait_for(self, path, previous=None, volume=None, full=False):
        deadline = time.monotonic() + 6
        while time.monotonic() < deadline:
            for proc in self.procs:
                self.assertIsNone(proc.poll(), f"{proc.args[0]} exited with {proc.returncode}")
            try:
                with HTTP.open(self.url + path, timeout=1) as response:
                    if path == "/":
                        self.assertTrue(response.read())
                        return
                    node = json.load(response)
                    if volume is not None:
                        disks = node["host"]["disks"] or []
                        if not any(d["mount_point"] == str(volume) and (d["available_bytes"] == 0) == full
                                   for d in disks):
                            time.sleep(0.05)
                            continue
                    if node["status"] == "online" and node["sampled_at"] and node["sampled_at"] != previous:
                        return node["sampled_at"]
            except HTTPError as err:
                err.close()
                if err.code != 404:
                    raise
            except (URLError, TimeoutError):
                pass  # 等待端口监听
            time.sleep(0.05)
        self.fail(f"{path} did not become ready or stopped updating")

    def check_monitoring(self):
        path = "/api/v1/nodes/check"
        sample = self.wait_for(path)
        self.wait_for(path, sample)
        self.wait_for("/")
        for proc in reversed(self.procs):
            stop(proc)
            self.assertEqual(proc.returncode, 0)

    def test_no_space(self):
        with open("/dev/full", "wb", buffering=0) as full:
            with self.assertRaises(OSError) as err:
                full.write(b"probe")
            self.assertEqual(err.exception.errno, errno.ENOSPC)
            self.start(full)
            self.check_monitoring()

    def test_log_pipe_stalls_then_closes(self):
        with ExitStack() as stack:
            read, write = os.pipe()
            reader = stack.enter_context(os.fdopen(read, "rb"))
            writer = stack.enter_context(os.fdopen(write, "wb"))
            os.set_blocking(write, False)
            with self.assertRaises(BlockingIOError):
                while True:
                    os.write(write, b"x" * 4096)
            os.set_blocking(write, True)
            self.start(writer)
            self.wait_for("/api/v1/nodes/check")
            reader.close()
            self.check_monitoring()


if __name__ == "__main__":
    unittest.main()
