"""使用一次性本机 PostgreSQL、Controller、Agent 验收工作区，不使用部署数据库。"""

import base64
import json
import os
import pwd
import select
import secrets
import shlex
import shutil
import subprocess
import tempfile
import time
import unittest
import uuid
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import patch
from urllib.error import HTTPError
from urllib.request import Request

import disk_full_test as monitoring


def docker(*args, env=None):
    return subprocess.check_output(["docker", *args], text=True, env=env, timeout=45).strip()


class WorkspaceTest(unittest.TestCase):
    def sql(self, statement):
        return docker("exec", self.cid, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1",
                      "-Atc", statement)

    def admin(self, action, user="", role="user", password="", success=True):
        result = subprocess.run([monitoring.BIN / "labherd-controller", "-workspace", action,
                                 "-username", user, "-role", role], text=True, capture_output=True,
                                input=password, env=self.env, timeout=15)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        if password:
            self.assertNotIn(password, result.stdout + result.stderr)

    def health(self, status, url=None):
        env = self.env if url is None else dict(self.env, LABHERD_DATABASE_URL=url)
        result = subprocess.run([monitoring.BIN / "labherd-controller", "-workspace", "check"],
                                env=env, capture_output=True, text=True, timeout=10)
        self.assertEqual(result.stdout.strip(), status)
        self.assertEqual(result.returncode == 0, status in ("ready", "disabled"))
        self.assertNotIn("postgres://", result.stderr)

    def api(self, endpoint, status=200, data=None, user=None, method=None, runner_key=None, results=False,
            transfers=False):
        headers = {"X-LabHerd-Request": "workspace", "Content-Type": "application/json"}
        if user:
            headers.update({"Cookie": user[0], "X-LabHerd-User": user[1]})
        if runner_key:
            headers["X-LabHerd-Runner"] = runner_key
        if results:
            headers["X-LabHerd-Results"] = "1"
        if transfers:
            headers["X-LabHerd-Transfers"] = "1"
        request = Request(self.stack.url + "/api/v1/workspace/" + endpoint, headers=headers,
                          method=method, data=None if data is None else json.dumps(data).encode())
        try:
            response = monitoring.HTTP.open(request, timeout=8)
        except HTTPError as exc:
            response = exc
        with response:
            body = json.load(response)
            self.assertEqual(response.status, status, body)
            self.assertEqual(response.headers["Cache-Control"], "no-store")
            if endpoint == "login" and status == 200:
                cookie = response.headers["Set-Cookie"]
                self.assertIn("HttpOnly", cookie)
                self.assertIn("SameSite=Strict", cookie)
                self.assertNotIn("Secure", cookie)
                self.assertNotIn("password", str(body))
                if not self.env.get("LABHERD_SESSION_TTL"):
                    self.assertIsNone(body["user"]["expires_at"])
                    self.assertIn("Expires=", cookie)
                    self.assertNotIn("Max-Age=", cookie)
                else:
                    self.assertIsNotNone(body["user"]["expires_at"])
                    self.assertIn("Max-Age=21600", cookie)
                return cookie.split(";")[0], body["user"]["id"]
            return body

    def setUp(self):
        image = "postgres:17-alpine"
        if not shutil.which("docker") or subprocess.run(
                ["docker", "image", "inspect", image], capture_output=True, timeout=10).returncode:
            message = "需要本机 Docker 和已缓存的 postgres:17-alpine 才能运行 PostgreSQL 验收"
            if os.environ.get("LABHERD_REQUIRE_POSTGRES_TEST") == "1":
                self.fail(message)
            self.skipTest(message)
        password = secrets.token_hex(20)
        self.cid = docker("run", "--rm", "-d", "--pull=never", "-e", "POSTGRES_PASSWORD",
                          "-p", "127.0.0.1::5432", "--tmpfs", "/var/lib/postgresql/data:rw,size=256m",
                          image, env=dict(os.environ, POSTGRES_PASSWORD=password))
        self.addCleanup(docker, "rm", "-f", self.cid)
        addr = docker("port", self.cid, "5432/tcp")
        for _ in range(60):
            if subprocess.run(["docker", "exec", self.cid, "pg_isready", "-h", "127.0.0.1"],
                              capture_output=True, timeout=5).returncode == 0:
                break
            time.sleep(0.25)
        self.env = dict(os.environ, LABHERD_DATABASE_URL=f"postgres://postgres:{password}@{addr}/postgres?sslmode=disable")
        self.env.pop("LABHERD_SESSION_TTL", None)
        self.env.pop("LABHERD_PREVIEW_TTL", None)
        if self._testMethodName == "test_optional_expiry":
            self.env.update(LABHERD_SESSION_TTL="6h", LABHERD_PREVIEW_TTL="90m")
        if self._testMethodName == "test_project_paths":
            # Ensure dataset updates do not depend on the server's default isolation.
            self.env["LABHERD_DATABASE_URL"] += "&default_transaction_isolation=repeatable%20read"
        self.stack = monitoring.DiskFullTest()
        self.addCleanup(self.stack.doCleanups)
        self.smi = "/bin/false"
        if self._testMethodName in ("test_runner", "test_runs", "test_two_users", "test_init", "test_init_wizard", "test_execution", "test_results", "test_transfers"):
            tmp = tempfile.TemporaryDirectory()
            self.addCleanup(tmp.cleanup)
            self.smi = Path(tmp.name) / "nvidia-smi"
            self.smi.write_text("""#!/bin/sh
case "$1" in
  --query-gpu=uuid,index,*) echo 'GPU-abc, 0, Test GPU, 24000, 570.0' ;;
  --query-gpu=uuid,utilization.gpu,*) echo 'GPU-abc, 15, 100, 45, 85' ;;
  --query-gpu=index,uuid,*) echo '0, GPU-abc, 570.0, 8.6' ;;
  -q) echo '<nvidia_smi_log><gpu><uuid>GPU-abc</uuid><processes/></gpu></nvidia_smi_log>' ;;
  *) exit 1 ;;
esac
""", encoding="utf8")
            if self._testMethodName == "test_execution":
                self.smi.write_text("""#!/bin/sh
case "$1" in
  --query-gpu=uuid,index,*) printf 'GPU-123, 0, Test GPU, 24000, 570.0\nGPU-456, 1, Test GPU, 24000, 570.0\n' ;;
  --query-gpu=uuid,utilization.gpu,*) printf 'GPU-123, 0, 10, 45, 85\nGPU-456, 0, 10, 45, 85\n' ;;
  -q) echo '<nvidia_smi_log><gpu><uuid>GPU-123</uuid><processes/></gpu><gpu><uuid>GPU-456</uuid><processes/></gpu></nvidia_smi_log>' ;;
  *) exit 1 ;;
esac
""", encoding="utf8")
            self.smi.chmod(0o700)
        with patch.dict(os.environ, self.env):
            self.stack.start(subprocess.DEVNULL, nvidia_smi=self.smi)

    def test_accounts(self):
        self.admin("migrate")
        self.stack.wait_for("/api/v1/nodes/check")
        alice = dict(username="alice", password="短")
        bob = dict(username="bob", password=secrets.token_hex(12))
        self.api("register", 400, dict(alice, role="admin"))
        self.api("register", 400, dict(alice, admin=True))
        self.api("register", 400, dict(alice, password=" "))
        self.api("register", 400, dict(alice, password="测" * 25))
        self.api("register", 201, alice)
        self.api("register", 409, alice)
        self.api("register", 201, bob)
        a = self.api("login", data=alice)
        b = self.api("login", data=bob)
        self.api("users", 401)
        self.api("users", 403, user=a)
        self.api("users", 403, dict(action="disable", id=b[1]), a)
        self.api("accounts", 403, user=(b[0], a[1]))
        row = dict(node_id="check", account="alice2", ssh_host="lab-gpu")
        for bad in [
            dict(user_id=b[1]),
            dict(password="bad"),
            dict(ssh_host="-oFail"),
            dict(ssh_host="person@host"),
            dict(account="x/y"),
            dict(node_id="unknown"),
        ]:
            self.api("accounts", 400, {**row, **bad}, a)
        self.api("accounts", data=row, user=a)
        self.api("accounts", 409, row, a)
        self.assertEqual(self.api("accounts", user=b)["accounts"], [])
        self.api("accounts", data=dict(row, account="bob2"), user=b)
        old = self.api("accounts", user=a)["accounts"][0]
        report = dict(local=False, connection="pass", gpu="pass", docker="unknown", rsync="pass",
                      disks=[dict(mount="/data", status="access")])
        update = dict(node_id="check", revision=old["revision"], check=report)
        self.api("accounts/check", 401, update)
        self.api("accounts/check", 409, update, b)
        for invalid in [dict(stderr="secret"), dict(gpu="ok"), dict(connection="fail"),
                        dict(disks=[dict(mount="/data", status="fail", code="private")])]:
            self.api("accounts/check", 400, dict(update, check={**report, **invalid}), a)
        self.api("accounts/check", data=update, user=a)
        latest = self.api("accounts", user=a)["checks"]["check"]
        self.assertEqual(latest["check"], report)
        self.assertTrue(latest["checked_at"])
        self.assertEqual(self.api("accounts", user=b)["checks"], {})
        self.api("accounts", 409, dict(old, remove=True), b)
        self.api("accounts", 409, dict(old, ssh_host="other"), b)
        self.sql("""CREATE FUNCTION full_disk() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE INSERT OR UPDATE ON server_accounts
                    FOR EACH ROW EXECUTE FUNCTION full_disk();""")
        self.api("accounts/check", 503, update, a)
        self.assertEqual(self.api("accounts", user=a)["checks"]["check"], latest)
        self.api("accounts", 503, dict(old, account="alice3"), a)
        self.health("write_failed")
        self.assertEqual(self.api("accounts", user=a)["accounts"], [old])
        self.stack.wait_for("/api/v1/nodes/check")
        self.sql("DROP TRIGGER disk ON server_accounts")
        self.api("accounts", data=dict(old, account="alice3"), user=a)
        self.api("accounts/check", 409, update, a)
        self.assertEqual(self.api("accounts", user=a)["checks"], {})
        self.api("accounts", 409, dict(old, remove=True), a)
        self.assertEqual(self.api("accounts", user=b)["accounts"][0]["account"], "bob2")
        current = self.api("accounts", user=a)["accounts"][0]
        self.api("accounts", data=dict(current, remove=True), user=a)
        self.assertEqual(self.api("accounts", user=a)["accounts"], [])
        self.api("password", 400, dict(current="wrong", password="new"), a)
        self.api("password", 403, dict(current="短", password="new"), (a[0], b[1]))
        self.api("password", data=dict(current="短", password="new"), user=a)
        self.api("accounts", 401, user=a)
        self.api("login", 401, alice)
        a = self.api("login", data=dict(alice, password="new"))
        self.assertEqual(a[1], self.api("accounts", user=a)["user_id"])
        self.health("ready")
        self.sql((monitoring.BIN.parent / "migrations/0008_account_checks.down.sql").read_text())
        self.health("migration_required")
        self.sql((monitoring.BIN.parent / "migrations/0007_accounts.down.sql").read_text())
        self.health("migration_required")
        self.admin("migrate")
        self.health("ready")
        self.assertEqual(self.api("session", user=b)["user"]["username"], "bob")

    def test_init(self):
        """Two private CLI homes import only their own web settings, with simulated SSH."""
        self.admin("migrate")
        self.stack.wait_for("/api/v1/nodes/check")
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        people = {}
        for name in ("alice", "bob"):
            password = secrets.token_hex(10)
            creds = dict(username=name, password=password)
            self.api("register", 201, creds)
            web = self.api("login", data=creds)
            self.api("accounts", data=dict(node_id="check", account=name + "2", ssh_host="gpu-" + name), user=web)
            self.api("projects", 201, dict(name="trial", source_path="/" + name), web)
            home = root / name
            home.mkdir()
            (home / "rsync").symlink_to("/bin/true")
            probe = dict(
                account=name + "2",
                rsync=dict(status="pass"),
                gpu=dict(status="pass"),
                docker=dict(status="pass"),
                devices=[dict(index=0, container=dict(status="unknown"))],
            )
            ssh = home / "ssh"
            ssh.write_text(
                '#!/bin/sh\necho "$@" >> "$XDG_CONFIG_HOME/probe"\necho ' + shlex.quote(json.dumps(probe)) + "\n"
            )
            ssh.chmod(0o700)
            env = dict(
                os.environ,
                XDG_CONFIG_HOME=str(home),
                LABHERD_CONFIG="",
                LABHERD_CONTROLLER_URL="",
                PATH=str(home) + os.pathsep + os.environ["PATH"],
            )
            people[name] = (env, password, web[1])

        def cli(name, *args, stdin=None, success=True):
            env = people[name][0]
            result = subprocess.run(
                [monitoring.BIN / "labherd", *args, "--json"],
                env=env,
                input=stdin,
                text=True,
                capture_output=True,
                timeout=15,
            )
            self.assertEqual(result.returncode == 0, success, result.stderr)
            if stdin:
                self.assertNotIn(stdin, result.stdout + result.stderr)
            if success:
                return json.loads(result.stdout)

        for name, (_, password, uid) in people.items():
            home = root / name
            cli(name, "login", "--controller", self.stack.url, "--user", name, stdin=password)
            args = ("init",) if name == "alice" else ("init", "--controller", self.stack.url)
            plan = cli(name, *args, "--dry-run")
            target = name + "2@gpu-" + name
            self.assertEqual(plan["user_id"], uid)
            self.assertEqual(plan["nodes"]["check"]["ssh"], target)
            self.assertFalse((home / "probe").exists())
            cfg = home / "labherd/config.yaml"
            self.assertFalse(cfg.exists())
            result = cli(name, *args, "--confirm", plan["confirm"])
            self.assertTrue(result["written"])
            self.assertEqual(result["synced"], {"check": True})
            self.assertIn(target, (home / "probe").read_text())
            self.assertEqual(cfg.stat().st_mode & 0o777, 0o600)
            self.assertNotIn(password, cfg.read_text())
            self.assertEqual(cli(name, "projects", "show", "trial")["source_path"], "/" + name)
        cli("alice", "login", "--user", "bob", stdin=people["bob"][1], success=False)
        self.assertEqual(cli("alice", "projects", "show", "trial")["source_path"], "/alice")

    def test_init_wizard(self):
        """A real terminal logs in, checks local permissions and opts into a foreground Runner."""
        self.admin("migrate")
        self.stack.wait_for("/api/v1/nodes/check")
        creds = dict(username="alice", password=secrets.token_hex(10))
        self.api("register", 201, creds)
        web = self.api("login", data=creds)
        self.api("accounts", data=dict(node_id="check", account=pwd.getpwuid(os.getuid()).pw_name,
                                       ssh_host="test"), user=web)
        home = self.smi.parent
        source = home / "code"
        source.mkdir()
        (home / "rsync").symlink_to("/bin/true")
        (home / "docker").write_text("#!/bin/sh\necho 25.0.0\n")
        (home / "docker").chmod(0o700)
        env = dict(os.environ, HOME=str(home), XDG_CONFIG_HOME=str(home), LABHERD_CONFIG="",
                   LABHERD_CONTROLLER_URL="", PATH=str(home) + os.pathsep + os.environ["PATH"])
        with monitoring.HTTP.open(self.stack.url + "/api/v1/nodes/check", timeout=5) as response:
            mounts = [d["mount_point"] for d in json.load(response)["host"]["disks"] or []]
        disk = home / "personal"
        mount = subprocess.check_output(["findmnt", "-T", str(home), "-no", "TARGET"], text=True).strip()
        args = ["--storage", f"check={mount}:{disk}"] if mount in mounts else []

        def wizard(*flags):
            master, slave = os.openpty()
            self.addCleanup(os.close, master)
            with os.fdopen(slave, "rb") as tty:
                proc = subprocess.Popen([monitoring.BIN / "labherd", "init", *flags], env=env,
                                        stdin=tty, stdout=tty, stderr=tty)
            self.addCleanup(monitoring.stop, proc)
            buf = bytearray()

            def answer(prompt, value=None):
                deadline = time.monotonic() + 12
                while prompt.encode() not in buf:
                    if time.monotonic() > deadline or proc.poll() is not None:
                        self.fail("missing terminal prompt " + prompt)
                    if select.select([master], [], [], 0.1)[0]:
                        try:
                            buf.extend(os.read(master, 4096))
                        except OSError:
                            self.fail("terminal closed before " + prompt)
                self.assertNotIn(creds["password"].encode(), buf)
                del buf[:buf.index(prompt.encode()) + len(prompt.encode())]
                if value is not None:
                    os.write(master, (value + "\n").encode())
            return proc, answer

        proc, answer = wizard("--controller", self.stack.url, "--local", "check", *args)
        answer("网页用户名", "alice")
        answer("工作区密码")
        time.sleep(0.05)
        answer("输入隐藏", creds["password"])
        answer("导入此节点", "y")
        if not args:
            for _ in mounts:
                answer("回车跳过", "")
        answer("确认新建", "y")
        if args:
            answer("临时写入", "y")
        answer("现在启动个人前台 Runner", "y")
        answer("授权源码目录", str(source))
        answer("授权源码目录", "")
        answer("授权在这些源码目录", "n")
        answer("Runner 已上线")
        page = self.api("accounts", user=web)
        self.assertTrue(page["runner_online"])
        report = page["checks"]["check"]["check"]
        self.assertTrue(report["local"])
        self.assertEqual(report["gpu"], "pass")
        if args:
            self.assertEqual(report["disks"], [dict(mount=mount, status="pass")])
            self.assertFalse(disk.exists())
        config = home / "labherd/config.yaml"
        original = config.read_bytes()
        again, answer = wizard()
        answer("确认使用已有配置", "y")
        if args:
            answer("临时写入", "")
        answer("本人 Runner 已在线")
        self.assertEqual(again.wait(timeout=5), 0)
        self.assertEqual(config.read_bytes(), original)
        if args:
            check = self.api("accounts", user=web)["checks"]["check"]["check"]
            self.assertEqual(check["disks"], [dict(mount=mount, status="access")])
        monitoring.stop(proc)
        self.assertFalse(self.api("accounts", user=web)["runner_online"])

    def test_admin(self):
        self.admin("migrate")
        creds = dict(username="admin", password=secrets.token_urlsafe(16))
        self.admin("create-user", "admin", password=creds["password"])
        first = self.api("login", data=creds)
        self.api("users", 403, user=first)
        self.admin("grant-admin", "admin")
        self.api("users", 401, user=first)
        admin = self.api("login", data=creds)
        self.assertTrue(self.api("session", user=admin)["user"]["admin"])
        self.api("users", 400, dict(action="disable", id=admin[1]), admin)
        user = dict(username="newuser", password="abc")
        self.api("users", 400, dict(user, action="create", role="admin"), admin)
        self.api("users", data=dict(user, action="create", role="user"), user=admin)
        result = self.api("users", user=admin)
        self.assertNotIn("password", str(result))
        self.assertNotIn("ssh_host", str(result))
        other = self.api("login", data=user)
        key = secrets.token_urlsafe(32)
        node = dict(node_id="check", alias="gpu", storage=[])
        self.api("runner/register", 201, dict(name="other", nodes=[node]), other, runner_key=key)
        self.api("users", data=dict(action="disable", id=other[1]), user=admin)
        self.api("runner/poll", 401, {}, other, runner_key=key)
        self.api("login", 401, user)
        self.api("users", data=dict(action="enable", id=other[1]), user=admin)
        self.api("accounts", 401, user=other)
        other = self.api("login", data=user)
        self.api("users", data=dict(action="reset", id=other[1], password="new"), user=admin)
        self.api("projects", 401, user=other)
        self.api("login", 401, user)
        self.api("login", data=dict(user, password="new"))
        self.admin("revoke-admin", "admin")
        self.api("users", 401, user=admin)

    def test_two_users(self):
        self.admin("migrate")
        self.stack.wait_for("/api/v1/nodes/check")
        rows = []
        for name in ("first", "second"):
            creds = dict(username=name, password=secrets.token_hex(10))
            self.api("register", 201, creds)
            person = self.api("login", data=creds)
            key = secrets.token_urlsafe(32)
            node = dict(node_id="check", alias="gpu", storage=[dict(mount="/", path="/" + name)])
            config = dict(name="dev", nodes=[node], storage_ops=True, execution=True)
            self.api("runner/register", 201, config, person, runner_key=key)
            project = self.api(
                "projects", 201, dict(name="same", source_path="/project", command="python train.py"), person
            )
            target = dict(node_id="check", gpu_uuid="GPU-abc", storage="/" + name)
            run = self.api("runs/preview", 201, dict(project_id=project["id"], revision=1, target=target), person)[
                "id"
            ]
            spec = self.api("runner/runs", data={}, user=person, runner_key=key)["runs"]
            self.assertEqual([(r["id"], r["owner"]) for r in spec], [(run, person[1])])
            plan = dict(
                argv=["python", "train.py"],
                digest="digest",
                binding="ok",
                inputs=[],
                image="image",
                image_id="digest",
                snapshot_id=run,
                sync_digest="base",
                output_path="/" + name + "/.labherd/runs/" + run + "/output",
            )
            self.api(
                "runner/runs",
                data=dict(updates=[dict(id=run, state="ready", plan=plan)]),
                user=person,
                runner_key=key,
            )
            rows.append((person, key, run))
        for (person, key, run), (other, other_key, other_run) in (rows, rows[::-1]):
            self.api("runner/runs", 403, {}, person, runner_key=other_key)
            self.api("runs/" + other_run, 404, user=person)
            self.api("runs/" + other_run + "/cancel", 404, {}, person)
            self.api("runs/" + other_run + "/confirm", 404, {}, person)
            self.assertEqual([r["id"] for r in self.api("runs", user=person)["runs"]], [run])

        def confirm(row):
            person, _, run = row
            req = Request(
                self.stack.url + "/api/v1/workspace/runs/" + run + "/confirm",
                data=b"{}",
                headers={
                    "Cookie": person[0],
                    "X-LabHerd-User": person[1],
                    "X-LabHerd-Request": "workspace",
                    "Content-Type": "application/json",
                },
            )
            try:
                with monitoring.HTTP.open(req, timeout=10) as resp:
                    return resp.status
            except HTTPError as exc:
                with exc:
                    return exc.code

        with ThreadPoolExecutor(max_workers=2) as pool:
            self.assertEqual(sorted(pool.map(confirm, rows)), [200, 409])
        self.assertEqual(self.sql("SELECT count(*) FROM runs WHERE confirmed_at IS NOT NULL"), "1")

    def test_optional_expiry(self):
        self.admin("migrate")
        password = secrets.token_hex(16)
        self.admin("create-user", "owner", password=password)
        user = self.api("login", data=dict(username="owner", password=password))
        self.assertIsNotNone(self.api("session", user=user)["user"]["expires_at"])
        self.assertEqual(self.sql("SELECT expires_at-created_at FROM sessions"), "06:00:00")
        self.stack.wait_for("/api/v1/nodes/check")
        key = secrets.token_urlsafe(32)
        node = dict(node_id="check", alias="test", storage=[dict(mount="/", path="/target")])
        self.api("runner/register", 201, dict(name="example", nodes=[node]), user, runner_key=key)
        project = self.api("projects", 201, dict(name="trial", source_path="/source"), user)
        req = dict(action="preview", project_id=project["id"], revision=project["revision"],
                   target=dict(node_id="check", storage="/target"))
        # A legacy Runner ignores .labherdignore even with no extra inputs.
        self.api("preparations", 409, req, user)
        self.api("preparations", 409, dict(req, action="sync", preview_id=project["id"]), user)
        self.api("preparations", 201, dict(req, action="check"), user)
        self.api("runner/poll", data={"stop": True}, user=user, runner_key=key)
        self.api("runner/register", 201, dict(name="example", nodes=[node], storage_ops=True), user, runner_key=key)
        job = self.api("preparations", 201, req, user)
        self.api("runner/poll", data={}, user=user, runner_key=key)
        self.api("runner/poll", data=dict(id=job["id"], result=dict(storage="/target", digest="digest")),
                 user=user, runner_key=key)
        self.sql("UPDATE preparations SET created_at=now()-interval '70 minutes'")
        self.assertTrue(self.api("preparations", user=user)["jobs"][0]["confirmable"])
        self.sql("UPDATE preparations SET created_at=now()-interval '2 hours'")
        self.assertFalse(self.api("preparations", user=user)["jobs"][0].get("confirmable"))
        self.api("preparations", 409, dict(req, action="sync", preview_id=job["id"]), user)
        self.sql("UPDATE sessions SET expires_at=now()-interval '1 second'")
        self.assertIsNone(self.api("session", user=user)["user"])
        self.api("runner/poll", 401, {}, user, runner_key=key)
        self.api("projects", 401, user=user)

    def test_storage_claim(self):
        self.admin("migrate")
        password = secrets.token_hex(16)
        self.admin("create-user", "owner", password=password)
        user = self.api("login", data=dict(username="owner", password=password))
        key = secrets.token_urlsafe(32)
        nodes = [dict(node_id="a", alias="a", storage=[dict(mount="/", path="/disk")]),
                 dict(node_id="b", alias="b", storage=[])]
        capabilities = self.api("runner/register", 201, dict(name="storage", nodes=nodes, storage_ops=True), user, runner_key=key)
        self.assertTrue(capabilities["progress"])
        dataset = self.api("datasets", 201, dict(name="images", path="/data"), user)
        asset = dict(kind="dataset", asset_id=dataset["id"], name="images", source="/data", mount="/",
                     version="v1", bytes=10, files=1)
        origin = dict(asset, node_id="b", path="/data", root="")
        copy = dict(asset, node_id="a", path="/disk/copy", root="/disk", copy_id="one")
        other = dict(copy, path="/disk/other", copy_id="two")

        def poll(**body):
            return self.api("runner/poll", data=body, user=user, runner_key=key)["job"]

        def scan(locations):
            self.api("storage", 201, dict(action="scan"), user)
            poll(id=poll()["id"], result=dict(inventory=dict(locations=locations)))
            return self.api("storage", user=user)["locations"]

        def queue_clean():
            params = dict(action="clean", id=location_id)
            preview = self.api("storage", data=params, user=user)
            return self.api("storage", 201, dict(params, confirm=preview["confirm"]), user)

        location_id = scan([copy, other, origin])[0]["id"]
        queue_clean()
        self.api("projects", 201, dict(name="new", source_path="/src", dataset_id=dataset["id"]), user)
        self.assertIsNone(poll())
        self.assertEqual(self.api("storage", user=user)["last_job"]["state"], "failed")
        job = queue_clean()
        self.assertEqual(poll()["id"], job["id"])
        progress = dict(stage="clean", bytes=0, total_bytes=0, files=0, total_files=0)
        for bad in [dict(progress=progress), dict(id=job["id"], progress=dict(progress, files=2)),
                    dict(id=job["id"], progress=progress, result={})]:
            self.api("runner/poll", 400, bad, user, runner_key=key)
        self.assertIsNone(poll(id=job["id"], progress=progress))
        self.assertIsNone(poll(id=job["id"]))
        latest = self.api("preparations?latest=1", user=user)["jobs"]
        self.assertEqual(len(latest), 1)
        for active in [latest[0], self.api("preparations", user=user)["jobs"][0], self.api("storage", user=user)["last_job"]]:
            self.assertEqual(active["progress"], progress)
            self.assertNotIn("result", active)
        poll(id=job["id"], result=dict(inventory=dict(locations=[origin], errors={"a": "one disk offline"})))
        self.api("runner/poll", 404, dict(id=job["id"], progress=progress), user, runner_key=key)
        self.assertNotIn("progress", self.api("storage", user=user)["last_job"])
        kept = [loc for loc in self.api("storage", user=user)["locations"] if loc.get("copy_id")]
        self.assertEqual([loc["copy_id"] for loc in kept], ["two"])
        self.assertTrue(kept[0]["unverified"])
        scan([copy, origin])
        route = "datasets/" + dataset["id"] + "/delete"
        preview = self.api(route, data={}, user=user)
        self.api(route, data=dict(confirm=preview["confirm"]), user=user)
        for locations in (self.api("storage", user=user)["locations"], scan([origin, copy])):
            self.assertEqual([loc.get("copy_id") for loc in locations], ["one"])

    def test_transfers(self):
        self.admin("migrate")
        password = secrets.token_hex(16)

        def account(name):
            self.admin("create-user", name, password=password)
            return self.api("login", data=dict(username=name, password=password))

        user, other = account("owner"), account("second")
        key = secrets.token_urlsafe(32)
        nodes = [dict(node_id="check", alias="target", storage=[dict(path="/work", mount="/")]),
                 dict(node_id="src", alias="source", storage=[dict(path="/old", mount="/")])]
        config = dict(name="runner", nodes=nodes, transfers=True, execution=True, storage_ops=True)

        def register(enabled=True):
            caps = self.api("runner/register", 201, config, user, runner_key=key, transfers=enabled)
            self.assertTrue(caps["transfers"])
            self.assertEqual(self.api("jobs?transfers=1", user=user)["runner"].get("transfers", False), enabled)

        def poll(**body):
            return self.api("runner/poll", data=body, user=user, runner_key=key)["job"]

        def current():
            return self.api("preparations?transfers=1", user=user)["jobs"][0]

        def storage(req, status=200):
            return self.api("storage", status, req, user)

        def control(op, status=200, **body):
            return self.api("jobs/" + job["id"] + "/" + op, status, body, user)

        register(False)  # The declaration in JSON must not bypass negotiation.
        dataset = self.api("datasets", 201, dict(name="images", path="/data"), user)
        origin = dict(kind="dataset", asset_id=dataset["id"], name="images", source="/data",
                      version="v1", bytes=10, files=1, node_id="src", path="/data", root="", mount="/")
        scan = storage(dict(action="scan"), 201)
        poll(id=poll()["id"], result=dict(inventory=dict(locations=[origin])))
        self.api("jobs/" + scan["id"] + "/pause", 409, {}, user)
        self.assertEqual(self.api("jobs?transfers=1", user=user)["jobs"], [])
        loc = self.api("storage", user=user)["locations"][0]
        req = dict(action="copy", id=loc["id"], node_id="check", root="/work", cache="tmpfs")
        storage(req, 409)
        project = self.api("projects", 201, dict(name="demo", source_path="/code", command="python train.py"), user)
        target = dict(node_id="check", storage="/work", gpu_uuid="GPU-abc", cache="memory")
        run = dict(project_id=project["id"], revision=1, target=target)
        self.api("runs/preview", 409, run, user)
        poll(stop=True)
        register()
        self.stack.wait_for("/api/v1/nodes/check")
        self.api("targets/" + project["id"], 400, dict(revision=1, target=target), user, method="PUT")
        self.api("preparations", 400, dict(run, action="check"), user)
        self.api("runs/preview", 400, dict(run, target=dict(target, cache="other")), user)
        for cache in ["memory", "tmpfs"]:
            preview = self.api("runs/preview", 201, dict(run, target=dict(target, cache=cache)), user)
            self.assertEqual(preview["work"]["target"]["cache"], cache)
        storage(dict(req, cache="memory"), 400)
        storage(dict(action="scan", cache="tmpfs"), 400)
        confirmation, concurrent_token = storage(req)["confirm"], storage(req)["confirm"]
        storage(dict(req, cache="", confirm=confirmation), 409)
        job = storage(dict(req, confirm=confirmation), 201)
        storage(dict(req, confirm=concurrent_token), 409)
        self.assertTrue(job["resumable"])
        self.assertEqual(job["attempt"], 1)
        self.assertNotIn("transfer", job["request"]["storage_work"])
        self.assertEqual(storage(req)["existing_job_id"], job["id"])
        self.assertEqual(storage(dict(req, confirm=confirmation))["id"], job["id"])
        self.assertEqual(len(self.api("jobs?transfers=1", user=user)["jobs"]), 1)
        self.api("jobs/" + job["id"] + "/pause", 404, {}, other)
        self.assertEqual(control("pause")["state"], "paused")
        self.assertIsNone(poll())
        self.assertEqual(storage(req)["existing_state"], "paused")
        storage(dict(action="scan"), 201)
        control("resume", 409)
        poll(id=poll()["id"], result=dict(inventory=dict(locations=[origin])))
        self.assertEqual(control("resume")["attempt"], 2)
        self.assertEqual(self.api("storage", user=user)["last_job"]["id"], job["id"])
        self.assertEqual(self.api("preparations?latest=1", user=user)["jobs"][0]["id"], job["id"])
        claim = poll()
        self.assertEqual(claim["request"]["target"]["cache"], "tmpfs")
        self.assertNotIn("transfer", claim["request"]["storage_work"])
        self.assertEqual(poll()["attempt"], 2)
        control("pause", 409, attempt=1)
        self.api("runner/poll", 409, dict(id=job["id"]), user, runner_key=key)
        progress = dict(stage="receive", bytes=7, total_bytes=10, files=0, total_files=1,
                        reused_bytes=3, bytes_per_second=2)
        beat = dict(id=job["id"], attempt=2)
        self.api("runner/poll", 400, dict(beat, progress=dict(progress, reused_bytes=11)), user, runner_key=key)
        poll(**beat, progress=progress)
        self.assertEqual(current()["progress"], progress)
        poll(**beat)
        self.assertNotIn("bytes_per_second", current()["progress"])
        self.sql("""CREATE FUNCTION transfer_full() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE UPDATE ON preparations FOR EACH ROW EXECUTE FUNCTION transfer_full();""")
        control("pause", 503)
        self.api("runner/poll", 503, dict(beat, progress=progress), user, runner_key=key)
        self.assertNotIn("control", current())
        self.sql("DROP TRIGGER disk ON preparations")
        self.assertEqual(control("pause", attempt=2)["control"], "pause")
        self.assertEqual(poll(**beat)["control"], "pause")
        control("cancel", 409)
        self.api("runner/poll", 409, dict(beat, failed=True, result={}, control="cancel"), user, runner_key=key)
        ack = dict(beat, failed=True, result=dict(message="paused"), control="pause")
        poll(**ack)
        poll(**ack)
        self.assertEqual(current()["state"], "paused")
        self.assertEqual(current()["progress"]["bytes"], 7)
        self.assertNotIn("bytes_per_second", current()["progress"])
        self.assertEqual(control("resume")["attempt"], 3)
        poll(**ack)  # Lost reply may arrive after a new attempt.
        self.assertEqual(poll()["attempt"], 3)
        self.api("runner/poll", 409, beat, user, runner_key=key)
        self.sql("UPDATE runners SET updated_at=now()-interval '40 seconds'")
        self.api("runner/poll", 403, {}, user, runner_key=key)
        self.assertEqual(current()["state"], "queued")
        previous_key, key = key, secrets.token_urlsafe(32)
        register()
        self.api("runner/poll", 403, {}, user, runner_key=previous_key)
        claim = poll()
        self.assertEqual((claim["id"], claim["attempt"]), (job["id"], 4))
        self.assertEqual(claim["request"]["storage_work"]["from"]["version"], "v1")
        poll(id=job["id"], attempt=4, failed=True, result=dict(message="ENOSPC", shortfall_bytes=9))
        self.assertEqual(current()["result"]["shortfall_bytes"], 9)
        self.assertEqual(current()["progress"]["bytes"], 7)
        self.assertEqual(control("resume")["attempt"], 5)
        self.assertEqual(poll()["attempt"], 5)
        poll(stop=True)
        self.assertEqual(current()["state"], "queued")
        register(False)
        self.assertEqual(current()["state"], "failed")
        control("resume", 409)
        self.assertIsNone(poll())
        poll(stop=True)
        register()
        self.api("projects", 201, dict(name="new", source_path="/src", dataset_id=dataset["id"]), user)
        control("resume", 409)  # Original confirmation is no longer valid.
        poll(stop=True)
        self.assertEqual(control("cancel")["control"], "cancel")
        register()
        claim = poll()
        self.assertEqual(claim["control"], "cancel")
        self.assertNotIn("assets", claim["request"]["storage_work"])
        self.api("runner/poll", 409, dict(id=job["id"], attempt=claim["attempt"], result={}), user, runner_key=key)
        poll(id=job["id"], attempt=claim["attempt"], failed=True, control="cleanup_failed",
             result=dict(message="cleanup denied"))
        self.assertTrue(current()["cleanup"])
        control("resume", 409)
        control("cancel")
        claim = poll()
        poll(id=job["id"], attempt=claim["attempt"], failed=True, control="cancel", result=dict(message="ok"))
        self.assertEqual(control("cancel")["state"], "canceled")
        self.assertFalse(current().get("resumable"))
        self.assertNotIn("progress", current())
        self.assertNotIn("existing_job_id", storage(req))
        self.assertEqual(storage(dict(req, confirm=confirmation))["state"], "canceled")
        control("resume", 409)

        # Losing a control race to publication must not erase its successful result.
        token = storage(req)["confirm"]
        job = storage(dict(req, confirm=token), 201)
        self.assertEqual(poll()["id"], job["id"])
        control("cancel")
        self.assertIsNone(poll(id=job["id"], attempt=1, progress=dict(stage="publish")))
        self.assertNotIn("control", current())
        old = dict(origin, path="/old/.labherd/copies/copy/data", copy_id="copy", root="/old")
        poll(id=job["id"], attempt=1, result=dict(inventory=dict(locations=[origin, old])))
        self.assertEqual(current()["state"], "done")
        self.assertEqual(storage(dict(req, confirm=token))["id"], job["id"])
        self.assertNotIn("existing_job_id", storage(req))
        control("cancel", 409)
        # A lost claim response and a cancel may cross before execution.
        job = storage(dict(req, confirm=storage(req)["confirm"]), 201)
        self.assertEqual(poll()["id"], job["id"])
        control("cancel")
        self.assertTrue(poll()["cleanup"])
        poll(id=job["id"], attempt=1, progress=dict(stage="scan"))
        poll(id=job["id"], attempt=1, failed=True, control="cancel", result=dict(message="discarded"))
        self.assertEqual(current()["state"], "canceled")
        job = storage(dict(req, confirm=storage(req)["confirm"]), 201)
        self.assertEqual(poll()["id"], job["id"])
        control("cancel")
        for stage in ["received", "verify", "memory", "persist"]:
            self.assertIsNone(poll(id=job["id"], attempt=1, progress=dict(stage=stage)))
            control("pause", 409)
        poll(id=job["id"], attempt=1, failed=True, result=dict(message="writeback failed"))
        self.assertFalse(current().get("cleanup"))
        self.assertEqual(control("resume")["attempt"], 2)
        self.assertEqual(poll()["id"], job["id"])
        poll(id=job["id"], attempt=2, result=dict(inventory=dict(locations=[origin, old])))
        for bad_result in [{}, dict(shortfall_bytes=1, inventory=dict(locations=[]))]:
            job = storage(dict(req, confirm=storage(req)["confirm"]), 201)
            claim = poll()
            self.assertEqual(claim["id"], job["id"])
            for _ in range(2):
                poll(id=job["id"], attempt=claim["attempt"], result=bad_result)
            self.assertEqual(current()["state"], "failed")
            self.assertEqual(len(self.api("storage", user=user)["locations"]), 2)
            control("cancel")
            claim = poll()
            poll(id=job["id"], attempt=claim["attempt"], failed=True, control="cancel", result=dict(message="ok"))
        # A Runner that disappears after publishing a move cannot prove that
        # the source still exists. Make the user rescan before retrying.
        old_id = self.api("storage", user=user)["locations"][1]["id"]
        move = dict(req, action="move", id=old_id)
        job = storage(dict(move, confirm=storage(move)["confirm"]), 201)
        self.assertEqual(poll()["id"], job["id"])
        poll(id=job["id"], attempt=1, progress=dict(stage="clean"))
        control("cancel", 409)
        control("pause", 409)
        poll(stop=True)
        self.assertEqual(current()["state"], "failed")
        self.assertTrue(self.api("storage", user=user)["locations"][1]["unverified"])
        register()
        control("resume", 409)
        storage(dict(action="scan"), 201)
        poll(id=poll()["id"], result=dict(inventory=dict(locations=[origin, old])))
        self.assertEqual(control("resume")["state"], "queued")
        self.assertEqual(poll()["id"], job["id"])
        poll(id=job["id"], attempt=2, result=dict(inventory=dict(locations=[origin])))
        self.assertEqual(current()["state"], "done")

    def test_runs(self):
        self.admin("migrate")
        self.health("ready")
        self.assertEqual(self.sql("SELECT count(*) FROM runs"), "0")
        password = secrets.token_hex(20)

        def account(name):
            self.admin("create-user", name, password=password)
            return self.api("login", data=dict(username=name, password=password))

        owner, other = account("owner"), account("other")
        key = secrets.token_urlsafe(32)
        node = dict(node_id="check", alias="gpu", storage=[dict(mount="/", path="/work")])
        config = dict(name="runner", nodes=[node], storage_ops=True)
        self.stack.wait_for("/api/v1/nodes/check")
        self.api("runner/register", 201, config, owner, runner_key=key)
        env = self.api("environments", 201, dict(name="env"), owner)
        project = self.api("projects", 201, dict(name="trial", source_path="/project", command="python train.py",
                                                environment_id=env["id"]), owner)
        target = dict(node_id="check", gpu_uuid="GPU-abc", storage="/work")
        request = dict(project_id=project["id"], revision=1, target=target)
        self.api("runs", 401)
        self.api("runner/runs", 409, {}, owner, runner_key=key)
        self.api("runs/preview", 409, request, owner)
        self.api("runner/poll", data={"stop": True}, user=owner, runner_key=key)
        config["execution"] = True
        self.api("runner/register", 201, config, owner, runner_key=key)
        self.api("runner/runs", 403, {}, owner, runner_key=secrets.token_urlsafe(32))
        self.api("runs/preview", 400, dict(request, argv=["python"], command="train"), owner)
        self.api("runs/preview", 400, dict(request, target=dict(target, gpu_uuid="")), owner)
        self.api("runs/preview", 400, dict(request, owner=other[1]), owner)

        def report(*updates, status=200):
            return self.api("runner/runs", status, dict(updates=updates), owner, runner_key=key)

        def action(run, op="", status=200, user=None, **body):
            return self.api("runs/" + run + ("/" + op if op else ""), status, body if op else None, user or owner)

        def preview(**params):
            return self.api("runs/preview", 201, dict(request, **params), owner)["id"]

        def ready(run, argv=None):
            spec = next(r for r in report()["runs"] if r["id"] == run)
            self.assertEqual(spec["owner"], owner[1])
            self.assertEqual(spec["work"]["target"], target)
            self.assertEqual(spec["assets"][0]["asset_id"], env["id"])
            location = dict(spec["assets"][0], node_id="check", copy_id=copy_id, root="/work", mount="/",
                            version="v1", path="/work/.labherd/copies/" + owner[1] + "/" + copy_id + "/data")
            item = {"from": location, "copy_id": copy_id, "root": "/work", "dest": "/env",
                    "copy": False, "content": "content"}
            plan = dict(argv=argv or ["python", "train.py"], digest="digest", binding="bound", inputs=[item],
                        image="image", image_id="digest", snapshot_id=run, sync_digest="base",
                        output_path="/work/.labherd/runs/" + run + "/output")
            update = dict(id=run, state="ready", plan=plan)
            report(update)
            report(update)  # the first acknowledgement may have been lost
            self.assertEqual(action(run)["state"], "ready")
            return location

        copy_id = str(uuid.uuid4())
        stale = preview()
        self.assertEqual(action(stale)["command"], "python train.py")
        self.assertEqual(self.api("runs", user=other)["runs"], [])
        action(stale, status=404, user=other)
        action(stale, "confirm", 404, user=other)
        action(stale, "cancel", 404, user=other)
        report(dict(id=stale, state="running"), status=400)
        report(dict(id=stale, state="inspecting", progress=dict(stage="inspect")))
        ready(stale)
        self.api("environments/" + env["id"], 200, dict(name="env", description="changed", revision=1),
                 owner, "PUT")
        action(stale, "confirm", 409)
        self.assertEqual(action(stale, "cancel", preview_only=True)["state"], "canceled")
        report(dict(id=stale, state="ready"))
        argv = ["python", "train.py", "--label", "two words", "", "--lr", "0.0001"]
        run = preview(argv=argv, hold=True)
        location = ready(run, argv)
        with ThreadPoolExecutor(max_workers=2) as pool:
            for result in pool.map(lambda _: action(run, "confirm"), range(2)):
                self.assertEqual(result["state"], "preparing")
                self.assertEqual(result["plan"]["argv"], argv)
        action(run, "cancel", 409, preview_only=True)
        rival = preview()
        ready(rival)
        action(rival, "confirm", 409)
        self.assertEqual(self.sql("SELECT count(*) FROM runs WHERE confirmed_at IS NOT NULL"), "1")
        rollback = (monitoring.BIN.parent / "migrations/0005_runs.down.sql").read_text(encoding="utf8")
        guarded = subprocess.run(["docker", "exec", self.cid, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1",
                                  "-Atc", rollback], capture_output=True, text=True, timeout=10)
        self.assertNotEqual(guarded.returncode, 0)
        self.assertIn("verify and stop active experiments", guarded.stderr)
        # An experiment has independent identity, history and file protection.
        snapshot = dict(node_id="check", copy_id=run, asset_id=project["id"], kind="code", name="trial",
                        path="/work/.labherd/snapshots/" + project["id"] + "/" + run,
                        root="/work", mount="/", current=True, version="snap")
        running = dict(id=run, state="running", container="abc")
        report(dict(running, inventory=dict(locations=[dict(location, copy_id=str(uuid.uuid4()))])), status=400)
        self.sql("""CREATE FUNCTION runs_full() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE UPDATE ON runs FOR EACH ROW EXECUTE FUNCTION runs_full();""")
        report(dict(running, inventory=dict(locations=[location, snapshot])), status=503)
        self.assertEqual(self.api("storage", user=owner)["locations"], [])
        self.assertEqual(action(run)["state"], "preparing")
        self.stack.wait_for("/api/v1/nodes/check")
        self.sql("DROP TRIGGER disk ON runs")
        report(dict(running, inventory=dict(locations=[location, snapshot])))
        report(dict(id=run, state="succeeded"), status=400)
        report(dict(id=run, state="failed", container="wrong"), status=400)
        observed = action(run)
        self.assertIn("started_at", observed)
        self.assertEqual(observed["container"], "abc")
        locations = self.api("storage", user=owner)["locations"]
        self.assertEqual(len(locations), 2)
        for loc in locations:
            error = self.api("storage", 409, dict(action="clean", id=loc["id"]), owner)
            self.assertIn(run, error["error"])
        # A held claim survives login revocation and a new Runner instance.
        self.api("logout", data={}, user=owner)
        owner = self.api("login", data=dict(username="owner", password=password))
        offline = action(run)
        self.assertEqual(offline["state"], "unknown")
        self.assertEqual(offline["updated_at"], observed["updated_at"])
        self.assertTrue(action(run, "cancel")["cancel_requested"])
        key = secrets.token_urlsafe(32)
        self.api("runner/register", 201, config, owner, runner_key=key)
        self.assertEqual([r["state"] for r in report()["runs"]], ["unknown"])
        report(dict(id=run, state="preparing"), status=400)
        self.api("storage", 409, dict(action="clean", id=locations[0]["id"]), owner)
        report(dict(id=run, state="canceled", container="abc", exit_code=143))
        ended = action(run, "confirm")
        self.assertEqual(ended["state"], "canceled")
        self.assertNotIn("cancel_requested", ended)
        self.assertEqual(ended["exit_code"], 143)
        self.assertIn("finished_at", ended)
        # A pre-existing cleanup must block confirmation even before the worker claims it.
        cleanup = dict(action="clean", id=locations[0]["id"])
        token = self.api("storage", data=cleanup, user=owner)["confirm"]
        next_run = preview()
        ready(next_run)
        job = self.api("storage", 201, dict(cleanup, confirm=token), owner)
        action(next_run, "confirm", 409)
        self.api("runner/poll", data={}, user=owner, runner_key=key)
        self.api("runner/poll", data=dict(id=job["id"], failed=True, result={}), user=owner, runner_key=key)
        action(next_run, "confirm")
        report(dict(id=next_run, state="succeeded", exit_code=0, container="def"))
        self.assertEqual(action(next_run)["state"], "succeeded")
        self.sql((monitoring.BIN.parent / "migrations/0006_results.down.sql").read_text(encoding="utf8"))
        self.sql(rollback)
        self.health("migration_required")
        self.admin("migrate")
        self.assertEqual(self.api("projects", user=owner)["projects"][0], project)
        self.health("ready")

    def test_results(self):
        """Lost replies, phase fencing, personal history and rollback without a GPU."""
        self.admin("migrate")
        password = secrets.token_hex(16)
        for name in ("owner", "other"):
            self.admin("create-user", name, password=password)
        owner, other = [self.api("login", data=dict(username=name, password=password)) for name in ("owner", "other")]
        key = secrets.token_urlsafe(32)
        self.stack.wait_for("/api/v1/nodes/check")
        node = dict(node_id="check", alias="gpu", storage=[dict(mount="/", path="/work")])
        config = dict(name="runner", execution=True, storage_ops=True, nodes=[node])
        self.api("runner/register", 201, config, owner, runner_key=key)
        self.api("runner/results", 409, {}, owner, runner_key=key)
        self.api("runner/poll", data={"stop": True}, user=owner, runner_key=key)
        self.assertTrue(self.api("runner/register", 201, config, owner, runner_key=key, results=True)["results"])
        self.api("runner/results", 403, {}, owner, runner_key=secrets.token_urlsafe(32))
        project = self.api("projects", 201, dict(name="trial", source_path="/project", command="python train.py"), owner)
        target = dict(node_id="check", gpu_uuid="GPU-abc", storage="/work")

        def reserve(name):
            return self.api("runs/preview", 201, dict(project_id=project["id"], name=name,
                                                     revision=1, target=target), owner)["id"]

        def experiment(name):
            run = reserve(name)
            plan = dict(argv=["python", "train.py"], digest="digest", binding="bound", inputs=[],
                        image="image", image_id="digest", snapshot_id=run, sync_digest="base",
                        output_path="/work/.labherd/runs/" + run + "/output")
            report(run, "ready", plan=plan)
            self.assertTrue(self.api("runs/" + run + "/confirm", data={}, user=owner)["confirmed"])
            return run

        def report(run, state, **values):
            update = dict(id=run, state=state, **values)
            self.api("runner/runs", data=dict(updates=[update]), user=owner, runner_key=key)

        def poll(*updates, status=200, **options):
            body = dict(dict(read_slots=2, write_slots=1, updates=updates), **options)
            return self.api("runner/results", status, body, owner, runner_key=key).get("tasks")

        def submit(run, action, status=201, user=owner, **options):
            return self.api("runs/" + run + "/results", status, dict(action=action, **options), user)

        def get(task, user=owner, status=200):
            return self.api("results/" + task, status, user=user)

        def confirm(task, user=owner, status=200):
            return self.api("results/" + task + "/confirm", status, {}, user)

        unconfirmed = reserve("withdrawn")
        self.api("runs/" + unconfirmed + "/cancel", data={}, user=owner)
        submit(unconfirmed, "files", 409)
        run = experiment("earlier")
        submit(run, "clean", 409)
        submit(run, "read", 404, other, path="file")
        submit(run, "read", 400, path="../launch.json")
        submit(run, "pull", 400, version="skip-preview")
        report(run, "running", diagnosis=dict(kind="cuda_oom", summary="recovered", evidence="CUDA out of memory"),
               last_output_at="2026-04-01T12:01:00Z")
        report(run, "running")
        observed = self.api("runs/" + run, user=owner)
        self.assertEqual(observed["diagnosis"]["kind"], "cuda_oom")
        self.assertTrue(observed["last_output_at"])
        self.assertEqual(self.api("notifications", user=owner)["unread"], 1)
        read = submit(run, "read", area="logs", path="stderr.log")["id"]
        pull = submit(run, "pull", path="best.pth")["id"]
        self.assertEqual(self.sql("SELECT count(*) FROM result_tasks"), "1")
        submit(run, "pull", 409, path="best.pth")
        get(read, other, 404)
        get(pull, other, 404)
        confirm(pull, other, 404)
        confirm(pull, status=409)
        for _ in range(2):
            tasks = poll()
            self.assertEqual({t["id"] for t in tasks}, {pull, read})
            self.assertTrue(all(t["run"]["confirmed"] and t["run"]["owner"] == owner[1] for t in tasks))
        self.assertFalse(poll(active=[pull, read]))
        ready = dict(id=pull, state="done", result=dict(version="v1", destination="/results", bytes=4))
        poll(dict(id=read, state="done", result=dict(data="ZGF0YQ==", eof=True)), ready)
        self.assertNotIn("run", get(read))
        self.assertEqual(get(read)["result"]["data"], "ZGF0YQ==")
        self.assertNotIn("ZGF0YQ==", self.sql("SELECT * FROM result_tasks"))
        self.assertEqual(get(pull)["state"], "ready")
        for _ in range(2):
            self.assertEqual(confirm(pull)["request"]["version"], "v1")
        self.assertEqual(poll(ready)[0]["request"]["version"], "v1")
        progress = dict(id=pull, state="running", version="v1", progress=dict(stage="transfer", bytes=1, total_bytes=4))
        self.assertFalse(poll(ready, active=[pull]))
        self.assertFalse(poll(progress))
        self.assertEqual(get(pull)["progress"]["bytes"], 1)
        poll(dict(id=pull, version="v1", state="done", result=dict(data="ZGF0YQ==")), status=400)
        self.assertEqual(get(pull)["state"], "running")
        # Keep reading logs when a transfer cannot commit its terminal ack.
        self.sql("""CREATE FUNCTION tasks_full() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE UPDATE ON result_tasks FOR EACH ROW EXECUTE FUNCTION tasks_full();""")
        failed = dict(id=pull, state="failed", version="v1", error="destination full")
        poll(failed, status=503, read_slots=0)
        second = submit(run, "files")["id"]
        poll(reads_only=True, write_slots=1, status=400)
        self.assertEqual(poll(reads_only=True, write_slots=0)[0]["id"], second)
        poll(dict(id=second, state="done", result={}), reads_only=True, write_slots=0)
        self.assertEqual(get(second)["state"], "done")
        self.sql("DROP TRIGGER disk ON result_tasks")
        self.assertEqual(get(pull)["state"], "running")
        rollback = (monitoring.BIN.parent / "migrations/0006_results.down.sql").read_text()
        guarded = subprocess.run(["docker", "exec", self.cid, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1",
                                  "-Atc", rollback], capture_output=True, text=True, timeout=10)
        self.assertNotEqual(guarded.returncode, 0)
        self.assertIn("verify and stop active result operations", guarded.stderr)
        report(run, "succeeded", exit_code=0)
        poll(failed)
        poll(failed)
        self.assertEqual(get(pull)["state"], "failed")
        self.assertEqual(self.api("runs/" + run, user=owner)["state"], "succeeded")
        self.assertEqual(self.api("results", user=other)["tasks"], [])
        notices = self.api("notifications", user=owner)
        self.assertEqual(notices["unread"], 3)
        self.assertEqual({n["kind"] for n in notices["notifications"]}, {"run_succeeded", "pull_failed", "diagnosis"})
        self.assertNotIn("CUDA out of memory", str(notices))
        mark = dict(id=notices["notifications"][0]["id"])
        self.api("notifications/read", 404, mark, other)
        self.assertEqual(self.api("notifications/read", data=mark, user=owner)["unread"], 2)
        self.assertEqual(self.api("notifications/read", data={}, user=owner)["unread"], 0)
        self.sql(f"""INSERT INTO notifications (user_id,run_id,kind,message,is_read)
                   SELECT '{owner[1]}','{run}','diagnosis','newer',true FROM generate_series(1,51);
                   UPDATE notifications SET is_read=false WHERE id='{mark["id"]}'""")
        remaining = self.api("notifications", user=owner)
        self.assertEqual(remaining["unread"], 1)
        self.assertEqual(remaining["notifications"][0]["id"], mark["id"])
        second_run = experiment("newer")
        report(second_run, "failed", exit_code=1, diagnosis=dict(kind="exception", summary="failed"))
        edit = "runs/" + run + "/edit"
        self.api(edit, 404, dict(name="test"), other)
        self.assertEqual(self.api(edit, data=dict(note="test", name="Renamed"), user=owner)["name"], "Renamed")
        history = "runs?history=1&limit=1"
        first = self.api(history, user=owner)
        self.assertTrue(first["more"])
        self.assertEqual(first["runs"][0]["id"], second_run)
        self.assertEqual(self.api(history + "&offset=1", user=owner)["runs"][0]["id"], run)
        self.assertFalse(self.api(history + "&offset=2", user=owner)["runs"])
        self.assertFalse(self.api(history, user=other)["runs"])
        filtered = history + "&q=renamed&state=succeeded&node_id=check&project_id=" + project["id"]
        self.assertEqual(self.api(filtered, user=owner)["runs"][0]["id"], run)
        self.sql("CREATE TRIGGER disk BEFORE INSERT ON result_tasks FOR EACH ROW EXECUTE FUNCTION tasks_full()")
        submit(run, "pull", 503)
        self.health("write_failed")
        self.stack.wait_for("/api/v1/nodes/check")
        self.sql("DROP TRIGGER disk ON result_tasks")
        self.health("ready")
        task = submit(run, "clean")["id"]
        poll()
        self.api("runner/poll", data=dict(stop=True), user=owner, runner_key=key)
        self.assertEqual(get(task)["state"], "failed")
        self.sql(rollback)
        self.health("migration_required")
        self.admin("migrate")
        self.health("ready")
        self.assertEqual(self.api("runs/" + run, user=owner)["state"], "succeeded")

    def test_execution(self):
        """Use both clients, the real worker, rsync and storage, with a simulated Docker daemon."""
        self.admin("migrate")
        password = secrets.token_hex(16)
        self.admin("create-user", "researcher", password=password)
        web = self.api("login", data=dict(username="researcher", password=password))
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home = Path(tmp.name)
        tools, source, disk = home / "tools", home / "code", home / "disk"
        tools.mkdir()
        source.mkdir()
        (source / "train.py").write_text("pass")
        (source / "weights.pt").write_bytes(b"sample")
        mount = subprocess.check_output(["findmnt", "-no", "TARGET", "-T", home], text=True).strip()
        fixture = (monitoring.BIN.parent / "internal/cli/testdata/run_tools.py").read_text()
        # Exercise a stop which takes longer than a poll interval. A second
        # cancellation must not interrupt the first and drop the final ack.
        for name in ["docker", "nvidia-smi"]:
            tool = tools / name
            tool.write_text(fixture.replace('elif args[0] == "stop":', 'elif args[0] == "stop":\n    import time; time.sleep(2)'))
            tool.chmod(0o700)
        cfg = home / "config.yaml"
        cfg.write_text(json.dumps({"controller": self.stack.url, "nodes": {
            "gpu": {"id": "check", "local": True, "storage": [{"mount": mount, "path": str(disk)}]}
        }}))
        env = dict(os.environ, XDG_CONFIG_HOME=str(home), LABHERD_CONFIG=str(cfg), LABHERD_CONTROLLER_URL="",
                   LABHERD_FAKE_DIR=str(tools), PATH=str(tools) + os.pathsep + os.environ["PATH"])
        binary = monitoring.BIN / "labherd"

        def cli(*args, stdin=None):
            p = subprocess.run([binary, *args], env=env, input=stdin, text=True, capture_output=True, timeout=25)
            self.assertEqual(p.returncode, 0, p.stderr)
            return json.loads(p.stdout)

        cli("login", "--user", "researcher", "--json", stdin=password)
        project = self.api("projects", 201, dict(name="trial", source_path=str(source), command="python train.py"), web)
        self.stack.wait_for("/api/v1/nodes/check")
        def runner():
            p = subprocess.Popen([binary, "runner", "--execute", "--source", str(source)], env=env,
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            self.addCleanup(monitoring.stop, p)
            for _ in range(60):
                self.assertIsNone(p.poll())
                if self.api("runs", user=web)["runner"]:
                    return p
                time.sleep(.2)
            self.fail("runner registration")

        def wait(run_id, expected):
            for _ in range(110):
                r = self.api("runs/" + run_id, user=web)
                if r["state"] == expected:
                    return r
                self.assertNotIn(r["state"], ("failed", "succeeded", "canceled"), r)
                time.sleep(.2)
            self.fail(r)

        def wait_result(task_id, expected):
            for _ in range(100):
                task = self.api("results/" + task_id, user=web)
                if task["state"] == expected:
                    return task
                self.assertIn(task["state"], ("queued", "running"), task)
                time.sleep(.15)
            self.fail(task)

        first = runner()
        argv = ["python", "train.py", "--name", "two words", "", "--json", "$HOME"]
        preview = cli("run", "trial", "--node", "gpu", "--disk", str(disk), "--gpu", "0", "--json", "--", *argv)
        self.assertEqual(preview["state"], "ready")
        self.assertEqual(preview["plan"]["argv"], argv)
        self.assertFalse(disk.exists())
        rid = preview["id"]
        self.assertEqual(self.api("runs/" + rid + "/confirm", data={}, user=web)["state"], "preparing")
        started = wait(rid, "running")
        self.assertEqual(started["container"], cli("status", rid, "--json")["container"])
        self.assertEqual(cli("projects", "show", "trial", "--json")["command"], project["command"])
        # The simulated container writes to the same private directories as a
        # real worker. Interactive reads leave no local results or SQL history.
        endpoint = "runs/" + rid + "/results"
        output = Path(started["plan"]["output_path"])
        saved = source / ".labherd" / "results" / rid / "output" / "loss.txt"
        loss = "step=1 loss=0.42\n"
        (output / "loss.txt").write_text(loss)
        logfile = output.parent / "logs" / "stderr.log"
        logfile.write_text("RuntimeError: CUDA out of memory\n")
        read = self.api(endpoint, 201, dict(action="read", path="loss.txt"), web)
        data = wait_result(read["id"], "done")["result"]["data"]
        self.assertEqual(base64.b64decode(data), loss.encode())
        self.assertEqual(cli("cat", rid, "loss.txt", "--json")["text"], loss)
        self.assertEqual(cli("logs", rid, "--stderr", "--json")["text"], logfile.read_text())
        self.assertFalse(saved.exists())
        self.assertFalse(cli("results", rid, "--json")["tasks"])
        self.api(endpoint, 409, dict(action="clean"), web)
        for _ in range(60):
            run = self.api("runs/" + rid, user=web)
            if run.get("diagnosis"):
                break
            time.sleep(.2)
        self.assertEqual(run["diagnosis"]["kind"], "cuda_oom")
        self.assertTrue(run["last_output_at"])
        self.assertEqual(run["state"], "running")

        pull = cli("pull", rid, "loss.txt", "--json")
        self.assertEqual(pull["state"], "ready")
        self.assertFalse(saved.exists())
        self.api("results/" + pull["id"] + "/confirm", data={}, user=web)
        wait_result(pull["id"], "done")
        self.assertEqual(saved.read_text(), loss)
        self.assertEqual(cli("status", rid, "--json")["state"], "running")
        monitoring.stop(first)
        self.assertEqual(cli("status", rid, "--json")["state"], "unknown")
        runner()
        resumed = wait(rid, "running")
        self.assertEqual(started["container"], resumed["container"])
        self.assertTrue(cli("cancel", rid, "--json")["cancel_requested"])
        ended = wait(rid, "canceled")
        self.assertEqual(ended["exit_code"], 143)
        for key, minute in (("started_at", 12), ("finished_at", 13)):
            self.assertEqual(datetime.fromisoformat(ended[key].replace("Z", "+00:00")),
                             datetime(2020, 1, 1, 12, minute, tzinfo=timezone.utc))
        calls = [json.loads(line) for line in (tools / "calls.jsonl").read_text().splitlines()]
        self.assertEqual([c for c in calls if c[0] == "start" and "--attach" not in c], [["start", started["container"]]])
        self.assertEqual(len([c for c in calls if c[0] == "stop"]), 1)
        # Only temporary data in this disposable fixture is eligible for
        # cleanup. Confirm from the opposite client to the one that previewed it.
        clean = self.api(endpoint, 201, dict(action="clean"), web)
        wait_result(clean["id"], "ready")
        self.assertTrue(list(output.parent.glob("work-*")))
        cli("clean", "--confirm", clean["id"], "--json")
        wait_result(clean["id"], "done")
        self.assertFalse(list(output.parent.glob("work-*")))
        self.assertFalse((output.parent / "tmp").exists())
        self.assertFalse((tools / ("labherd-" + rid)).exists())
        for name in ("owner.json", "launch.json", "manifest.json"):
            self.assertTrue((output.parent / name).is_file())
        self.assertEqual((output / "loss.txt").read_text(), loss)
        self.assertEqual(saved.read_text(), loss)
        self.assertEqual(logfile.read_text(), "RuntimeError: CUDA out of memory\n")
        self.assertEqual((source / "train.py").read_text(), "pass")
        self.assertEqual(cli("status", rid, "--json")["state"], "canceled")

    def test_runner(self):
        self.admin("migrate")
        password = secrets.token_hex(18)
        self.admin("create-user", "researcher", password=password)
        self.admin("create-user", "other", password=password)
        web = self.api("login", data=dict(username="researcher", password=password))
        other = self.api("login", data=dict(username="other", password=password))
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home = Path(tmp.name)
        src = home / "source"
        src.mkdir()
        (src / "model.py").write_text("print('hello')", encoding="utf8")
        dst = home / "target"
        cfg = home / "config.yaml"
        mount = subprocess.check_output(["findmnt", "-n", "-o", "TARGET", "-T", home], text=True).strip()
        cfg.write_text(json.dumps({"controller": self.stack.url, "nodes": {
            "gpu": {"id": "check", "local": True,
                    "origins": [{"kind": "dataset", "mount": mount, "path": str(src / "imgs")}],
                    "storage": [{"mount": mount, "path": str(home / "second"), "uses": ["dataset"]},
                {"mount": mount, "path": str(dst)}, {"mount": mount, "path": str(home / "output"), "uses": ["output"]}]}
        }}), encoding="utf8")
        env = dict(os.environ, XDG_CONFIG_HOME=tmp.name, LABHERD_CONFIG=str(cfg), LABHERD_CONTROLLER_URL="",
                   PATH=str(self.smi.parent) + os.pathsep + os.environ["PATH"])
        binary = monitoring.BIN / "labherd"

        def cli(*args, stdin=None, success=True):
            run = subprocess.run([binary, *args, "--json"], input=stdin, capture_output=True,
                                 text=True, env=env, timeout=12)
            self.assertEqual(run.returncode == 0, success, run.stderr)
            self.assertNotIn(password, run.stderr + run.stdout)
            if success:
                return json.loads(run.stdout)

        cli("login", "--user", "researcher", stdin=password+"\n")
        self.sql("UPDATE sessions SET created_at=now()-interval '30 days'")
        # The rc.10 Controller can only scan finite, JSON-representable timestamps on rollback.
        self.assertEqual(self.sql("SELECT count(*) FROM sessions WHERE isfinite(expires_at) "
                                  "AND expires_at > now()+interval '100 years' "
                                  "AND EXTRACT(YEAR FROM expires_at AT TIME ZONE 'Asia/Shanghai') <= 9999"), "3")
        self.assertIsNone(self.api("session", user=web)["user"]["expires_at"])
        self.assertEqual((home / "labherd/session.json").stat().st_mode & 0o777, 0o600)
        self.api("preparations", 401)
        self.api("runner/poll", 400, {}, web)
        self.api("preparations", 403, user=(other[0], web[1]))
        self.assertIsNone(cli("jobs")["runner"])
        self.api("runner/register", 400, {"name": "missing-key", "nodes": []}, web)
        cli("envs", "create", "my-env")
        self.api("datasets", 201, dict(name="imgs", path=str(src / "imgs")), web)
        p = cli("projects", "create", "trial", "--source", str(src), "--dataset", "imgs", "--env", "my-env")
        self.assertEqual(self.api("projects", user=web)["projects"][0], p)
        # Reapply the rc.11 migration over a populated rc.10 workspace.
        self.sql((monitoring.BIN.parent / "migrations/0004_storage.down.sql").read_text(encoding="utf8"))
        self.sql((monitoring.BIN.parent / "migrations/0003_personal_runner.down.sql").read_text(encoding="utf8"))
        self.health("migration_required")
        self.admin("migrate")
        self.health("ready")
        self.assertEqual(cli("projects", "show", "trial"), p)
        (src / "imgs").mkdir()
        (src / "imgs/pic").write_text("dataset", encoding="utf8")
        (src / "feature.pth").write_text("features", encoding="utf8")
        p = cli("projects", "edit", "trial", "--command", "never run a training command",
                "--input", str(src / "feature.pth"))
        self.assertEqual(p["input_paths"], [str(src / "feature.pth")])
        cli("projects", "edit", "trial", "--input", str(src / "imgs/pic"), success=False)
        self.assertEqual(p["environment"], "my-env")
        self.assertEqual(p["dataset_path"], str(src / "imgs"))
        self.assertEqual(self.api("projects", user=other)["projects"], [])
        cli("prepare", "trial", "--node", "gpu", success=False)
        # Transfer the small file with real rsync, then hold the second file
        # until both clients observe the same heartbeat. No wall-clock rate assumptions.
        real_rsync = shutil.which("rsync")
        self.assertIsNotNone(real_rsync)
        resume = home / "resume"
        staged_rsync = self.smi.parent / "rsync"
        staged_rsync.write_text(f"""#!/bin/sh
set -eu
case " $* " in
  *" --info=progress2 "*)
    {shlex.quote(real_rsync)} --max-size=512 "$@"
    remaining=200
    while [ ! -f {shlex.quote(str(resume))} ]; do
      [ "$remaining" -gt 0 ] || exit 1
      sleep 0.1
      remaining=$((remaining - 1))
    done
    ;;
esac
exec {shlex.quote(real_rsync)} "$@"
""", encoding="utf8")
        staged_rsync.chmod(0o700)
        proc = subprocess.Popen([binary, "runner", "--source", src], env=env, stderr=subprocess.DEVNULL)
        self.addCleanup(monitoring.stop, proc)

        def wait_for(job=None, on_progress=None):
            last = None
            for _ in range(150 if on_progress else 90):
                self.assertIsNone(proc.poll())
                data = self.api("preparations", user=web)
                if not job and data["runner"]:
                    return data
                for item in data["jobs"]:
                    if item["id"] != job:
                        continue
                    last = (item["state"], item.get("progress"))
                    if on_progress and "progress" in item:
                        on_progress(item)
                    if item["state"] in ("done", "failed"):
                        return item
                time.sleep(0.15)
            self.fail(f"runner timeout, last state and progress: {last}")

        self.assertEqual(wait_for()["runner"]["nodes"][0]["alias"], "gpu")
        self.assertIsNone(self.api("preparations", user=other)["runner"])
        cli("target", "trial", "--node", "gpu", "--disk", str(home / "output"), success=False)
        p = cli("target", "trial", "--node", "gpu", "--disk", str(dst), "--gpu", "0", "--output-disk", str(home / "output"))
        self.assertEqual(p["target"]["gpu_uuid"], "GPU-abc")
        self.assertEqual(self.api("projects", user=web)["projects"][0]["target"], p["target"])
        # A metadata edit must preserve the target, including independent output storage.
        p = cli("projects", "edit", "trial", "--output", str(src / "logs"))
        self.assertEqual(p["target"]["paths"]["output"], str(home / "output"))
        self.assertEqual(p["target"]["gpu_uuid"], "GPU-abc")
        req = dict(project_id=p["id"], revision=p["revision"], target=p["target"], action="preview")
        self.api("preparations", 409, req, other)
        self.api("preparations", 400, dict(req, action="exec"), web)
        self.api("preparations", 400, dict(req, target=dict(p["target"], storage="/other")), web)
        self.api("preparations", 400, dict(req, target=dict(p["target"], gpu_uuid="GPU-123")), web)
        self.api("preparations", 409, dict(req, revision=1), web)
        self.api("preparations", 400, dict(req, action="sync"), web)
        self.api("preparations", 409, dict(req, action="sync", preview_id=p["id"]), web)
        preview = self.api("preparations", 201, req, web)
        result = wait_for(preview["id"])
        self.assertEqual(result["state"], "done", result)
        self.assertTrue(result["confirmable"])
        self.assertEqual(result["result"]["added"], 1)
        self.assertFalse(dst.exists())
        (src / "model.py").write_text("updated", encoding="utf8")
        stale = cli("prepare", "trial", "--sync", preview["id"])
        self.assertEqual(wait_for(stale["id"])["state"], "failed")
        self.assertFalse(dst.exists())
        (src / "weights.bin").write_bytes(bytes(1024))
        preview = cli("prepare", "trial")
        self.assertEqual(wait_for(preview["id"])["state"], "done")
        # Ordering must not depend on wall-clock corrections between preview and sync.
        self.sql("UPDATE preparations SET created_at=now()+interval '5 minutes'")
        job = self.api("preparations", 201, dict(req, action="sync", preview_id=preview["id"]), web)
        seen = []

        def progress(item):
            if not seen and item["progress"]["stage"] == "transfer" and item["progress"]["bytes"]:
                self.assertEqual(item["state"], "running")
                self.assertNotIn("result", item)
                seen.append(item["progress"])
                self.assertEqual(cli("jobs")["jobs"][0]["progress"], seen[0])
                self.assertEqual(self.api("preparations?latest=1", user=other)["jobs"], [])
                resume.touch()

        result = wait_for(job["id"], progress)
        self.assertEqual(result["state"], "done", result)
        self.assertTrue(seen)
        self.assertEqual(seen[0]["bytes"], len("updated"))
        self.assertEqual(seen[0]["total_bytes"], 1024 + len("updated"))
        self.assertNotIn("progress", result)
        snapshot = Path(result["result"]["snapshot"])
        self.assertEqual((snapshot / "model.py").read_text(encoding="utf8"), "updated")
        self.assertEqual((snapshot / "weights.bin").read_bytes(), bytes(1024))
        self.assertEqual(cli("jobs")["jobs"][0]["id"], job["id"])
        inventory = cli("storage", "list")
        self.assertEqual(len(inventory["locations"]), 1)
        self.assertEqual(inventory["locations"][0]["path"], str(snapshot))
        self.assertTrue(inventory["locations"][0]["current"])
        self.assertFalse(cli("jobs")["jobs"][1].get("confirmable"))
        self.api("preparations", 409, dict(req, action="sync", preview_id=preview["id"]), web)
        self.assertEqual(self.api("preparations", user=other)["jobs"], [])
        checked = cli("prepare", "trial", "--check")
        self.assertIn("report", wait_for(checked["id"])["result"])
        self.sql("""CREATE FUNCTION reject_preparation() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'full' USING ERRCODE='53100'; END $$;
                    CREATE TRIGGER disk_full BEFORE INSERT ON preparations
                    FOR EACH ROW EXECUTE FUNCTION reject_preparation()""")
        self.api("preparations", 503, req, web)
        self.api("storage", 503, {"action": "scan"}, web)
        self.health("write_failed")
        self.assertTrue(cli("nodes")["nodes"])
        self.sql("DROP TRIGGER disk_full ON preparations")
        self.health("ready")
        fresh = cli("prepare", "trial")
        self.assertTrue(wait_for(fresh["id"])["confirmable"])
        self.sql("UPDATE preparations SET created_at=now()-interval '30 days'")
        self.assertTrue(cli("jobs")["jobs"][0]["confirmable"])
        reused = cli("prepare", "trial", "--sync", fresh["id"])
        reused_result = wait_for(reused["id"])["result"]
        self.assertEqual(reused_result["snapshot"], str(snapshot))
        self.assertIn("复用", reused_result["message"])

        def complete(job):
            result = wait_for(job["id"])
            self.assertEqual(result["state"], "done", result)
            return self.api("storage", user=web)

        view = complete(cli("storage", "scan"))
        self.assertFalse(view["errors"])
        self.assertEqual(len(view["locations"]), 3)
        self.assertTrue(any(loc["path"] == str(snapshot) for loc in view["locations"]))
        self.assertEqual(self.api("storage", user=other)["locations"], [])
        original = next(loc for loc in view["locations"] if loc["kind"] == "dataset")
        self.api("storage", 400, {"action": "clean", "id": original["id"]}, web)
        copy = ("storage", "copy", original["id"], "--node", "gpu", "--disk", str(dst))
        preview = cli(*copy)
        self.assertEqual([p["name"] for p in preview["projects"]], ["trial"])
        self.api("storage", 409, {"action": "copy", "id": original["id"], "node_id": "check",
                                  "root": str(dst), "confirm": "stale"}, web)
        view = complete(cli(*copy, "--confirm", preview["confirm"]))
        made = next(loc for loc in view["locations"] if loc["kind"] == "dataset" and loc.get("copy_id"))
        self.assertEqual(Path(made["path"], "pic").read_text(encoding="utf8"), "dataset")
        move = dict(action="move", id=made["id"], node_id="check", root=str(home / "second"))
        preview = self.api("storage", data=move, user=web)
        view = complete(self.api("storage", 201, dict(move, confirm=preview["confirm"]), web))
        self.assertFalse(Path(made["path"]).exists())
        self.assertTrue(cli("projects", "show", "trial")["dataset_id"])
        moved = next(loc for loc in view["locations"] if loc["root"] == str(home / "second"))
        cli("projects", "create", "second", "--source", str(src), "--dataset", "imgs", "--env", "my-env")
        self.assertEqual(len(cli("datasets", "show", "imgs")["projects"]), 2)
        before = cli("datasets", "delete", "imgs")
        cli("projects", "archive", "second")
        cli("datasets", "delete", "imgs", "--confirm", before["confirm"], success=False)
        for kind, name, attr in [("datasets", "imgs", "dataset"), ("envs", "my-env", "environment")]:
            preview = cli(kind, "delete", name)
            self.assertEqual(sorted(p["archived"] for p in preview["projects"]), [False, True])
            route = ("environments" if kind == "envs" else kind)+"/"+preview["resource"]["id"]+"/delete"
            self.api(route, 404, dict(confirm=preview["confirm"]), other)
            if kind == "datasets":
                self.sql("""CREATE TRIGGER delete_full BEFORE DELETE ON datasets
                            FOR EACH ROW EXECUTE FUNCTION reject_preparation()""")
                self.api(route, 503, dict(confirm=preview["confirm"]), web)
                self.assertEqual(len(cli(kind, "show", name)["projects"]), 2)
                self.sql("DROP TRIGGER delete_full ON datasets")
            self.assertTrue(cli(kind, "delete", name, "--confirm", preview["confirm"])["deleted"])
            for p in self.api("projects", user=web)["projects"]:
                self.assertEqual(p[attr+"_id"], "")
                self.assertFalse(p["dataset_path" if attr == "dataset" else attr])
        self.assertTrue(Path(moved["path"]).exists())
        self.assertTrue(any(a.get("detached") for a in cli("storage")["assets"]))
        clean = ("storage", "clean", moved["id"])
        complete(cli(*clean, "--confirm", cli(*clean)["confirm"]))
        self.assertFalse(Path(moved["path"]).exists())
        self.assertEqual((src / "imgs/pic").read_text(encoding="utf8"), "dataset")
        self.sql("UPDATE runners SET updated_at=now()-interval '1 minute'")
        self.assertIsNone(self.api("preparations", user=web)["runner"])
        monitoring.stop(proc)
        proc = subprocess.Popen([binary, "runner", "--source", src, "--job-timeout", "1ns"], env=env,
                                stderr=subprocess.DEVNULL)
        self.addCleanup(monitoring.stop, proc)
        wait_for()
        limited = wait_for(cli("prepare", "trial")["id"])
        self.assertEqual(limited["state"], "failed")
        self.assertIn("--job-timeout", limited["result"]["message"])
        cli("logout")
        self.assertIsNone(self.api("preparations", user=web)["runner"])
        self.assertFalse((home / "labherd/session.json").exists())
        cli("projects", success=False)

    def test_project_paths(self):
        self.admin("migrate")
        password = secrets.token_hex(12)
        self.admin("create-user", "writer", password=password)
        user = self.api("login", data={"username": "writer", "password": password})
        data = {"name": "images", "path": "/repo/data"}
        dataset = self.api("datasets", 201, data, user)
        draft = dict(name="test", source_path="/repo", output_path="/repo/out")
        paths = [f"/input/{i}/" + "文"*220 for i in range(16)]
        many = self.api("projects", 201, dict(draft, name="many", input_paths=paths), user)
        self.assertEqual(many["input_paths"], paths)
        self.api("projects", 400, dict(draft, name="overflow", input_paths=paths+["/other"]), user)
        for output in ("/repo", "/repo/data", "/repo/data/tmp"):
            self.api("projects", 400, dict(draft, dataset_path=data["path"], output_path=output), user)
            self.api("projects", 400, dict(draft, dataset_id=dataset["id"], output_path=output), user)
        linked = dict(draft, dataset_id=dataset["id"])
        project = self.api("projects", 201, linked, user)
        project_url, dataset_url = "projects/" + project["id"], "datasets/" + dataset["id"]
        self.api(project_url, 400, dict(linked, output_path="/repo/data", revision=1), user, "PUT")
        self.api(project_url, 200, dict(linked, revision=1, archived=True), user, "PUT")
        for path in ("/repo", "/repo/out", "/repo/out/images"):
            self.api(dataset_url, 409, dict(data, revision=1, path=path), user, "PUT")
        self.assertEqual(self.api("datasets", user=user)["datasets"], [dataset])
        self.api(dataset_url, 200, dict(data, revision=1, path="/repo/out2"), user, "PUT")
        self.api(project_url, 400, dict(linked, revision=2, output_path="/repo/out2"), user, "PUT")
        self.check_concurrent_link(user, dataset_url, dataset["id"])

    def check_concurrent_link(self, user, dataset_url, dataset_id):
        # Hold the same lock as a project save. The dataset writer must see
        # this new reference even if its first query started before COMMIT.
        command = ["docker", "exec", "-i", "-e", "PGAPPNAME=linker", self.cid, "psql",
                   "-qAt", "-U", "postgres", "-v", "ON_ERROR_STOP=1"]

        def wait_for(condition):
            deadline = time.monotonic() + 3
            while self.sql("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE " + condition + ")") != "t":
                if time.monotonic() > deadline:
                    self.fail("Timed out waiting for " + condition)
                time.sleep(0.05)

        with ThreadPoolExecutor(max_workers=1) as pool, subprocess.Popen(
                command, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, text=True) as linker:
            linker.stdin.write(f"""BEGIN;
                SELECT id FROM datasets WHERE id='{dataset_id}' FOR SHARE;
                INSERT INTO projects(user_id,name,source_path,environment,dataset_path,output_path,command,dataset_id)
                VALUES ('{user[1]}','pending','/locked','','','','','{dataset_id}');
                """.strip() + "\n")
            linker.stdin.flush()
            wait_for("application_name='linker' AND state='idle in transaction' AND query LIKE 'INSERT INTO projects%'")
            data = {"name": "images", "path": "/locked", "revision": 2}
            result = pool.submit(self.api, dataset_url, 409, data, user, "PUT")
            wait_for("wait_event_type='Lock' AND query LIKE 'SELECT path,revision FROM datasets%'")
            linker.communicate("COMMIT;\n", timeout=4)
            self.assertEqual(linker.returncode, 0)
            result.result(timeout=6)
        self.assertEqual(self.api("datasets", user=user)["datasets"][0]["path"], "/repo/out2")

    def test_project_resources(self):
        self.admin("migrate")
        credentials = {"username": "owner", "password": secrets.token_hex(12)}
        for name in ("owner", "another", "observer"):
            self.admin("create-user", name, "viewer" if name == "observer" else "user", credentials["password"])
        owner, other, viewer = [self.api("login", data=dict(credentials, username=name))
                                for name in ("owner", "another", "observer")]
        # Existing projects keep manual values even if a resource later has the same name.
        rollback = (monitoring.BIN.parent / "migrations/0002_project_resources.down.sql").read_text(encoding="utf-8")
        self.sql((monitoring.BIN.parent / "migrations/0006_results.down.sql").read_text(encoding="utf8"))
        self.sql(rollback)
        self.health("migration_required")
        self.sql("""INSERT INTO projects(user_id,name,source_path,environment,dataset_path,output_path,command)
                    SELECT id,'legacy','/src','vision','/images','','' FROM users WHERE username='owner'""")
        self.admin("migrate")
        self.admin("migrate")
        legacy = self.api("projects", user=owner)["projects"][0]
        self.assertEqual((legacy["environment"], legacy["dataset_path"]), ("vision", "/images"))
        self.assertEqual((legacy["environment_id"], legacy["dataset_id"]), ("", ""))
        env = {"name": "vision", "description": "PyTorch"}
        data = {"name": "images", "path": "/images"}
        refs = {}
        for kind, draft in (("environments", env), ("datasets", data)):
            self.api(kind, 401)
            self.api(kind, 403, user=viewer)
            self.api(kind, 403, draft, viewer)
            self.api(kind, 403, draft, (owner[0], other[1]))
            self.api(kind, 400, dict(draft, user_id=owner[1]), owner)
            self.api(kind, 400, dict(draft, archived=True), owner)
            created = self.api(kind, 201, draft, owner)
            self.assertEqual(self.api(kind, user=owner)[kind], [created])
            self.api(kind, 409, draft, owner)
            self.assertEqual(self.api(kind, user=other)[kind], [])
            self.api(kind, 201, draft, other)
            endpoint = kind + "/" + created["id"]
            self.api(endpoint, 404, dict(draft, revision=1), other, "PUT")
            refs[kind] = created["id"]
        self.api("datasets", 400, dict(data, path="../secret"), owner)
        self.api("environments", 400, dict(env, path="/images"), owner)
        linked = dict(name="run1", source_path="/repo",
                      environment_id=refs["environments"], dataset_id=refs["datasets"])
        for field in ("environment_id", "dataset_id"):
            self.api("projects", 404, dict(linked, **{field: ""}), other)
        self.api("projects", 404, dict(linked, environment_id=refs["datasets"]), owner)
        self.api("projects", 404, dict(linked, dataset_id=refs["environments"]), owner)
        self.api("projects", 400, dict(linked, environment="override"), owner)
        self.api("projects", 400, dict(linked, dataset_path="/elsewhere"), owner)
        first = self.api("projects", 201, linked, owner)
        self.assertEqual((first["environment"], first["dataset_path"]), ("vision", "/images"))
        self.api("projects", 201, dict(linked, name="run2"), owner)
        # One change propagates to both linked projects. Archive keeps existing links only.
        selected = {"environments": dict(env, name="torch2"), "datasets": dict(data, path="/images/v2")}
        for kind, draft in selected.items():
            endpoint = kind + "/" + refs[kind]
            self.api(endpoint, 200, dict(draft, revision=1), owner, "PUT")
            self.api(endpoint, 409, dict(draft, revision=1), owner, "PUT")
            self.api(endpoint, 200, dict(draft, revision=2, archived=True), owner, "PUT")
            # Check either resource alone, even after both have been archived.
            field = "environment_id" if kind == "environments" else "dataset_id"
            self.api("projects", 409, {"name": "run3", "source_path": "/repo", field: refs[kind]}, owner)
        snapshot = self.api("projects", user=owner)
        self.assertEqual(len(snapshot["projects"]), 3)
        for p in snapshot["projects"]:
            if p["name"] == "legacy":
                self.assertEqual(p, legacy)
            else:
                self.assertEqual((p["environment"], p["dataset_path"]), ("torch2", "/images/v2"))
        path = "projects/" + first["id"]
        self.api(path, 409, dict(name="run1", source_path="/repo", revision=1), owner, "PUT")
        self.api(path, 200, dict(linked, revision=1, archived=True), owner, "PUT")
        self.api(path, 200, dict(linked, revision=2, archived=False), owner, "PUT")
        manual = dict(linked, environment_id="", environment="other", dataset_id="", dataset_path="/private")
        self.api(path, 200, dict(manual, revision=3), owner, "PUT")
        self.api(path, 409, dict(linked, revision=4), owner, "PUT")
        for kind, draft in selected.items():
            self.api(kind + "/" + refs[kind], 200, dict(draft, revision=3), owner, "PUT")
        self.api(path, 200, dict(linked, revision=4), owner, "PUT")
        # A rejected write must not change a shared resource or any project.
        self.sql("""CREATE FUNCTION full_disk() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE UPDATE ON datasets FOR EACH ROW EXECUTE FUNCTION full_disk();""")
        self.api("datasets/" + refs["datasets"], 503, dict(data, revision=4), owner, "PUT")
        self.assertEqual(self.api("datasets", user=owner)["datasets"][0]["path"], "/images/v2")
        self.sql("DROP TRIGGER disk ON datasets")
        self.api("datasets/" + refs["datasets"], 200, dict(data, revision=4), owner, "PUT")
        self.sql(rollback)
        self.assertEqual(self.sql("SELECT environment || dataset_path FROM projects WHERE name='run1'"),
                         "torch2/images")
        self.admin("migrate")
        self.stack.check_monitoring()

    def test_workspace(self):
        sample = self.stack.wait_for("/api/v1/nodes/check")
        with monitoring.HTTP.open(self.stack.url + "/projects", timeout=3) as page:
            self.assertEqual(page.headers["Content-Security-Policy"], "frame-ancestors 'none'")
        creds = {"username": "alice", "password": secrets.token_hex(12)}
        self.api("login", 503, creds)  # 数据库未初始化时，监控照常启动。
        self.health("disabled", "")
        self.health("unavailable", "postgres://user:private@%")
        self.health("migration_required")
        self.admin("migrate")
        self.admin("migrate")
        self.health("ready")
        for table, column in (("projects", "revision"), ("sessions", "created_at")):
            self.sql(f"ALTER TABLE {table} RENAME COLUMN {column} TO old_column")
            self.health("migration_required")
            self.sql(f"ALTER TABLE {table} RENAME COLUMN old_column TO {column}")
        self.health("ready")
        for table in ("storage_reports", "preparations", "runners", "projects", "datasets", "environments", "sessions", "users"):
            self.assertEqual(self.sql("SELECT count(*) FROM " + table), "0")
        for name in ("alice", "bob", "reader"):
            self.admin("create-user", name, "viewer" if name == "reader" else "user", creds["password"])
        self.admin("create-user", "alice", password=secrets.token_hex(12), success=False)
        self.api("login", 401, dict(creds, password="wrong"))
        self.api("projects", 401)
        self.api("projects", 401, {})
        alice = self.api("login", data=creds)
        bob = self.api("login", data=dict(creds, username="bob"))
        reader = self.api("login", data=dict(creds, username="reader"))
        self.assertEqual(self.api("session", user=alice)["user"]["username"], "alice")
        self.api("projects", 403, user=reader)
        self.api("projects", 403, {}, reader)
        self.api("preparations", 403, user=reader)
        self.api("runner/register", 403, {}, reader)
        self.api("runner/runs", 403, {}, reader)
        self.api("runs", 403, user=reader)
        self.api("results", 403, user=reader)
        self.api("notifications", 403, user=reader)
        self.api("runner/results", 403, {}, reader)
        self.api("runs/preview", 403, {}, reader)
        self.api("preparations", 403, {}, reader)
        self.api("projects", 403, {}, (bob[0], alice[1]))
        draft = {"name": "实验", "source_path": "/data/src", "environment": "vision",
                 "command": "python train.py", "dataset_path": "/data/images", "output_path": "/data/out"}
        self.api("projects", 400, dict(draft, user_id=bob[1]), alice)
        saved = self.api("projects", 201, draft, alice)
        self.api("projects", 409, draft, alice)
        self.assertEqual(self.api("projects", user=bob)["projects"], [])
        self.api("projects", 201, draft, bob)
        path = "projects/" + saved["id"]
        edit = dict(draft, revision=1, archived=True)
        self.api(path, 404, edit, bob, "PUT")
        self.assertEqual(self.api(path, 200, edit, alice, "PUT")["revision"], 2)
        self.api(path, 409, edit, alice, "PUT")
        self.assertTrue(self.api("projects", user=alice)["projects"][0]["archived"])
        self.api(path, 200, dict(edit, revision=2, archived=False), alice, "PUT")
        # 用 PostgreSQL 的 disk_full 错误验证事务失败与恢复，不耗尽宿主机空间。
        self.sql("""CREATE FUNCTION full_disk() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN RAISE EXCEPTION 'disk full' USING ERRCODE = '53100'; END; $$;
                    CREATE TRIGGER disk BEFORE INSERT OR UPDATE ON projects
                    FOR EACH ROW EXECUTE FUNCTION full_disk();""")
        self.api(path, 503, dict(edit, revision=3), alice, "PUT")
        self.api("projects", 503, dict(draft, name="new"), alice)
        self.health("write_failed")
        self.assertEqual(self.sql("SELECT count(*) FROM projects"), "2")
        self.sql("DROP TRIGGER disk ON projects")
        self.health("ready")
        self.api(path, 200, dict(edit, revision=3), alice, "PUT")
        self.api("logout", 200, {}, alice)
        self.api("projects", 401, user=alice)
        self.admin("disable-user", "bob")
        self.api("projects", 401, user=bob)
        self.api("login", 401, dict(creds, username="bob"))
        self.admin("enable-user", "bob")
        self.api("projects", 401, user=bob)
        self.sql("UPDATE sessions SET expires_at=now()-interval '1 minute'")
        self.assertIsNone(self.api("session", user=reader)["user"])
        alice = self.api("login", data=creds)
        self.admin("reset-password", "alice", password=secrets.token_hex(12))
        self.api("projects", 401, user=alice)
        self.api("login", 401, creds)
        # 临时暂停整个数据库，检查服务仍能接收监控并在恢复后接受登录。
        docker("pause", self.cid)
        try:
            self.health("unavailable")
            self.api("session", 503, user=alice)
            sample = self.stack.wait_for("/api/v1/nodes/check", sample)
            self.stack.wait_for("/api/v1/nodes/check", sample)
            self.stack.wait_for("/")
        finally:
            docker("unpause", self.cid)
        bob = self.api("login", data=dict(creds, username="bob"))
        self.assertEqual(len(self.api("projects", user=bob)["projects"]), 1)
        self.stack.check_monitoring()
        # 只在本次测试创建的临时数据库里验证回退后可以重新初始化。
        for rollback in sorted((monitoring.BIN.parent / "migrations").glob("*.down.sql"), reverse=True):
            self.sql(rollback.read_text(encoding="utf-8"))
        self.admin("migrate")
        self.assertEqual(self.sql("SELECT count(*) FROM users"), "0")


if __name__ == "__main__":
    unittest.main(verbosity=2)
