"""仅在私有挂载命名空间的限容 tmpfs 上演练写满、恢复与 inode 耗尽。"""

import errno
import io
import hashlib
import json
import os
import resource
import signal
import threading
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


def replica_receiver():
    # Execute exactly the same concatenated receiver that runs over SSH.
    folder = Path(__file__).resolve().parents[2] / "internal/cli"
    receiver = {}
    for file in ("probe.py", "snapshot.py", "replica.py"):
        exec(compile((folder / file).read_text(encoding="utf8"), file, "exec"), receiver)
    return receiver


class TransferProgressTest(unittest.TestCase):
    def test_rsync_exit_decides_completion(self):
        sender = replica_receiver()
        source = Path(__file__).resolve().parents[2] / "internal/cli/sender.py"
        exec(compile(source.read_text(encoding="utf8"), "sender.py", "exec"), sender)
        sender["receive"] = mock.Mock()
        for lines, status, expected in [
            ([], 0, [0, 4096]),
            (["LH-FILE cf..T...... 4000 0", "LH-FILE <f+++++++++ 7 50"], 0, [0, 7, 4096]),
            (["LH-FILE >f+++++++++ 1024 55", " 1024 25.0%"], 0, [0, 1024, 4096]),
            ([" 1,024 25%", " 4096 100%"], 0, [0, 1024, 4096]),
            ([" 1024 25%", " 4096 100%"], 23, [0, 1024]),
        ]:
            with self.subTest(status=status, lines=lines), mock.patch.object(subprocess, "Popen") as popen:
                child = popen.return_value.__enter__.return_value
                child.stdout, child.returncode = lines, status
                child.wait.return_value = status
                sender["progress"] = report = mock.Mock()
                if status:
                    with self.assertRaises(subprocess.CalledProcessError):
                        sender["send_files"]("", {}, "/stage", "", 4096)
                else:
                    sender["send_files"]("", {}, "/stage", "", 4096)
                self.assertEqual(report.call_args_list, [mock.call("transfer", n, 4096) for n in expected])


