"""LabHerd Linux 部署机上的组件升级与回滚。仅依赖 Python 3 标准库。"""

import argparse
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
from urllib.request import build_opener, ProxyHandler
from urllib.error import HTTPError
from zipfile import ZipFile, ZIP_DEFLATED, BadZipFile

DEPLOY = Path(__file__).resolve().parent
ENV = Path(".env")
VERSION = re.compile(r"v\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?")
SETTING = re.compile(r"^LABHERD_VERSION=([^\s#]+)", re.M)
HTTP = build_opener(ProxyHandler({}))
MANIFEST = "labherd-assets.json"
VITE_MANIFEST = "vite-assets.json"


def compose(*args):
    return subprocess.check_output(["docker", "compose", *args], text=True).strip()


def endpoint():
    service = json.loads(compose("config", "--format", "json"))["services"]["controller"]
    address = next(arg.split("=", 1)[1] for arg in service["command"] if arg.startswith("-http-listen="))
    host, port = address.rsplit(":", 1)
    if host in ("", "0.0.0.0", "[::]"):
        host = "127.0.0.1"
    return f"http://{host}:{int(port)}", service["image"], service.get("environment", {}).get("LABHERD_DATABASE_URL")


def workspace_check(url, database_url):
    """Use the running Controller's own database configuration and migration set."""
    try:
        enabled = json.loads(get(url + "/api/v1/workspace/session")[0])["enabled"]
    except HTTPError as exc:
        exc.close()
        if exc.code != 404:
            raise
        enabled = False  # Older monitoring-only Controller.
    if enabled is False and not database_url:
        print("个人工作区未启用")
        return
    if enabled is not True or not database_url:
        raise ValueError("工作区配置与运行状态不一致，请检查数据库配置和 Controller 版本")
    try:
        # Compare locally. Never include the database URL in arguments or diagnostics.
        cid = compose("ps", "-q", "controller")
        env = subprocess.check_output(
            ["docker", "inspect", "-f", "{{json .Config.Env}}", cid], text=True, timeout=5)
        if "LABHERD_DATABASE_URL=" + database_url not in json.loads(env):
            raise ValueError("运行中的 Controller 数据库配置与 Compose 不一致，请核对配置并重建容器")
        probe = subprocess.run(
            ["docker", "compose", "exec", "-T", "controller", "/usr/local/bin/labherd-controller",
             "-workspace", "check"], capture_output=True, text=True, timeout=12)
    except subprocess.TimeoutExpired as exc:
        raise ValueError("工作区检查超时，请检查数据库连接和容器状态") from exc
    except subprocess.CalledProcessError as exc:
        raise ValueError("无法读取 Controller 容器配置，请检查容器状态") from exc
    status = probe.stdout.strip()
    if status == "ready" and probe.returncode == 0:
        print("个人工作区检查通过，数据库连接、迁移和事务试写正常")
        return
    messages = {
        "disabled": "运行中的 Controller 未启用工作区",
        "migration_required": "工作区需要迁移或修复表结构，请先备份并核对版本",
        "unavailable": "工作区无法连接或访问数据库，请检查配置和数据库状态",
        "write_failed": "工作区试写失败，请检查磁盘空间、配额和数据库权限",
    }
    raise ValueError(messages.get(status, "无法确认工作区状态，请检查 Controller 版本和容器状态"))


def get(url):
    with HTTP.open(url, timeout=3) as response:
        return response.read(), response.headers.get("X-LabHerd-Web")


def assets(html):
    paths = re.findall(r'(?:src|href)="(/assets/[\w./-]+)"', html.decode())
    if not any(p.endswith(".js") for p in paths) or any(".." in p for p in paths):
        raise ValueError("缺少有效的网页入口脚本")
    return paths


def valid_file(name):
    return re.fullmatch(r"(?:assets/)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*", name) and ".." not in name


def read_manifest(raw, html):
    files = json.loads(raw)
    if not isinstance(files, dict) or MANIFEST in files or any(
            not valid_file(key) or not isinstance(value, str) or not re.fullmatch("[0-9a-f]{64}", value)
            for key, value in files.items()):
        raise ValueError("网页文件清单无效")
    if VITE_MANIFEST not in files or MANIFEST.encode() not in html or files.get("index.html") != hashlib.sha256(html).hexdigest() or any(
            path[1:] not in files for path in assets(html)):
        raise ValueError("网页入口与文件清单不一致")
    return files


