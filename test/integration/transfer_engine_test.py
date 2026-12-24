"""Run the actual endpoint programs in isolated local processes, without SSH or GPU."""

import base64
import contextlib
import os
from pathlib import Path
import pwd
import tempfile
import time
import unittest
import uuid
from concurrent.futures import ThreadPoolExecutor

CLI = Path(__file__).resolve().parents[2] / "internal" / "cli"
SOURCE = "\n".join((CLI / name).read_text(encoding="utf8")
                   for name in ("probe.py", "snapshot.py", "replica.py", "transfer.py"))
HELPER = "\n".join((CLI / name).read_text(encoding="utf8") for name in ("sender.py", "locations.py"))
ENGINE = {}
exec(compile(SOURCE + "\n" + HELPER, "transfer", "exec"), ENGINE)
BLOCK = ENGINE["TRANSFER_BYTES"]


def identifier():
    return str(uuid.uuid4())


def endpoint(extra=""):
    source = SOURCE + '\ndef host_gpu(expected): return [], {"status": "pass"}\n' + extra
    return base64.b64encode(source.encode()).decode("ascii")


# Fail after two complete blocks, before accepting any bytes from the third.
INTERRUPT = """
_consume = BlockReader.consume
def interrupted(self, *args, **kwargs):
    if self.done >= 2 * TRANSFER_BYTES:
        raise BrokenPipeError("连接中断")
    return _consume(self, *args, **kwargs)
BlockReader.consume = interrupted
"""


