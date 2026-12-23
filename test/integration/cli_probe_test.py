"""Exercise the embedded diagnostic probe without any real Docker/GPU operations."""

import errno
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

SOURCE = Path(__file__).resolve().parents[2] / "internal/cli/probe.py"
SPEC = importlib.util.spec_from_file_location("cli_probe", SOURCE)
probe = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(probe)


class StorageTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        fd = os.open(self.base, os.O_DIRECTORY | os.O_PATH)
        try:
            self.mount = probe.mount_path(fd)
        finally:
            os.close(fd)
        self.root = dict(path=str(self.base / "personal" / "project"),
                         mount=self.mount, reserve_bytes=0)

    def test_other_worker_created_parent(self):
        other = self.base / "personal"
        mkdir = os.mkdir

        def racing_mkdir(name, *args, **kw):
            if name == "personal":
                mkdir(other, 0o700)
            return mkdir(name, *args, **kw)

        with mock.patch.object(os, "mkdir", side_effect=racing_mkdir):
            with probe.directory(self.root["path"], self.mount, True) as (_, partial):
                self.assertFalse(partial)
        self.assertTrue(other.is_dir())
        self.assertFalse((other / "project").exists())

    def test_no_write_without_flag(self):
        with mock.patch.object(os, "mkdir", side_effect=AssertionError):
            result = probe.inspect_storage(self.root, 1, False)
        self.assertEqual(result["status"], "unknown")
        self.assertGreater(result["usable_bytes"], 0)

    def test_missing_mount_or_symlink(self):
        self.root["mount"] = str(self.base)
        result = probe.inspect_storage(self.root, 0, True)
        self.assertEqual(result["status"], "fail")
        self.assertEqual(list(self.base.iterdir()), [])
        self.root["mount"] = self.mount
        (self.base / "personal").symlink_to(self.base)
        result = probe.inspect_storage(self.root, 0, True)
        self.assertEqual(result["status"], "fail")
        self.assertFalse((self.base / "project").exists())

    def test_reserve_and_space_are_checked_before_writing(self):
        for reserve, need in [(2**63, 0), (0, 2**63)]:
            with mock.patch.object(os, "mkdir", side_effect=AssertionError):
                result = probe.inspect_storage(dict(self.root, reserve_bytes=reserve), need, True)
            self.assertEqual(result["status"], "fail")
        with mock.patch.object(os, "fstatvfs", return_value=mock.Mock(
                f_flag=0, f_frsize=4096, f_bavail=0, f_blocks=100, f_files=10, f_favail=2)):
            self.assertEqual(probe.inspect_storage(self.root, 0, False)["status"], "fail")

    @staticmethod
    def stats(blocks=10, inodes=10, flag=0):
        return mock.Mock(f_flag=flag, f_frsize=4096, f_blocks=100, f_bavail=blocks,
                         f_files=100, f_favail=inodes)

    def test_budget_uses_the_smallest_limit_and_fails_closed(self):
        with mock.patch.object(os, "fstatvfs", return_value=self.stats()), \
                mock.patch.object(os, "mkdir", side_effect=AssertionError):
            for budget, limit, code, usable in [
                    (dict(unavailable=True), 8192, "budget_unavailable", 0),
                    (dict(committed_bytes=8*4096), 8192, "no_space", 4096),
                    (dict(committed_bytes=2**64-1), 8192, "no_space", 0),
                    (dict(quota_remaining_bytes=0), 8192, "quota_exceeded", 0),
                    (dict(quota_remaining_bytes=6000), 8192, "quota_exceeded", 6000),
                    ({}, 6000, "limit_exceeded", 6000),
                    ({}, 0, "limit_exceeded", 0)]:
                root = dict(self.root, budget=budget, max_write_bytes=limit, reserve_bytes=4096)
                result = probe.inspect_storage(root, 8192, True)
                self.assertEqual((result["status"], result["code"]), ("fail", code))
                self.assertEqual(result["usable_bytes"], usable)
                if code != "budget_unavailable":
                    self.assertEqual(result["shortfall_bytes"], 8192-usable)
            tiny = dict(self.root, max_write_bytes=4095)
            self.assertEqual(probe.inspect_storage(tiny, 0, True)["shortfall_bytes"], 1)

    def test_disk_changes_before_and_after_write(self):
        for label, stats in [("no_inodes", self.stats(inodes=0)), ("no_space", self.stats(0)),
                             ("read_only", self.stats(flag=os.ST_RDONLY)), ("io_error", self.stats(101))]:
            for n in range(3):
                with self.subTest(label=label, n=n), \
                        mock.patch.object(os, "fstatvfs", side_effect=[self.stats()] * n + [stats]):
                    result = probe.inspect_storage(self.root, 1, True)
                self.assertEqual(result["code"], label)
                self.assertFalse(list(self.base.iterdir()))

    def test_changed_mount_rejected_before_mkdir(self):
        with mock.patch.object(probe, "mount_path", return_value=self.mount), \
                mock.patch.object(probe, "mount_id", side_effect=["1", "1", "2"]), \
                mock.patch.object(os, "mkdir", side_effect=AssertionError):
            self.assertEqual(probe.inspect_storage(self.root, 1, True)["code"], "mount_changed")

    def test_short_write_cleanup_and_recovery(self):
        with mock.patch.object(os, "write", return_value=10):
            self.assertEqual(probe.inspect_storage(self.root, 1, True)["code"], "short_write")
        with mock.patch.object(os, "rmdir", side_effect=OSError(errno.EROFS, "read only")):
            result = probe.inspect_storage(self.root, 1, True)
        self.assertEqual(result["code"], "cleanup_failed")
        self.assertEqual(result["status"], "fail")
        self.assertEqual(probe.inspect_storage(self.root, 1, True)["status"], "pass")

    def test_no_leftovers_on_success_or_disk_failure(self):
        for func, code, label in [("write", errno.ENOSPC, "no_space"), ("fsync", errno.EDQUOT, "quota_exceeded"),
                                  ("rename", errno.ENOSPC, "no_space"), ("pread", errno.EIO, "io_error"),
                                  ("mkdir", errno.EDQUOT, "quota_exceeded")]:
            with self.subTest(func=func), mock.patch.object(os, func, side_effect=OSError(code, os.strerror(code))):
                result = probe.inspect_storage(self.root, 1, True)
                self.assertEqual(result["status"], "fail", result)
                self.assertEqual(result["code"], label)
                self.assertEqual(result["usable_bytes"], 0)
            self.assertEqual(list(self.base.iterdir()), [])
        self.assertEqual(probe.inspect_storage(self.root, 1, True)["status"], "pass")
        self.assertEqual(list(self.base.iterdir()), [])

    def test_existing_files_are_preserved(self):
        root = Path(self.root["path"])
        root.mkdir(parents=True)
        keep = root / "part"
        keep.write_bytes(b"original")
        self.assertEqual(probe.inspect_storage(self.root, 0, True)["status"], "pass")
        self.assertEqual(list(root.iterdir()), [keep])
        self.assertEqual(keep.read_bytes(), b"original")