def check_outputs(raw, files):
    # A file may have disappeared before the checksum list was created.
    graph = json.loads(raw)
    if not isinstance(graph, dict) or "index.html" not in graph:
        raise ValueError("缺少 Vite 网页入口")
    for chunk in graph.values():
        if not isinstance(chunk, dict) or not isinstance(chunk.get("file"), str) or chunk["file"] not in files:
            raise ValueError("网页清单缺少 Vite 构建产物")
        for key in ("imports", "dynamicImports", "css", "assets"):
            refs = chunk.get(key, [])
            expected = graph if key in ("imports", "dynamicImports") else files
            if not isinstance(refs, list) or any(not isinstance(ref, str) or ref not in expected for ref in refs):
                raise ValueError("网页清单缺少 Vite 构建依赖")


def verify_build(folder):
    files = read_manifest((folder / MANIFEST).read_bytes(), (folder / "index.html").read_bytes())
    paths = list(folder.rglob("*"))
    if any(p.is_symlink() for p in paths):
        raise ValueError("网页构建中不允许符号链接")
    if {p.relative_to(folder).as_posix() for p in paths if p.is_file()} != set(files) | {MANIFEST}:
        raise ValueError("网页文件缺失或包含清单外的文件，请重新构建")
    for name, digest in files.items():
        if hashlib.sha256((folder / name).read_bytes()).hexdigest() != digest:
            raise ValueError(f"网页文件校验失败 {name}")
    check_outputs((folder / VITE_MANIFEST).read_bytes(), files)


def check(url, release=None):
    if not isinstance(json.loads(get(url + "/api/v1/nodes")[0])["nodes"], list):
        raise ValueError("节点 API 不可用")
    html, source = get(url + "/")
    if release and (source != "current" or html != (release / "index.html").read_bytes()):
        raise ValueError("线上页面与目标构建不一致")
    if MANIFEST.encode() in html or (release and (release / MANIFEST).exists()):
        raw, origin = get(url + "/" + MANIFEST)
        if origin != source or (release and raw != (release / MANIFEST).read_bytes()):
            raise ValueError("线上文件清单与目标构建不一致")
        files = read_manifest(raw, html)
    else:
        # Old embedded builds and earlier rollback targets predate the manifest.
        files = {path[1:]: None for path in assets(html)}
    for name, digest in files.items():
        if name == "index.html":
            continue
        data, origin = get(url + "/" + name)
        # Pre-manifest Controllers looked up hashed assets in previous first,
        # even when restoring the embedded page. Keep their entry-only check.
        legacy_reset = not release and digest is None and source == "embedded" and origin == "previous"
        if (not data or (origin != source and not legacy_reset) or (digest and hashlib.sha256(data).hexdigest() != digest)
                or (release and data != (release / name).read_bytes())):
            raise ValueError(f"资源校验失败 {name}")
        if name == VITE_MANIFEST:
            check_outputs(data, files)
    return source


def start(url, image):
    subprocess.run(["docker", "compose", "up", "-d", "--no-deps", "--pull", "never", "controller"], check=True)
    for attempt in range(20):
        try:
            cid = compose("ps", "-q", "controller")
            if not cid or running_image(cid) != image:
                raise ValueError("运行中的镜像与目标版本不一致")
            check(url)
            return
        except (OSError, ValueError, KeyError, subprocess.CalledProcessError):
            if attempt == 19:
                raise
            time.sleep(1)


def running_image(cid):
    return subprocess.check_output(["docker", "inspect", "-f", "{{.Config.Image}}", cid], text=True).strip()


def save_config(path, content, validate=False):
    # 从创建起只允许部署用户读取，包括升级回滚时使用的备份。
    file = tempfile.NamedTemporaryFile(dir=".", prefix=".update-", mode="w", delete=False)
    staged = Path(file.name)
    try:
        with file:
            file.write(content)
            file.flush()
            os.fsync(file.fileno())
        if validate:
            compose("--env-file", str(staged), "config", "--quiet")
        staged.replace(path)
    finally:
        staged.unlink(missing_ok=True)