class TransferEngineTest(unittest.TestCase):
    def setUp(self):
        base = tempfile.TemporaryDirectory()
        self.addCleanup(base.cleanup)
        self.base = Path(base.name)
        self.src, self.dst = self.base / "src", self.base / "dst"
        self.src.mkdir()
        self.dst.mkdir()
        fd = os.open(self.base, os.O_DIRECTORY | os.O_RDONLY)
        try:
            mount = ENGINE["mount_path"](fd)
            mid = ENGINE["mount_id"](fd)
        finally:
            os.close(fd)
        self.job, self.owner = identifier(), identifier()
        self.root = dict(path=str(self.dst), mount=mount, reserve_bytes=0, uses=[], budget={})
        self.origin = dict(path=str(self.src), kind="dataset", mount=mount)
        self.cache = dict(path=str(self.base / "tmpfs"), mount=mount, mount_id=mid, reserve_bytes=0)
        self.asset = dict(asset_id=identifier(), kind="dataset", source=str(self.src), name="test")
        self.copies = self.dst / ".labherd" / "copies" / self.owner
        self.meta = self.copies / (".transfer-" + self.job)
        self.managed = self.copies / self.job / "data"
        self.target = dict(node_id="dst", storage=str(self.dst))
        account = pwd.getpwuid(os.geteuid()).pw_name
        self.nodes = {node: dict(id=node, ssh="", expected={}, account=account, origins=[], roots=[])
                      for node in ("src", "dst")}
        self.nodes["src"]["origins"] = [self.origin]
        self.nodes["dst"]["roots"] = [self.root]
        self.plan = dict(owner=self.owner)
        self.work = dict(action="copy", storage_work=self.plan, target=self.target)
        self.args = dict(job=self.job, work=self.work)
        # Keep progress pipes usable, including in ThreadPoolExecutor workers.
        self.sink = open(os.devnull, "w", encoding="utf8")
        self.addCleanup(self.sink.close)
        self.redirect = contextlib.redirect_stderr(self.sink)
        self.redirect.__enter__()
        self.addCleanup(self.redirect.__exit__, None, None, None)

    def prepare(self, large=False):
        self.source = self.src / "0"
        self.source.write_bytes(os.urandom(2 * BLOCK + 1) if large else b"input")
        self.plan["from"] = ENGINE["original"](dict(root=self.origin, node="src"), self.asset)[0]

    def copy(self, extra="", **options):
        return ENGINE["transfer_copy"](dict(self.args, **options), self.nodes, endpoint(extra))

    def test_resume_reads_back_chunks_and_only_resends_damage(self):
        self.prepare(True)
        with self.assertRaises(ValueError):
            self.copy(INTERRUPT)
        self.assertFalse(self.managed.exists())
        stage = self.meta / "pending" / "data" / "0"
        self.assertEqual(stage.stat().st_size, 2 * BLOCK)
        with stage.open("r+b") as file:
            file.write(b"damaged")
        self.root["max_write_bytes"] = 1024
        with self.assertRaisesRegex(ValueError, "上限"):
            self.copy()
        del self.root["max_write_bytes"]
        result = self.copy()
        self.assertEqual(result["reused_bytes"], BLOCK)
        self.assertEqual((self.managed / "0").read_bytes(), self.source.read_bytes())
        self.assertEqual(result["location"]["copy_id"], self.job)
        self.assertEqual(self.copy()["reused_bytes"], self.source.stat().st_size)
        with self.assertRaises(ENGINE["AlreadyPublished"]):
            self.copy(discard=True)
        self.assertTrue(self.managed.exists())

    def test_cancel_is_idempotent_and_never_removes_source(self):
        self.prepare(True)
        with self.assertRaises(ValueError):
            self.copy(INTERRUPT)
        old = self.plan["from"]["version"]
        self.plan["from"]["version"] = "mismatch"
        with self.assertRaisesRegex(ValueError, "版本"):
            self.copy(discard=True)
        self.plan["from"]["version"] = old
        del self.nodes["src"]
        self.copy(discard=True)
        self.copy(discard=True)
        self.assertTrue(self.source.exists())
        self.assertFalse((self.meta / "pending").exists())
        self.assertFalse(self.managed.exists())

    def test_same_id_uses_one_source_and_reconciles_lost_receipt(self):
        self.prepare()
        audit = self.base / "opens"
        extra = f"""
_send = send_blocks
def send_blocks(req):
    with open({str(audit)!r}, 'a', encoding='ascii') as log:
        log.write('1')
    time.sleep(0.2)
    _send(req)
_background = _transfer_background
def _transfer_background(*args):
    _background(*args)
    os._exit(23)
"""
        with ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(lambda _: self.copy(extra), range(2)))
        self.assertEqual(audit.read_text(), "1")
        self.assertEqual([r["verified"] for r in results], [self.job, self.job])

    def test_batch_empty_file_and_long_escaped_headers(self):
        for i in range(72):
            os.symlink("子" * 600, self.src / ("link" + str(i)))
            (self.src / ("empty" + str(i))).touch()
        self.prepare()
        result = self.copy()
        self.assertEqual(result["files"], 145)
        self.assertEqual(os.readlink(self.managed / "link71"), "子" * 600)
        self.assertEqual((self.managed / "empty0").stat().st_size, 0)

    def test_background_failure_is_visible_and_recoverable(self):
        self.prepare()
        failure = """
def _transfer_check(*args):
    raise OSError(errno.ENOSPC, '磁盘空间不足')
"""
        with self.assertRaisesRegex(ValueError, "磁盘空间不足"):
            self.copy(failure)
        self.assertFalse(self.managed.exists())
        self.assertEqual(ENGINE["transfer_status"](self.root, self.owner, self.job)["stage"], "failed")
        result = self.copy()
        self.assertEqual(result["reused_bytes"], len(b"input"))
        self.assertEqual((self.managed / "0").read_bytes(), b"input")
        (self.managed.parent).rename(self.base / "moved")
        self.assertEqual(ENGINE["transfer_status"](self.root, self.owner, self.job)["stage"], "failed")

    def test_changed_original_is_not_published(self):
        self.prepare()
        self.source.write_bytes(b"changed")
        with self.assertRaisesRegex(ValueError, "来源已变化"):
            self.copy()
        self.assertFalse(self.managed.exists())

    def test_partial_file_cannot_be_replaced_by_a_link(self):
        self.prepare(True)
        with self.assertRaises(ValueError):
            self.copy(INTERRUPT)
        partial = self.meta / "pending" / "data" / "0"
        other = self.base / "untouched"
        other.write_bytes(b"private")
        partial.unlink()
        os.link(other, partial)
        with self.assertRaisesRegex(ValueError, "暂存文件"):
            self.copy()
        self.assertEqual(other.read_bytes(), b"private")
        self.copy(discard=True)
        self.assertEqual(other.read_bytes(), b"private")

    def test_tmpfs_lost_mid_receive_falls_back_to_selected_disk(self):
        self.prepare(True)
        self.target["cache"] = "tmpfs"
        extra = f"""
def _transfer_tmp(req, need): return {self.cache!r}
def _transfer_item(req, memory):
    assert memory == {self.cache!r}
    return dict(req, root=memory)
"""
        with self.assertRaises(ValueError):
            self.copy(extra + INTERRUPT)
        Path(self.cache["path"]).rename(self.base / "previous-mount")
        result = self.copy(extra)
        self.assertIn("丢失", result["fallback"])
        self.assertEqual((self.managed / "0").read_bytes(), self.source.read_bytes())

    def test_memory_fallback_and_pinned_readers(self):
        self.prepare()
        self.target["cache"] = "memory"
        result = self.copy('def _transfer_tmp(req, need): raise ValueError("内存不足")\n',
                           memory=True, run_id=identifier())
        self.assertIn("内存不足", result["fallback"])
        self.assertNotIn("memory_root", result)
        self.assertTrue(self.managed.exists())
        # Sandbox /dev/shm may be read-only. Redirect exactly the tmpfs root
        # to a private scratch directory. Exercise both real publication paths.
        self.job = self.args["job"] = identifier()
        gate = self.base / "release"
        extra = f"""
def _transfer_tmp(req, need): return {self.cache!r}
def _transfer_item(req, memory):
    assert memory == {self.cache!r}
    return dict(req, root=memory)
_materialize = _transfer_materialize
def _transfer_materialize(*args):
    deadline = time.monotonic() + 8
    while not os.path.exists({str(gate)!r}):
        if time.monotonic() > deadline:
            raise TimeoutError()
        time.sleep(0.02)
    _materialize(*args)
"""
        pins = [identifier(), identifier()]
        try:
            for run in pins:
                result = self.copy(extra, memory=True, run_id=run)
                self.assertEqual(result["memory_root"], self.cache)
                self.assertFalse((self.copies / self.job).exists())
                # Only the receiver holds admission. An independent input can
                # be received while the first writer is still gated.
                with contextlib.ExitStack() as stack:
                    ENGINE["_transfer_claim_memory"](stack, self.cache, False)
        finally:
            gate.touch()
        env = {}
        exec(compile(SOURCE + "\n" + extra, "memory", "exec"), env)
        deadline = time.monotonic() + 5
        while time.monotonic() < deadline:
            status = env["transfer_status"](self.root, self.owner, self.job, pins[0])
            if status.get("verified"):
                break
            time.sleep(0.02)
        self.assertEqual(status["stage"], "publish")
        self.assertTrue((self.copies / self.job / "data" / "0").is_file())
        memory = Path(self.cache["path"]) / ".labherd" / "copies" / self.owner / self.job
        for run in pins:
            self.assertEqual((memory / "data" / "0").read_bytes(), b"input")
            env["release_transfer_memory"](self.root, self.owner, self.job, run)
            env["release_transfer_memory"](self.root, self.owner, self.job, run)
        self.assertFalse(memory.exists())

    def test_non_executable_staging_cannot_be_mounted_by_a_joining_run(self):
        self.prepare()
        self.meta.mkdir(parents=True)
        fd = os.open(self.meta, os.O_DIRECTORY | os.O_RDONLY)
        try:
            run = identifier()
            state = dict(cache_root=dict(self.cache, staging_only=True), memory_ready=True)
            ENGINE["_transfer_update"](fd, state, "persist")
            reply = ENGINE["_transfer_reply"](fd, dict(run_id=run), pin=True)
            self.assertNotIn("memory_root", reply)
            self.assertNotIn("pin-" + run, os.listdir(fd))
        finally:
            os.close(fd)

    def test_training_writeback_failure_reclaims_unpinned_memory(self):
        self.prepare()
        self.target["cache"] = "tmpfs"
        extra = f"""
def _transfer_tmp(req, need): return {self.cache!r}
def _transfer_item(req, memory):
    assert memory == {self.cache!r}
    return dict(req, root=memory)
_materialize = _transfer_materialize
def _transfer_materialize(*args):
    _materialize(*args)
    raise OSError(errno.ENOSPC, "空间不足")
"""
        run = identifier()
        with self.assertRaisesRegex(ValueError, "空间不足"):
            self.copy(extra, run_id=run)
        memory = Path(self.cache["path"]) / ".labherd" / "copies" / self.owner / self.job
        self.assertFalse(memory.exists())
        self.assertFalse(self.managed.exists())
        self.assertTrue((self.meta / "pending" / "data" / "0").is_file())
        result = self.copy(extra, run_id=run)
        self.assertEqual(result["reused_bytes"], len(b"input"))
        self.assertEqual((self.managed / "0").read_bytes(), b"input")


if __name__ == "__main__":
    unittest.main()