class ReplicaConsistencyTest(unittest.TestCase):
    def setUp(self):
        self.receiver = replica_receiver()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        fd = os.open(self.base, os.O_DIRECTORY | os.O_RDONLY)
        try:
            mount = probe.mount_path(fd)
        finally:
            os.close(fd)
        self.key = "22222222-2222-2222-2222-222222222222"
        self.asset = dict(asset_id="11111111-1111-1111-1111-111111111111", name="demo",
                          source=str(self.base / "data"), kind="dataset")
        self.req = dict(owner=self.asset["asset_id"], node="test", op="clean", asset=self.asset,
                        root=dict(path=str(self.base / "data"), mount=mount))

    def replica_stream(self):
        # Frame a nested tree with the actual sender, including empty files and links.
        source = self.base / "origin"
        source.mkdir()
        (source / "lib").mkdir()
        for i in range(13):
            (source / "lib" / str(i)).write_bytes(bytes(i))
        (source / "lib" / "3").chmod(0o700)
        (source / "python").symlink_to("lib/3")
        body = io.BytesIO()
        fd = os.open(self.base, os.O_DIRECTORY | os.O_RDONLY)
        try:
            tree = self.receiver["Tree"](body).walk(fd, "origin")
        finally:
            os.close(fd)
        self.req.update(job=self.key, op="receive")
        self.req["root"]["reserve_bytes"] = 0
        self.req["from"] = dict(bytes=tree.size, files=tree.files)
        return body.getvalue() + json.dumps([tree.content.hexdigest()]).encode() + b"\n"

    def receive(self, data, **options):
        with mock.patch.object(sys, "stdin", types.SimpleNamespace(buffer=io.BytesIO(data))), \
                mock.patch.dict(self.receiver, progress=mock.Mock(), **options):
            return self.receiver["receive_copy"](self.req)

    def test_sync_before_verification_and_publication(self):
        data = self.replica_stream()
        parent = Path(self.receiver["storage_path"](self.req))
        synced = []
        fsync, walk = os.fsync, self.receiver["Tree"].walk

        def sync(fd):
            fsync(fd)
            synced.append(os.fstat(fd).st_ino)

        def verify(tree, fd, name, depth=0):
            if depth == 0:
                stage = next(parent.glob(".incoming-*")) / "data"
                nodes = [stage, stage / "lib", *(stage / "lib").iterdir()]
                self.assertCountEqual(synced, [p.stat().st_ino for p in nodes])
                self.assertFalse((parent / self.key).exists())
            return walk(tree, fd, name, depth)

        with mock.patch.object(os, "fsync", sync), mock.patch.object(self.receiver["Tree"], "walk", verify):
            reply = self.receive(data, SYNC_BATCH_FILES=4)
        self.assertEqual(reply["verified"], self.key)
        self.assertGreaterEqual(reply["receive_seconds"], 0)
        self.assertGreaterEqual(reply["verify_seconds"], 0)
        result = parent / self.key / "data"
        self.assertTrue((result / "python").is_symlink())
        self.assertTrue(os.access(result / "python", os.X_OK))
        self.assertEqual((result / "python").read_bytes(), bytes(3))

    def test_failed_sync_keeps_previous_copy_and_allows_retry(self):
        data = self.replica_stream()
        parent = Path(self.receiver["storage_path"](self.req))
        parent.mkdir(mode=0o700, parents=True)
        keep = parent / "existing"
        keep.write_bytes(b"unchanged")
        fsync = os.fsync
        before = len(os.listdir("/proc/self/fd"))
        for code, entry in ((errno.ENOSPC, "0"), (errno.EDQUOT, "9"), (errno.EIO, "data")):
            def fail(fd):
                if Path(os.readlink(f"/proc/self/fd/{fd}")).name == entry:
                    raise OSError(code, "writeback")
                fsync(fd)

            with self.subTest(code=code), mock.patch.object(os, "fsync", fail), \
                    self.assertRaises(OSError) as error:
                self.receive(data, SYNC_BATCH_FILES=4)
            self.assertEqual(error.exception.errno, code)
            self.assertEqual(list(parent.iterdir()), [keep])
            self.assertEqual(len(os.listdir("/proc/self/fd")), before)
        body = data.rsplit(b"\n", 2)[0] + b"\n"
        for bad in (body[:-20], body + b'["wrong"]\n'):
            with self.assertRaises(ValueError):
                self.receive(bad, SYNC_BATCH_FILES=4)
            self.assertEqual(list(parent.iterdir()), [keep])
        self.assertEqual(self.receive(data)["verified"], self.key)
        self.assertEqual(keep.read_bytes(), b"unchanged")

    def test_sync_bounds_and_interrupt(self):
        # Block the first flush until the caller has closed its original handle.
        # Cleanup must join the worker before releasing its duplicated handle.
        start, release, done = threading.Event(), threading.Event(), threading.Event()
        fsync = os.fsync

        def slow(fd):
            start.set()
            if release.wait(5):
                fsync(fd)
                done.set()

        for opts in (dict(SYNC_BATCH_FILES=1), dict(SYNC_BATCH_BYTES=1)):
            start.clear()
            release.clear()
            done.clear()
            with self.subTest(opts=opts), mock.patch.dict(self.receiver, **opts), \
                    mock.patch.object(os, "fsync", slow), self.assertRaises(InterruptedError):
                with self.receiver["replica_sync"]() as sync:
                    with (self.base / "tmp").open("wb") as f:
                        f.write(b"x")
                        f.flush()
                        sync(f.fileno(), 1)
                    self.assertTrue(start.wait(5))
                    release.set()
                    raise InterruptedError()
            self.assertTrue(done.is_set())

    def test_snapshot_writeback_and_low_descriptor_limit(self):
        root = self.base / "snapshot"
        root.mkdir()
        for i in range(37):
            (root / str(i)).write_bytes(bytes(i))
        fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY)
        self.addCleanup(os.close, fd)
        duplicate, close = os.dup, os.close
        retained, counts = set(), []

        def track(handle):
            saved = duplicate(handle)
            retained.add(saved)
            counts.append(len(retained))
            return saved

        def discard(handle):
            retained.discard(handle)
            close(handle)

        manifest = self.receiver["manifest"]
        with mock.patch.object(resource, "getrlimit", return_value=(32, 1024)), \
                mock.patch.object(os, "dup", track), mock.patch.object(os, "close", discard), \
                mock.patch.object(os, "fsync", wraps=os.fsync) as sync:
            plain = manifest(fd)
            sync.assert_not_called()
            self.assertEqual(manifest(fd, flush=True), plain)
        self.assertEqual(sync.call_count, 37)
        self.assertLessEqual(max(counts), 8)
        self.assertFalse(retained)
        with mock.patch.object(os, "fsync", side_effect=OSError(errno.EIO, "writeback")), \
                self.assertRaises(OSError):
            manifest(fd, flush=True)

    def test_changed_source_sends_no_bytes(self):
        source = Path(self.asset["source"])
        source.write_bytes(b"old")
        self.req["from"], _ = self.receiver["original"](self.req, self.asset)
        source.write_bytes(b"not confirmed")
        output = io.BytesIO()
        with mock.patch.object(sys, "stdout", types.SimpleNamespace(buffer=output)), \
                self.assertRaisesRegex(ValueError, "来源已变化"):
            self.receiver["send_or_clean"](dict(self.req, op="send"))
        self.assertEqual(output.getvalue(), b"")

    def test_cancel_partial_copy(self):
        self.req["job"] = self.key
        self.req["root"]["reserve_bytes"] = 0
        self.req["from"] = {"bytes": 4}
        parent = Path(self.receiver["storage_path"](self.req))
        for sig in (signal.SIGTERM, signal.SIGHUP):
            def interrupt(stage, *args):
                with os.fdopen(os.open("data", os.O_CREAT | os.O_WRONLY, 0o600, dir_fd=stage), "wb") as out:
                    out.write(b"part")
                signal.raise_signal(sig)

            before = signal.getsignal(sig)
            stream = io.BytesIO(b'["file","data",4,false]\n')
            with mock.patch.object(sys, "stdin", types.SimpleNamespace(buffer=stream)), \
                    mock.patch.dict(self.receiver, unpack=interrupt), self.assertRaises(InterruptedError):
                self.receiver["receive_copy"](self.req)
            self.assertEqual(signal.getsignal(sig), before)
            self.assertEqual(list(parent.iterdir()), [])

    def test_quarantine_rechecks_before_removal(self):
        with self.receiver["folder"](self.req, create=True) as fd:
            path = Path(self.receiver["storage_path"](self.req)) / self.key
            path.mkdir(mode=0o700)
            (path / "asset.json").write_bytes(self.receiver["canonical"](self.asset) + b"\n")
            (path / "data").write_bytes(b"checked")
            self.req["from"], _ = self.receiver["observe_copy"](self.req, fd, self.key)
        rename = os.rename

        def replace_before_rename(name, trash, **kwargs):
            rename(path, self.base / "saved")
            path.mkdir(mode=0o700)
            (path / "keep").write_bytes(b"unconfirmed")
            rename(name, trash, **kwargs)

        with mock.patch.object(os, "rename", replace_before_rename), self.assertRaisesRegex(ValueError, "隔离"):
            self.receiver["send_or_clean"](self.req)
        self.assertEqual((self.base / "saved/data").read_bytes(), b"checked")
        self.assertEqual(next(path.parent.glob(".removing-*/keep")).read_bytes(), b"unconfirmed")

    def test_failed_snapshot_rename_keeps_baseline(self):
        self.asset["kind"] = "code"
        with self.receiver["folder"](self.req, self.asset["asset_id"], create=True) as fd:
            parent = Path(self.receiver["storage_path"](self.req, self.asset["asset_id"]))
            (parent / self.key).mkdir(mode=0o700)
            (parent / "current").write_text(self.key)
            self.req["from"], _ = self.receiver["observe_copy"](self.req, fd, self.key, self.asset)
        with mock.patch.object(os, "rename", side_effect=OSError(errno.ENOSPC, "full")), self.assertRaises(OSError):
            self.receiver["send_or_clean"](self.req)
        self.assertEqual((parent / "current").read_text(), self.key)
        self.assertTrue((parent / self.key).is_dir())
        self.receiver["send_or_clean"](self.req)
        self.assertEqual(list(parent.iterdir()), [])