def workspace_config(old):
    keys = ("COMPOSE_FILE", "LABHERD_DB_ADMIN_PASSWORD", "LABHERD_DB_PASSWORD")
    for key in keys:
        if key in os.environ or re.search(rf"^\s*(?:export\s+)?{key}\s*[=:]", old, re.M):
            raise ValueError(f"{key} 已设置，请保留原配置和数据库密码")
    if ENV.is_symlink():
        raise ValueError("请在实际 .env 文件所在目录手动配置工作区")
    config = (old.rstrip("\n") + "\n\nCOMPOSE_FILE=compose.yaml:workspace.yaml\n"
              f"LABHERD_DB_ADMIN_PASSWORD={secrets.token_hex(32)}\n"
              f"LABHERD_DB_PASSWORD={secrets.token_hex(32)}\n")
    save_config(ENV, config, validate=True)
    print("工作区配置已写入 .env，尚未启动数据库或重建 Controller")


def upgrade(args, old, url, image):
    if not VERSION.fullmatch(args.version):
        raise ValueError("请指定具体版本，例如 v0.1.0-rc.5")
    cid = compose("ps", "-q", "controller")
    if not cid or running_image(cid) != image:
        raise ValueError("当前容器未运行或与 .env 版本不符，请先核对 docker compose ps")
    target = image.rsplit(":", 1)[0] + ":" + args.version
    if target == image:
        check(url)
        print(f"Controller 已运行 {args.version}，无需更新")
        return
    if not args.local:
        subprocess.run(["docker", "compose", "pull", "controller"], check=True,
                       env=dict(os.environ, LABHERD_VERSION=args.version))
    # 确认原镜像还在本地，网络不可用时也能回滚。
    subprocess.run(["docker", "image", "inspect", image, target], check=True, stdout=subprocess.DEVNULL)
    Path("web").mkdir(exist_ok=True)
    backup = Path(".update-backup")
    save_config(backup, old)
    save_config(ENV, SETTING.sub("LABHERD_VERSION=" + args.version, old))
    try:
        start(url, target)
    except BaseException:
        print("升级失败，正在恢复原配置和镜像", file=sys.stderr)
        backup.replace(ENV)
        start(url, image)
        print("已回滚 Controller", file=sys.stderr)
        raise
    print(f"Controller 已更新至 {args.version}，节点 API 和网页资源检查通过")


def pack():
    dist = DEPLOY.parent / "web/dist"
    verify_build(dist)
    # 完成打包后再发送，接收端用 ZIP 目录和 CRC 检测截断。
    data = io.BytesIO()
    with ZipFile(data, "w", ZIP_DEFLATED) as archive:
        for path in sorted(dist.rglob("*")):
            if path.is_symlink():
                raise ValueError(f"拒绝打包符号链接 {path}")
            if path.is_file():
                archive.write(path, path.relative_to(dist))
    sys.stdout.buffer.write(data.getvalue())
    sys.stdout.buffer.flush()


def unpack(folder):
    with ZipFile(io.BytesIO(sys.stdin.buffer.read())) as archive:
        names = archive.namelist()
        if len(names) != len(set(names)) or MANIFEST not in names:
            raise ValueError("网页更新包缺少文件清单或包含重名文件，请使用新版脚本重新构建")
        for name in names:
            if not valid_file(name):
                raise ValueError(f"不支持的网页文件 {name}")
        archive.extractall(folder)
    verify_build(folder)
    for path in [folder, *folder.rglob("*")]:
        path.chmod(0o755 if path.is_dir() else 0o644)


def point(link, target):
    if target is None:
        if link.is_symlink():
            link.unlink()
        return
    temp = link.with_name(".next")
    temp.unlink(missing_ok=True)
    temp.symlink_to(target)
    temp.replace(link)


