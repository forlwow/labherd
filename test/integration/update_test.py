"""在临时部署目录验证升级事务，不连接 Docker 或远程服务器。"""

import argparse
import contextlib
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch, call
from zipfile import ZipFile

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

    def test_shared_cli_install(self):
        script = Path(update.__file__).with_name("install-cli.sh")
        env = dict(os.environ, DESTDIR=str(Path.cwd()))
        binary = Path("cli")
        target = Path("usr/local/bin/labherd")
        previous = Path("personal")
        previous.write_text("private")
        target.parent.mkdir(parents=True)
        target.symlink_to(previous.resolve())
        binary.write_text("first version")
        subprocess.run([script, binary], env=env, check=True)
        self.assertEqual(previous.read_text(), "private")
        self.assertFalse(target.is_symlink())
        self.assertEqual(target.stat().st_mode & 0o777, 0o755)
        binary.write_text("")
        result = subprocess.run([script, binary], env=env, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(target.read_text(), "first version")
        self.assertEqual(list(target.parent.iterdir()), [target])

    def test_restore_env_before_restarting_old_image(self):
        old = "LABHERD_VERSION=v1.0.0\nLABHERD_HTTP_LISTEN=:8001\n"
        update.ENV.write_text(old)
        args = argparse.Namespace(version="v1.0.1", local=True)
        with patch.object(subprocess, "run"), patch.object(update, "start", side_effect=[ValueError(), None]) as start:
            with self.assertRaises(ValueError):
                update.upgrade(args, old, "url", "controller:v1.0.0")
            self.assertEqual(start.call_args_list, [call("url", "controller:v1.0.1"), call("url", "controller:v1.0.0")])
        self.assertEqual(update.ENV.read_text(), old)

    def test_workspace_check(self):
        with patch.object(update, "get", return_value=(b'{"enabled":false}', None)), \
                patch.object(subprocess, "run") as run:
            update.workspace_check("url", None)
            with self.assertRaisesRegex(ValueError, "不一致"):
                update.workspace_check("url", "desired")
            run.assert_not_called()
        with patch.object(update, "get", return_value=(b'{"enabled":true}', None)), \
                patch.object(subprocess, "check_output", return_value='["LABHERD_DATABASE_URL=desired"]'), \
                patch.object(subprocess, "run") as run:
            for status, expected in (("migration_required", "迁移"), ("unavailable", "连接"),
                                     ("write_failed", "试写"), ("invalid", "无法确认")):
                run.return_value = subprocess.CompletedProcess([], 1, stdout=status, stderr="secret")
                with self.assertRaisesRegex(ValueError, expected) as raised:
                    update.workspace_check("url", "desired")
                self.assertNotIn("secret", str(raised.exception))
            run.return_value = subprocess.CompletedProcess([], 0, stdout="ready\n")
            update.workspace_check("url", "desired")
            self.assertEqual(run.call_args.args[0][-2:], ["-workspace", "check"])

    def test_workspace_check_rejects_outdated_container_settings_without_printing_urls(self):
        with patch.object(update, "get", return_value=(b'{"enabled":true}', None)), \
                patch.object(subprocess, "check_output", return_value='["LABHERD_DATABASE_URL=old-secret"]') as inspect, \
                patch.object(subprocess, "run") as run, self.assertRaisesRegex(ValueError, "不一致") as raised:
            update.workspace_check("url", "new-secret")
        self.assertNotIn("secret", str(raised.exception) + str(inspect.call_args))
        run.assert_not_called()

    def test_workspace_failure_keeps_successful_monitoring_upgrade(self):
        folder = Path("compose")
        folder.mkdir()
        (folder / ".env").write_text("LABHERD_VERSION=v1.0.0\n")
        with patch.object(update, "DEPLOY", Path.cwd()), \
                patch.object(update, "endpoint", return_value=("url", "controller:v1.0.0", "desired")), \
                patch.object(update, "workspace_check", side_effect=ValueError("试写失败")), \
                patch.object(subprocess, "run"), patch.object(update, "start") as start, \
                patch("sys.argv", ["update.sh", "controller", "v1.0.1", "--local"]), \
                contextlib.redirect_stdout(io.StringIO()), self.assertRaisesRegex(SystemExit, "已保留"):
            update.main()
        self.assertIn("v1.0.1", update.ENV.read_text())
        start.assert_called_once_with("url", "controller:v1.0.1")

    @patch.dict(os.environ, {}, clear=True)
    def test_workspace_config_is_private_and_never_replaces_existing_credentials(self):
        old = "LABHERD_VERSION=v1.0.0\nLABHERD_HTTP_LISTEN=:8001\n"
        update.ENV.write_text(old)
        update.workspace_config(old)
        new = update.ENV.read_text()
        self.assertTrue(new.startswith(old))
        self.assertEqual(update.ENV.stat().st_mode & 0o777, 0o600)
        settings = dict(row.split("=", 1) for row in new.splitlines() if row)
        self.assertEqual(settings["COMPOSE_FILE"], "compose.yaml:workspace.yaml")
        self.assertNotEqual(settings["LABHERD_DB_PASSWORD"], settings["LABHERD_DB_ADMIN_PASSWORD"])
        for key in ("LABHERD_DB_PASSWORD", "LABHERD_DB_ADMIN_PASSWORD"):
            self.assertRegex(settings[key], r"^[0-9a-f]{64}$")
        for previous in (new, "export LABHERD_DB_PASSWORD = existing", "COMPOSE_FILE=other.yml"):
            with self.assertRaises(ValueError):
                update.workspace_config(previous)
        self.assertEqual(update.ENV.read_text(), new)
        args = argparse.Namespace(version="v1.0.1", local=True)
        with patch.object(subprocess, "run"), patch.object(update, "start"):
            update.upgrade(args, new, "url", "controller:v1.0.0")
        self.assertEqual(update.ENV.read_text(), new.replace("v1.0.0", "v1.0.1"))
        backup = Path(".update-backup")
        self.assertEqual(backup.read_text(), new)
        self.assertEqual(backup.stat().st_mode & 0o777, 0o600)

    @patch.dict(os.environ, {}, clear=True)
    def test_workspace_config_failure_keeps_original_env(self):
        old = "LABHERD_VERSION=v1.0.0\n"
        update.ENV.write_text(old)
        for target, method in ((os, "fsync"), (update, "compose")):
            with patch.object(target, method, side_effect=OSError()), self.assertRaises(OSError):
                update.workspace_config(old)
            self.assertEqual(update.ENV.read_text(), old)
            self.assertEqual(list(Path(".").glob(".update-*")), [])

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

    def web_files(self):
        files = {"index.html": b'<meta name="labherd-assets" content="labherd-assets.json">'
                               b'<script src="/assets/index.js"></script>',
                 "assets/index.js": b'import("./projects.js")',
                 "assets/projects.js": b"projects", "assets/projects.css": b".page{}", "favicon.svg": b"<svg/>"}
        files[update.VITE_MANIFEST] = json.dumps({
            "index.html": {"file": "assets/index.js", "dynamicImports": ["projects"]},
            "projects": {"file": "assets/projects.js", "css": ["assets/projects.css"]},
        }).encode()
        files[update.MANIFEST] = json.dumps({k: hashlib.sha256(v).hexdigest() for k, v in files.items()}).encode()
        return files

    def package(self, files):
        buf = io.BytesIO()
        with ZipFile(buf, "w") as archive:
            for name, data in files.items():
                archive.writestr(name, data)
        return argparse.Namespace(buffer=io.BytesIO(buf.getvalue()))

    def test_unpack_rejects_incomplete_or_changed_lazy_assets(self):
        for name in ("assets/projects.js", "assets/projects.css", "favicon.svg", update.MANIFEST):
            for change in ("remove", "replace"):
                files = self.web_files()
                if change == "remove":
                    del files[name]
                else:
                    files[name] = b"corrupt"
                with self.subTest(name=name, change=change), tempfile.TemporaryDirectory() as tmp, \
                        patch("sys.stdin", self.package(files)), self.assertRaises(ValueError):
                    update.unpack(Path(tmp))
        with patch("sys.stdin", self.package(self.web_files())):
            update.unpack(Path("dist"))
        Path("dist/assets/projects.js").unlink()
        with self.assertRaises(ValueError):
            update.verify_build(Path("dist"))

    def test_rollback_when_lazy_asset_served_from_old_release(self):
        files = self.web_files()
        base = Path("web")
        base.mkdir()
        update.point(base / "current", "first")
        update.point(base / "previous", "older")

        def get(url):
            if url == "/api/v1/nodes":
                return b'{"nodes":[]}', None
            return files[url[1:] or "index.html"], "previous" if url.endswith("projects.css") else "current"

        with patch.object(update, "get", side_effect=get), patch("sys.stdin", self.package(files)), \
                self.assertRaisesRegex(ValueError, "projects.css"):
            update.web("web-install", base, "", "controller:v1.0.0")
        self.assertEqual(os.readlink(base / "current"), "first")
        self.assertEqual(os.readlink(base / "previous"), "older")
        self.assertEqual(list(base.glob("release-*")), [])

    def test_missing_lazy_assets_before_checksumming(self):
        for missing in ("assets/projects.js", "assets/projects.css"):
            files = self.web_files()
            del files[missing]
            hashes = json.loads(files[update.MANIFEST])
            del hashes[missing]
            files[update.MANIFEST] = json.dumps(hashes).encode()
            with self.subTest(missing=missing), tempfile.TemporaryDirectory() as tmp, \
                    patch("sys.stdin", self.package(files)), self.assertRaisesRegex(ValueError, "Vite"):
                update.unpack(Path(tmp))

    def test_rejects_damaged_rollback_before_switching_links(self):
        base = Path("web")
        folder = base / "older"
        with patch("sys.stdin", self.package(self.web_files())):
            update.unpack(folder)
        update.point(base / "current", "first")
        update.point(base / "previous", "older")
        html = folder / "index.html"
        html.write_bytes(html.read_bytes().replace(b"labherd-assets.json", b"broken.json"))
        (folder / "assets/projects.css").unlink()
        with patch.object(update, "get", return_value=(b"", "current")), patch.object(update, "point") as point, \
                self.assertRaisesRegex(ValueError, "清单"):
            update.web("web-rollback", base, "", "controller:v1.0.0")
        point.assert_not_called()
        self.assertEqual(os.readlink(base / "current"), "first")
        self.assertEqual(os.readlink(base / "previous"), "older")

    def test_http_embedded_build_checks_lazy_assets_and_accepts_older_build(self):
        files = self.web_files()
        def get(url):
            if url == "/api/v1/nodes":
                return b'{"nodes":[]}', None
            return files[url[1:] or "index.html"], "embedded"
        with patch.object(update, "get", side_effect=get):
            self.assertEqual(update.check(""), "embedded")
            files["assets/projects.js"] = b"unexpected"
            with self.assertRaisesRegex(ValueError, "projects.js"):
                update.check("")
            files["index.html"] = b'<script src="/assets/index.js"></script>'
            self.assertEqual(update.check(""), "embedded")

    def test_reset_preserves_pre_manifest_controller_compatibility_only(self):
        files = self.web_files()

        def get(url):
            if url == "/api/v1/nodes":
                return b'{"nodes":[]}', None
            return files[url[1:] or "index.html"], "previous" if url.endswith("index.js") else "embedded"

        with patch.object(update, "get", side_effect=get):
            with self.assertRaisesRegex(ValueError, "index.js"):
                update.check("")
            files["index.html"] = b'<script src="/assets/index.js"></script>'
            self.assertEqual(update.check(""), "embedded")


if __name__ == "__main__":
    unittest.main()