class DeviceTest(unittest.TestCase):
    def test_account_mismatch_precedes_all_probes(self):
        with mock.patch.object(probe.pwd, "getpwuid", return_value=mock.Mock(pw_name="actual")), \
                mock.patch.object(probe, "command", side_effect=AssertionError), \
                mock.patch.object(probe, "inspect_storage", side_effect=AssertionError):
            self.assertEqual(probe.probe(dict(account="expected", write=True)), dict(account="actual"))

    def test_denial_can_have_successful_exit_and_no_version(self):
        with mock.patch.object(probe.shutil, "which", return_value="/usr/bin/docker"):
            for ok, text in [(True, ""), (True, "permission denied"), (False, "permission denied")]:
                with mock.patch.object(probe, "command", return_value=(ok, text)):
                    self.assertEqual(probe.docker_access()["status"], "fail")

    def test_only_one_visible_device_and_no_pull(self):
        for output, status in [("GPU-123", "pass"), ("GPU-456", "fail"),
                               ("GPU-123\nGPU-456", "fail")]:
            with mock.patch.object(probe, "command", return_value=(True, output)) as cmd:
                self.assertEqual(probe.container_gpu(dict(uuid="GPU-123"), "local")["status"], status)
            args = cmd.call_args[0][0]
            for flag in ["--pull=never", "--network=none", "--rm", "device=GPU-123"]:
                self.assertIn(flag, args)

    def test_bad_identity_disables_active_probes(self):
        request = dict(expected={"0": "GPU-456"}, storage=[{}], need=0, write=True,
                       gpu=-1, image="local")
        with mock.patch.object(probe, "command", return_value=(True, "0, GPU-123, 550, 8.9")), \
                mock.patch.object(probe, "docker_access", return_value=probe.check("pass", "ok")), \
                mock.patch.object(probe, "inspect_storage") as storage, \
                mock.patch.object(probe, "container_gpu", side_effect=AssertionError):
            result = probe.probe(request)
            self.assertEqual(result["gpu"]["status"], "fail")
            storage.assert_called_once_with({}, 0, False)
            self.assertEqual(result["devices"][0]["container"]["status"], "unknown")


if __name__ == "__main__":
    unittest.main()
