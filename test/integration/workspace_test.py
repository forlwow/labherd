"""使用一次性本机 PostgreSQL、Controller、Agent 验收工作区，不使用部署数据库。"""

import json
import os
import secrets
import shutil
import subprocess
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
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

    def api(self, endpoint, status=200, data=None, user=None, method=None):
        headers = {"X-LabHerd-Request": "workspace", "Content-Type": "application/json"}
        if user:
            headers.update({"Cookie": user[0], "X-LabHerd-User": user[1]})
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
        if self._testMethodName == "test_project_paths":
            # Ensure dataset updates do not depend on the server's default isolation.
            self.env["LABHERD_DATABASE_URL"] += "&default_transaction_isolation=repeatable%20read"
        self.stack = monitoring.DiskFullTest()
        self.addCleanup(self.stack.doCleanups)
        with patch.dict(os.environ, self.env):
            self.stack.start(subprocess.DEVNULL)

    def test_password_lengths(self):
        self.admin("migrate")
        self.admin("create-user", "writer", password="!\n")
        credentials = {"username": "writer", "password": "!"}
        first = self.api("login", data=credentials)
        limit = "密" * 24  # 72 UTF-8 bytes
        self.admin("reset-password", "writer", password=limit + "x", success=False)
        self.assertIsNotNone(self.api("session", user=first)["user"])
        self.admin("reset-password", "writer", password=limit + "\r\n")
        self.assertIsNone(self.api("session", user=first)["user"])
        self.api("login", 401, credentials)
        self.api("login", data=dict(credentials, password=limit))
        self.admin("reset-password", "writer", password=" 短 ")
        self.api("login", 401, dict(credentials, password="短"))
        self.api("login", data=dict(credentials, password=" 短 "))

    def test_project_paths(self):
        self.admin("migrate")
        password = secrets.token_hex(12)
        self.admin("create-user", "writer", password=password)
        user = self.api("login", data={"username": "writer", "password": password})
        data = {"name": "images", "path": "/repo/data"}
        dataset = self.api("datasets", 201, data, user)
        draft = dict(name="test", source_path="/repo", output_path="/repo/out")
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
        for table in ("projects", "datasets", "environments", "sessions", "users"):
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