class ExperimentResultsTest(unittest.TestCase):
    def setUp(self):
        self.host = replica_receiver()
        folder = Path(__file__).resolve().parents[2] / "internal/cli"
        for name in ("run_host.py", "result_host.py", "result_host_pull.py"):
            exec(compile((folder / name).read_text(), name, "exec"), self.host)
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.fd = os.open(self.base, os.O_DIRECTORY | os.O_RDONLY)
        self.addCleanup(os.close, self.fd)

    def test_recheck_temporary_tree_after_docker_removal(self):
        req = dict(id="test", root=dict(path=str(self.base)), container="cid", request=dict(action="clean"))
        (self.base / "launch.json").write_text('{"container":"cid"}')
        scratch = self.base / "tmp"
        scratch.mkdir()

        def removing(*args):
            (scratch / "extra").write_text("not in the preview")
            return True, ""

        with mock.patch.dict(self.host, _inspect_container=mock.Mock(
                side_effect=[None, {"State": {"Status": "exited"}}]*2), command=removing):
            preview = self.host["result_clean"](req, self.fd, self.fd, "binding")
            req["request"]["version"] = preview["version"]
            with self.assertRaisesRegex(ValueError, "目录发生变化"):
                self.host["result_clean"](req, self.fd, self.fd, "binding")
        self.assertEqual((scratch / "extra").read_text(), "not in the preview")

    def test_stream_must_match_approved_prefix(self):
        import contextlib
        log = self.base / "output" / "metrics.log"
        log.parent.mkdir()
        log.write_bytes(b"abc")
        req = {"request": dict(path="metrics.log", action="pull", version="preview:3")}
        stream = io.BytesIO()
        read = self.host["result_hash"]

        def rewrite(fd, size, *args):
            if not args:
                return read(fd, size)
            log.write_bytes(b"xyz")
            digest = read(fd, size, *args)
            log.write_bytes(b"abc")
            return digest

        def areas(*args):
            return contextlib.nullcontext((self.fd, self.fd, "binding"))

        commands = io.BytesIO(b'["start"]\n[0,""]\n')
        with mock.patch.dict(self.host, result_hash=rewrite, result_areas=areas), \
                mock.patch.object(sys, "stdin", types.SimpleNamespace(buffer=commands)), \
                mock.patch.object(sys, "stdout", types.SimpleNamespace(buffer=stream)), \
                self.assertRaisesRegex(ValueError, "预览版本不同"):
            self.host["send_result"](req)
        self.assertNotIn(b'["verified"]', stream.getvalue())
        self.assertEqual(log.read_bytes(), b"abc")

    def full(self, mount):
        # Fill the receiver between a successful preview and its first write.
        data = b"a" * 8192
        header = b'[0]\n'
        trailer = json.dumps([hashlib.sha256(data).hexdigest()]).encode() + b"\n"
        stats = self.host["CopyProgress"](dict(bytes=len(data), files=1))
        def receive():
            child = types.SimpleNamespace(stdin=io.BytesIO(), stdout=io.BytesIO(header + data + trailer))
            return self.host["pull_stage"](child, fd, ".part-test", len(data), stats, 0, [0, 0])
        fd = os.open(mount, os.O_DIRECTORY | os.O_RDONLY)
        try:
            filler = mount / "full"
            with self.assertRaises(OSError):
                fill_volume(filler)
            with self.assertRaises(OSError) as failure:
                receive()
            self.assertEqual(failure.exception.errno, errno.ENOSPC)
            self.assertFalse((mount / "model.pt").exists())
            filler.unlink()
            receive()
            self.assertEqual((mount / ".part-test").read_bytes(), data)
            (mount / ".part-test").unlink()
        finally:
            os.close(fd)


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
        receiver = replica_receiver()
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
                result_test = ExperimentResultsTest()
                try:
                    result_test.setUp()
                    result_test.full(volume)
                finally:
                    result_test.doCleanups()
                FullVolumeTest().monitor(volume)
                FullVolumeTest().replicas(volume)
            finally:
                subprocess.run(["umount", volume], check=True)
    else:
        unittest.main(verbosity=2)
