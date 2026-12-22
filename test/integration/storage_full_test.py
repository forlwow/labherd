"""仅在私有挂载命名空间的限容 tmpfs 上演练写满、恢复与 inode 耗尽。"""

import errno
import io
import hashlib
import json
import types
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

from cli_probe_test import probe
import disk_full_test


def fill_volume(path):
    with path.open("xb", buffering=0) as out:
        # 即使挂载异常，写入量也不超过 260 KiB。
        for _ in range(65):
            out.write(bytes(4096))


class FullVolumeTest(unittest.TestCase):
    def exercise(self, mount):
        root = dict(path=str(mount / "work"), mount=str(mount), reserve_bytes=0)
        filler = mount / "filler"

        def fill():
            with self.assertRaises(OSError) as error:
                fill_volume(filler)
            self.assertEqual(error.exception.errno, errno.ENOSPC)

        def verify(code=None):
            result = probe.inspect_storage(root, 1, True)
            self.assertEqual(result["status"], "fail" if code else "pass", result)
            self.assertEqual(result.get("code"), code, result)
            self.assertFalse((mount / "work").exists())

        original = probe.write_test

        def concurrent_write(fd):
            fill()
            original(fd)

        verify()
        fill()
        verify("no_space")
        filler.unlink()
        with mock.patch.object(probe, "write_test", concurrent_write):
            verify("no_space")
        filler.unlink()
        verify()
        with self.assertRaises(OSError) as error:
            for index in range(16):
                (mount / str(index)).touch()
        self.assertEqual(error.exception.errno, errno.ENOSPC)
        verify("no_inodes")
        for index in range(16):
            (mount / str(index)).unlink(missing_ok=True)
        verify()
        self.assertEqual(list(mount.iterdir()), [])

    def replicas(self, mount):
        # Execute exactly the same concatenated receiver that runs over SSH.
        folder = Path(__file__).resolve().parents[2] / "internal/cli"
        receiver = {}
        for file in ("probe.py", "snapshot.py", "replica.py"):
            exec(compile((folder / file).read_text(encoding="utf8"), file, "exec"), receiver)
        # A directory component could itself be a link to an ancestor.
        self.assertEqual(receiver["link_target"]("../lib/libfoo.so", 1), "../lib/libfoo.so")
        for link in ("/outside", "../outside", "sub/link/../../outside"):
            with self.assertRaises(ValueError):
                receiver["link_target"](link, 0)
        req = {"owner": "11111111-1111-1111-1111-111111111111", "job": "22222222-2222-2222-2222-222222222222",
               "root": dict(path=str(mount / "dest"), mount=str(mount), reserve_bytes=0),
               "asset": dict(kind="dataset", asset_id="test", name="files", source="/data"),
               "from": {"bytes": 8192}, "node": "test"}
        payload = b'["file","data",8192,false]\n' + bytes(8192)
        trailer = json.dumps([hashlib.sha256(payload).hexdigest()]).encode() + b"\n"
        parent = Path(receiver["storage_path"](req))

        def receive(data):
            with mock.patch.object(sys, "stdin", types.SimpleNamespace(buffer=io.BytesIO(data))):
                receiver["receive_copy"](req)

        with self.assertRaises(ValueError):
            receive(payload[:-50])  # Interrupted stream
        with self.assertRaises(ValueError):
            receive(payload + b'["bad"]\n')
        self.assertEqual(list(parent.iterdir()), [])
        filler = mount / "filler"
        check = receiver["space_check"]

        def exhaust(*args):
            check(*args)
            with self.assertRaises(OSError):
                fill_volume(filler)
        with mock.patch.dict(receiver, space_check=exhaust):
            with self.assertRaises(OSError) as error:
                receive(payload + trailer)
            self.assertEqual(error.exception.errno, errno.ENOSPC)
        self.assertEqual(list(parent.iterdir()), [])
        filler.unlink()
        receive(payload + trailer)
        self.assertEqual((parent / req["job"] / "data").stat().st_size, 8192)
        with receiver["folder"](req) as fd:
            loc, _ = receiver["observe_copy"](req, fd, req["job"])
        with self.assertRaises(OSError):
            fill_volume(filler)
        # Cleaning an existing copy needs no spare capacity reservation.
        receiver["send_or_clean"](dict(req, op="clean", **{"from": loc}))
        self.assertEqual(list(parent.iterdir()), [])

    def monitor(self, mount):
        mounts = mount / "mounts"
        point = str(mount).replace(" ", r"\040")
        mounts.write_text(f"/dev/test {point} ext4 rw 0 0\n")
        test = disk_full_test.DiskFullTest()
        path = "/api/v1/nodes/check"
        filler = mount / "filler"
        log = mount / "services.log"
        with log.open("wb", buffering=0) as output:
            try:
                test.start(output, mounts)
                sample = test.wait_for(path, volume=mount)
                for _ in range(2):
                    with self.assertRaises(OSError) as error:
                        fill_volume(filler)
                    self.assertEqual(error.exception.errno, errno.ENOSPC)
                    for _ in range(25):
                        sample = test.wait_for(path, sample, mount, full=True)
                    test.wait_for("/")
                    size = log.stat().st_size
                    filler.unlink()
                    for _ in range(6):
                        sample = test.wait_for(path, sample, mount)
                    self.assertGreater(log.stat().st_size, size)
                test.check_monitoring()
            finally:
                test.doCleanups()

    def test_isolated_volume(self):
        isolate = ["unshare", "--user", "--map-root-user", "--mount", "--propagation", "private"]
        if subprocess.run(isolate + ["true"], check=False).returncode:
            self.skipTest("系统限制用户命名空间，未运行 tmpfs 演练")
        subprocess.run(isolate + [sys.executable, "-B", "-Werror", __file__, "--volume"],
                       check=True, timeout=40)


if __name__ == "__main__":
    if sys.argv[1:2] == ["--volume"]:
        with tempfile.TemporaryDirectory() as tmp:
            volume = Path(tmp)
            subprocess.run(["mount", "-t", "tmpfs", "-o", "size=256k,nr_inodes=16,mode=0700",
                            "labherd-test", volume], check=True)
            try:
                FullVolumeTest().exercise(volume)
                FullVolumeTest().monitor(volume)
                FullVolumeTest().replicas(volume)
            finally:
                subprocess.run(["umount", volume], check=True)
    else:
        unittest.main(verbosity=2)
