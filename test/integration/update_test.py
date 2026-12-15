"""在临时部署目录验证升级事务，不连接 Docker 或远程服务器。"""

import argparse
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch, call

spec = importlib.util.spec_from_file_location("update", Path(__file__).resolve().parents[2] / "deploy/update.py")
update = importlib.util.module_from_spec(spec)
spec.loader.exec_module(update)


class UpdateTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.addCleanup(os.chdir, Path.cwd())
        os.chdir(folder.name)
        for name, value in (("compose", "container"), ("running_image", "controller:v1.0.0")):
            mock = patch.object(update, name, return_value=value)
            mock.start()
            self.addCleanup(mock.stop)

    def test_restore_env_before_restarting_old_image(self):
        old = "LABHERD_VERSION=v1.0.0\nLABHERD_HTTP_LISTEN=:8001\n"
        update.ENV.write_text(old)
        args = argparse.Namespace(version="v1.0.1", local=True)
        with patch.object(subprocess, "run"), patch.object(update, "start", side_effect=[ValueError(), None]) as start:
            with self.assertRaises(ValueError):
                update.upgrade(args, old, "url", "controller:v1.0.0")
            self.assertEqual(start.call_args_list, [call("url", "controller:v1.0.1"), call("url", "controller:v1.0.0")])
        self.assertEqual(update.ENV.read_text(), old)

    def test_restore_both_web_links_on_failed_check(self):
        base = Path("web")
        base.mkdir()
        update.point(base / "current", "first")
        update.point(base / "previous", "older")
        with patch.object(update, "get", return_value=(b"", "current")), patch.object(update, "unpack"), \
                patch.object(update, "check", side_effect=ValueError()):
            with self.assertRaises(ValueError):
                update.web("web-install", base, "url", "controller:v1.0.0")
        self.assertEqual(os.readlink(base / "current"), "first")
        self.assertEqual(os.readlink(base / "previous"), "older")
        self.assertEqual(list(base.glob("release-*")), [])


if __name__ == "__main__":
    unittest.main()
