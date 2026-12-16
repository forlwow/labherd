"""LabHerd Linux 部署机上的组件升级与回滚。仅依赖 Python 3 标准库。"""

import argparse
import fcntl
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time
from urllib.request import build_opener, ProxyHandler
from zipfile import ZipFile, ZIP_DEFLATED, BadZipFile

DEPLOY = Path(__file__).resolve().parent
ENV = Path(".env")
VERSION = re.compile(r"v\d+\.\d+\.\d+(?:-[a-zA-Z0-9.-]+)?")
SETTING = re.compile(r"^LABHERD_VERSION=([^\s#]+)", re.M)
HTTP = build_opener(ProxyHandler({}))


def compose(*args):
    return subprocess.check_output(["docker", "compose", *args], text=True).strip()


def endpoint():
    service = json.loads(compose("config", "--format", "json"))["services"]["controller"]
    address = next(arg.split("=", 1)[1] for arg in service["command"] if arg.startswith("-http-listen="))
    host, port = address.rsplit(":", 1)
    if host in ("", "0.0.0.0", "[::]"):
        host = "127.0.0.1"
    return f"http://{host}:{int(port)}", service["image"]


def get(url):
    with HTTP.open(url, timeout=3) as response:
        return response.read(), response.headers.get("X-LabHerd-Web")


def assets(html):
    paths = re.findall(r'(?:src|href)="(/assets/[\w./-]+)"', html.decode())
    if not any(p.endswith(".js") for p in paths) or any(".." in p for p in paths):
        raise ValueError("缺少有效的网页入口脚本")
    return paths


def check(url, release=None):
    if not isinstance(json.loads(get(url + "/api/v1/nodes")[0])["nodes"], list):
        raise ValueError("节点 API 不可用")
    html, source = get(url + "/")
    if release and (source != "current" or html != (release / "index.html").read_bytes()):
        raise ValueError("线上页面与目标构建不一致")
    for path in assets(html):
        data, origin = get(url + path)
        if not data or (release and (origin != "current" or data != (release / path[1:]).read_bytes())):
            raise ValueError(f"资源校验失败 {path}")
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
    staged = Path(".update-env")
    shutil.copy2(ENV, backup)
    shutil.copy2(ENV, staged)
    staged.write_text(SETTING.sub("LABHERD_VERSION=" + args.version, old))
    try:
        staged.replace(ENV)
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
        for name in archive.namelist():
            if not re.fullmatch(r"(?:assets/)?[\w.-]+", name) or name.startswith(".") or ".." in name:
                raise ValueError(f"不支持的网页文件 {name}")
        archive.extractall(folder)
    for path in assets((folder / "index.html").read_bytes()):
        if not (folder / path[1:]).stat().st_size:
            raise ValueError(f"缺少资源 {path}")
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
        url, image = endpoint()
        if not image.endswith(":" + versions[0]):
            raise ValueError("Compose 镜像与 .env 不一致")
        if args.command == "controller":
            upgrade(args, old, url, image)
        else:
            web(args.command, Path("web") / versions[0], url, image)


if __name__ == "__main__":
    try:
        main()
    except BrokenPipeError:
        sys.exit("网页传输中断，请检查 SSH 和接收端输出")
    except (OSError, ValueError, KeyError, BadZipFile, subprocess.CalledProcessError) as exc:
        sys.exit(f"更新失败: {exc}")
