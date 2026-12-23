"""One-shot Linux probe sent on stdin. All paths and targets come from personal configuration."""

import contextlib
import csv
import errno
import json
import os
import pwd
import re
import secrets
import shutil
import subprocess


def check(status, message):
    return dict(status=status, message=message)


class StorageError(OSError):
    def __init__(self, code, message):
        super().__init__(message)
        self.code = code


DISK_ERRORS = {
    errno.ENOSPC: "no_space", errno.EDQUOT: "quota_exceeded",
    errno.EROFS: "read_only", errno.EACCES: "permission_denied",
    errno.EPERM: "permission_denied", errno.EIO: "io_error",
    errno.ELOOP: "unsafe_path", errno.ENOTDIR: "unsafe_path",
    errno.ENOENT: "missing_path", errno.ESTALE: "mount_changed",
}


def command(argv, seconds=5):
    env = dict(os.environ, LC_ALL="C")
    for key in ("DOCKER_CONTEXT", "DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"):
        env.pop(key, None)
    try:
        result = subprocess.run(argv, timeout=seconds, stdin=subprocess.DEVNULL,
                                capture_output=True, encoding="utf-8", errors="replace",
                                env=env)
    except subprocess.TimeoutExpired:
        return False, "执行超时"
    except OSError as exc:
        return False, str(exc)
    if result.returncode:
        return False, (result.stderr or result.stdout or "命令失败").strip()[:400]
    return True, result.stdout.strip()


def mount_id(fd):
    with open("/proc/self/fdinfo/" + str(fd), encoding="ascii") as info:
        for line in info:
            if line.startswith("mnt_id:"):
                return line.split()[1]
    raise StorageError("mount_changed", "无法核实挂载点")


def mount_path(fd):
    key = mount_id(fd)
    with open("/proc/self/mountinfo", encoding="utf-8", errors="replace") as info:
        for line in info:
            fields = line.split()
            if fields[0] == key:
                return re.sub(r"\\([0-7]{3})", lambda m: chr(int(m[1], 8)), fields[4])
    raise StorageError("mount_changed", "挂载点已变更")


def remove_created(parent, name, child):
    try:
        if not os.path.samestat(os.stat(name, dir_fd=parent, follow_symlinks=False), os.fstat(child)):
            raise OSError("临时目录已变更，跳过清理")
        os.rmdir(name, dir_fd=parent)
    except OSError as exc:
        raise StorageError("cleanup_failed", f"未能清理目录 {name!r}，请核实残留。{exc}") from exc


@contextlib.contextmanager
def directory(path, mount, create, previous=None, *, keep=False):
    # 逐级保持目录描述符，拒绝符号链接和嵌套挂载。只回收本次创建、仍为空的目录。
    flags = os.O_DIRECTORY | os.O_NOFOLLOW | os.O_PATH
    with contextlib.ExitStack() as stack:
        fd = os.open("/", flags)
        stack.callback(os.close, fd)
        for part in mount.strip("/").split("/") if mount != "/" else []:
            fd = os.open(part, flags, dir_fd=fd)
            stack.callback(os.close, fd)
        if mount_path(fd) != mount:
            raise StorageError("mount_changed", "预期挂载点未挂载，拒绝回落到其他盘")
        expected = mount_id(fd)
        if previous is not None and previous != expected:
            raise StorageError("mount_changed", "检查期间挂载点已变更")
        partial = False
        for part in os.path.relpath(path, mount).split("/"):
            parent = fd
            created = False
            try:
                fd = os.open(part, flags, dir_fd=parent)
            except FileNotFoundError:
                if not create:
                    partial = True
                    break
                try:
                    os.mkdir(part, 0o700, dir_fd=parent)
                    created = True
                except FileExistsError:
                    # Another confirmed run may have initialized this parent.
                    # Reopen with the same no-link and mount checks below.
                    pass
                fd = os.open(part, flags, dir_fd=parent)
            stack.callback(os.close, fd)
            if created and not keep:
                stack.callback(remove_created, parent, part, fd)
            if mount_id(fd) != expected:
                raise StorageError("mount_changed", "实际挂载点与配置不符")
        yield fd, partial