def web(command, base, url, image):
    if running_image(compose("ps", "-q", "controller")) != image:
        raise ValueError("运行版本与 .env 不一致")
    if get(url + "/")[1] not in ("current", "embedded"):
        raise ValueError("请先升级 Controller 并启用新版 compose.yaml")
    base.mkdir(parents=True, exist_ok=True)
    base.chmod(0o755)
    current, previous = base / "current", base / "previous"
    old = os.readlink(current) if current.is_symlink() else None
    last = os.readlink(previous) if previous.is_symlink() else None
    if command == "web-reset" and old is None:
        print("当前已使用内嵌页面")
        return
    target = last if command == "web-rollback" else None
    if target:
        if Path(target).name != target or target in (".", "..") or (base / target).is_symlink():
            raise ValueError("网页回滚目录无效")
        folder = base / target
        html = (folder / "index.html").read_bytes()
        if (folder / MANIFEST).exists() or (folder / VITE_MANIFEST).exists() or MANIFEST.encode() in html:
            verify_build(folder)
        else:
            assets(html)
    if command == "web-install":
        folder = Path(tempfile.mkdtemp(prefix="release-", dir=base))
        try:
            unpack(folder)
        except BaseException:
            shutil.rmtree(folder)
            raise
        target = folder.name
    try:
        point(previous, old)
        point(current, target)
        source = check(url, base / target if target else None)
        if not target and source != "embedded":
            raise ValueError("未切回内嵌页面")
    except BaseException:
        point(current, old)
        point(previous, last)
        if command == "web-install":
            shutil.rmtree(folder)
        print("网页更新失败，已恢复原指向", file=sys.stderr)
        raise
    # 只回收被替换掉的上上版，保留当前版和上一版供回滚。
    if last and last not in (target, old) and re.fullmatch(r"release-[a-z0-9_]{8}", last):
        shutil.rmtree(base / last, ignore_errors=True)
    print(f"网页已切换至 {target or '内嵌版本'}，刷新浏览器即可")


def main():
    parser = argparse.ArgumentParser(prog="./update.sh", description="组件更新。开发机用 ./update.sh web 用户@主机 [远端目录]，Agent 用 ./update.sh agent 版本 [-K]")
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("workspace-config", help="首次启用工作区时生成本机 .env 配置，不启动服务")
    commands.add_parser("workspace-check", help="检查当前工作区的配置、数据库迁移和试写")
    controller = commands.add_parser("controller", help="按版本升级或回退 Controller")
    controller.add_argument("version")
    controller.add_argument("--local", action="store_true", help="使用已加载的本地镜像")
    commands.add_parser("web-rollback", help="切回上一个网页版本")
    commands.add_parser("web-reset", help="恢复镜像内嵌网页")
    commands.add_parser("web-install", help="从标准输入接收网页压缩包")
    commands.add_parser("web-pack", help="将 web/dist 打包到标准输出")
    args = parser.parse_args()
    if args.command == "web-pack":
        pack()
        return
    os.chdir(DEPLOY / "compose")
    with open(".update-lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        old = ENV.read_text()
        versions = SETTING.findall(old)
        if len(versions) != 1 or not VERSION.fullmatch(versions[0]):
            raise ValueError("请在 .env 中设置唯一的 LABHERD_VERSION=vX.Y.Z，可带预发布后缀")
        os.environ.pop("LABHERD_VERSION", None)
        if args.command == "workspace-config":
            workspace_config(old)
            return
        url, image, database_url = endpoint()
        if not image.endswith(":" + versions[0]):
            raise ValueError("Compose 镜像与 .env 不一致")
        if args.command == "controller":
            upgrade(args, old, url, image)
            # Optional workspace failures must not roll back working monitoring.
            if database_url:
                try:
                    workspace_check(url, database_url)
                except (OSError, ValueError, KeyError) as exc:
                    raise SystemExit(f"监控检查通过，已保留当前 Controller。个人工作区检查失败，{exc}") from exc
        elif args.command == "workspace-check":
            workspace_check(url, database_url)
        else:
            web(args.command, Path("web") / versions[0], url, image)


if __name__ == "__main__":
    try:
        main()
    except BrokenPipeError:
        sys.exit("网页传输中断，请检查 SSH 和接收端输出")
    except (OSError, ValueError, KeyError, BadZipFile, subprocess.CalledProcessError) as exc:
        sys.exit(f"更新失败: {exc}")