PROBE_BYTES = 4096


def write_test(fd):
    name = ".labherd-probe-" + secrets.token_hex(12)
    os.mkdir(name, 0o700, dir_fd=fd)
    tmp = os.open(name, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_PATH, dir_fd=fd)
    try:
        filename = "part"
        data = secrets.token_bytes(PROBE_BYTES)
        handle = os.open(filename, os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=tmp)
        try:
            if os.write(handle, data) != len(data):
                raise StorageError("short_write", "临时文件写入不完整")
            os.fsync(handle)
            os.rename("part", "done", src_dir_fd=tmp, dst_dir_fd=tmp)
            filename = "done"
            if os.pread(handle, len(data), 0) != data:
                raise StorageError("io_error", "临时文件读回校验失败")
        finally:
            try:
                os.close(handle)
            finally:
                os.unlink(filename, dir_fd=tmp)
    finally:
        try:
            remove_created(fd, name, tmp)
        finally:
            os.close(tmp)


def space_check(fd, result, need, write):
    stats = os.fstatvfs(fd)
    unit = stats.f_frsize or stats.f_bsize
    if unit <= 0 or stats.f_bavail > stats.f_blocks:
        raise StorageError("io_error", "文件系统容量无效")
    available = unit * max(0, stats.f_bavail)
    budget = result.get("budget", {})
    space = max(0, available - result["reserve_bytes"] - budget.get("committed_bytes", 0))
    usable = min(space, budget.get("quota_remaining_bytes", space),
                 result.get("max_write_bytes", space))
    result.update(device=os.fstat(fd).st_dev, mount_id=mount_id(fd), available_bytes=available, usable_bytes=usable)
    if stats.f_files:
        result["available_inodes"] = max(0, stats.f_favail)
    if stats.f_flag & os.ST_RDONLY:
        raise StorageError("read_only", "文件系统只读")
    if not os.access(".", os.W_OK | os.X_OK, dir_fd=fd):
        raise StorageError("permission_denied", "当前账号不可写")
    if stats.f_files and stats.f_favail <= 0:
        raise StorageError("no_inodes", "无可用 inode")
    required = max(need, PROBE_BYTES if write else 1)
    if usable < required:
        result["shortfall_bytes"] = required - usable
        if space < required:
            raise StorageError("no_space", "扣除预留和已承诺空间后不足")
        if budget.get("quota_remaining_bytes", required) < required:
            raise StorageError("quota_exceeded", "剩余配额不足")
        raise StorageError("limit_exceeded", "超过目录单次写入上限")


def inspect_storage(root, need, write):
    result = dict(root)
    try:
        if root.get("budget", {}).get("unavailable"):
            raise StorageError("budget_unavailable", "无法核实配额或已承诺空间，跳过该目录")
        with directory(root["path"], root["mount"], False) as (fd, partial):
            space_check(fd, result, need, write)
            if not write:
                note = "父目录可写，工作目录待创建" if partial else "访问权限通过"
                return dict(result, **check("unknown", note + "，未实测写入"))
            original = mount_id(fd)
            with directory(root["path"], root["mount"], True, original) as (child, _):
                space_check(child, result, need, True)
                write_test(child)
            # 临时文件清理后，重新按原路径核实挂载和余量，避免沿用试写前的数据。
            with directory(root["path"], root["mount"], False, original) as (current, _):
                space_check(current, result, need, True)
        result.update(check("pass", "写入、同步、改名、校验和清理通过"))
    except OSError as exc:
        result["code"] = getattr(exc, "code", DISK_ERRORS.get(exc.errno, "io_error"))
        if "shortfall_bytes" not in result:
            result["usable_bytes"] = 0
        result.update(check("fail", str(exc)))
    return result


def host_gpu(expected):
    ok, output = command(["nvidia-smi", "--query-gpu=index,uuid,driver_version,compute_cap",
                          "--format=csv,noheader,nounits"])
    if not ok:
        return [], check("fail", output)
    devices = []
    for row in csv.reader(output.splitlines(), skipinitialspace=True):
        if len(row) != 4 or not row[0].isdigit() or not re.fullmatch(r"GPU-[0-9a-fA-F-]+", row[1]):
            return [], check("fail", "无法解析 nvidia-smi")
        devices.append(dict(index=int(row[0]), uuid=row[1], driver=row[2], compute_cap=row[3]))
    if not devices:
        return [], check("fail", "宿主机未发现 GPU")
    if not expected:
        return devices, check("unknown", "缺少可核对的监控设备清单")
    actual = {str(d["index"]): d["uuid"] for d in devices}
    if actual != expected or len(set(actual.values())) != len(devices):
        return devices, check("fail", "GPU 序号或 UUID 与监控不符，请检查节点映射")
    return devices, check("pass", "宿主机 GPU 序号和 UUID 均与监控一致")


# 固定到当前宿主机的 Docker socket，避免意外使用个人配置中的远端 daemon。
DOCKER = ["docker", "--host", "unix:///var/run/docker.sock"]


def docker_access():
    if not shutil.which("docker"):
        return check("fail", "未找到 docker，请检查安装和 PATH")
    # 某些 Docker 版本的 info --format 在 socket 拒绝访问时仍以 0 退出。
    ok, output = command(DOCKER + ["version", "--format", "{{.Server.Version}}"])
    if not ok or not re.fullmatch(r"[0-9]+\.[0-9]+[.a-zA-Z0-9+~-]*", output):
        if "permission denied" in output.lower():
            return check("fail", "当前账号无本机 Docker 访问权限，请核对授权及登录会话")
        return check("fail", output or "Docker 未返回有效的服务端版本")
    return check("pass", "本机 Docker " + output)


def container_gpu(device, image):
    name = "labherd-doctor-" + secrets.token_hex(12)
    args = DOCKER + ["run", "--rm", "--name", name, "--pull=never", "--network=none",
                     "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
                     "--user", "%d:%d" % (os.geteuid(), os.getegid()),
                     "--gpus", "device=" + device["uuid"], "--entrypoint", "nvidia-smi",
                     image, "--query-gpu=uuid", "--format=csv,noheader"]
    ok, output = command(args, 12)
    if not ok:
        if output == "执行超时":
            cleaned, detail = command(DOCKER + ["rm", "-f", name])
            if not cleaned and "No such container" not in detail:
                return check("fail", "超时，请检查临时容器 " + name + " 是否已清理")
        if "no known GPU vendor" in output or "could not select device driver" in output:
            return check("fail", "请核对 NVIDIA Container Toolkit 和 Docker GPU 配置。"
                         + output.splitlines()[0])
        return check("fail", output)
    if output != device["uuid"]:
        return check("fail", "容器应只看到指定的一张 GPU")
    return check("pass", "容器仅看到指定 GPU")


def probe(req):
    account = pwd.getpwuid(os.geteuid()).pw_name
    if req.get("account") and account != req["account"]:
        return dict(account=account)
    devices, gpu = host_gpu(req["expected"])
    verified = gpu["status"] == "pass"
    docker = docker_access()
    rsync = shutil.which("rsync")
    toolkit = shutil.which("nvidia-ctk")
    result = dict(account=account, uid=os.geteuid(), gid=os.getegid(), gpu=gpu, devices=devices, docker=docker,
                  rsync=check("pass", rsync) if rsync else check("fail", "未找到 rsync"),
                  toolkit=check("pass", toolkit) if toolkit else check("unknown", "未找到 nvidia-ctk"),
                  storage=[inspect_storage(r, req["need"], req["write"] and verified)
                           for r in req["storage"] or []])
    for d in devices:
        if not req["image"] or req["gpu"] not in (-1, d["index"]):
            d["container"] = check("unknown", "未请求容器测试")
        elif not verified or docker["status"] != "pass":
            d["container"] = check("unknown", "设备未核实或 Docker 不可访问")
        else:
            d["container"] = container_gpu(d, req["image"])
    return result
