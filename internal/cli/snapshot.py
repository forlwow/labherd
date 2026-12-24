"""Snapshot receiver. Runs alongside probe.py on the target. Never interpret project commands."""

import fcntl
import hashlib
import stat
import sys
import tempfile


def canonical(data):
    return json.dumps(data, sort_keys=True, separators=(",", ":")).encode("ascii")


def fingerprint(data):
    return hashlib.sha256(canonical(data)).hexdigest()


def plain_fd(parent, name):
    handle = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=parent)
    if not stat.S_ISREG(os.fstat(handle).st_mode):
        os.close(handle)
        raise ValueError("源码文件类型已变化")
    return handle


def manifest(folder, exclude=None, stage=None, flush=False):
    """Walk without following links. A local private staging tree fixes bytes during transfer."""
    if flush:
        with replica_sync() as sync:
            return _manifest(folder, exclude, stage, sync)
    return _manifest(folder, exclude, stage, None)


def _manifest(folder, exclude, stage, sync):
    def fail(exc):
        raise exc

    entries = {}
    root_mount = mount_id(folder)
    for here, dirs, files, fd in os.fwalk(".", dir_fd=folder, follow_symlinks=False, onerror=fail):
        if mount_id(fd) != root_mount:
            raise ValueError("快照内出现其他挂载点，请排除数据目录")
        prefix = "" if here == "." else here[2:] + "/"
        for name in dirs[:]:
            rel = prefix + name
            if exclude and exclude(rel):
                dirs.remove(name)
            elif os.path.islink("/proc/self/fd/%d/%s" % (fd, name)):
                if not exclude:
                    raise ValueError("历史快照出现符号链接")
                dirs.remove(name)
        for name in files:
            rel = prefix + name
            if exclude and exclude(rel):
                continue
            info = os.stat(name, dir_fd=fd, follow_symlinks=False)
            if not stat.S_ISREG(info.st_mode):
                if not exclude:
                    raise ValueError("快照出现非普通文件")
                continue
            if not rel.isprintable() or len(entries) >= 200000:
                raise ValueError("源码包含控制字符或文件数超过 20 万")
            with contextlib.ExitStack() as stack:
                src = stack.enter_context(os.fdopen(plain_fd(fd, name), "rb"))
                if not os.path.samestat(os.fstat(src.fileno()), info) or mount_id(src.fileno()) != root_mount:
                    raise ValueError("源码文件或挂载已改变")
                mode = 0o700 if info.st_mode & 0o111 else 0o600
                if stage:
                    dest = os.path.join(stage, rel)
                    os.makedirs(os.path.dirname(dest), 0o700, exist_ok=True)
                    outfile = stack.enter_context(open(dest, "xb"))
                    os.fchmod(outfile.fileno(), mode)
                h = hashlib.sha256()
                size = 0
                while True:
                    block = src.read(1024 * 1024)
                    if not block:
                        break
                    h.update(block)
                    size += len(block)
                    if stage:
                        outfile.write(block)
                if sync:
                    sync(src.fileno(), size)
                entries[rel] = [size, h.hexdigest(), mode]
    return entries


def open_folder(parent, name):
    child = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
    if mount_id(child) != mount_id(parent):
        os.close(child)
        raise StorageError("mount_changed", "快照目录出现额外挂载")
    return child


def baseline():
    try:
        with os.fdopen(plain_fd(None, "current"), "rb") as f:
            name = f.read(64).decode("ascii")
    except FileNotFoundError:
        return "", {}
    if not re.fullmatch("[a-f0-9-]{36}", name):
        raise ValueError("快照索引无效")
    parent = os.open(".", os.O_DIRECTORY | os.O_RDONLY)
    try:
        fd = open_folder(parent, name)
    finally:
        os.close(parent)
    try:
        return name, manifest(fd)
    finally:
        os.close(fd)


def receive(req, server_args=None):
    os.umask(0o077)
    root = req["root"]
    if pwd.getpwuid(os.geteuid()).pw_name != req["account"]:
        raise ValueError("远端账号不符")
    project, job = req["project"], req["job"]
    if not all(re.fullmatch("[0-9a-f-]{36}", x) for x in (job, project)):
        raise ValueError("无效快照标识")
    action = req["op"]
    path = os.path.join(root["path"], ".labherd", "snapshots", project)
    with directory(path, root["mount"], action == "receive", req["mount_id"], keep=True) as (fd, partial):
        if os.fstat(fd).st_dev != req["device"]:
            raise ValueError("目标盘设备已变化")
        if action == "inspect" and partial:
            return ["", {}]
        if partial or os.fstat(fd).st_uid != os.geteuid() or os.fstat(fd).st_mode & 0o077:
            raise ValueError("目标快照目录不是当前账号的私有目录")
        os.fchdir(fd)
        if action == "inspect":
            return baseline()
        if action == "location":
            if current(fd) != req["copy"] and not req.get("run_digest"):
                raise ValueError("同步后快照已变化，请重新盘点")
            loc, _ = observe_copy(req, fd, req["copy"], req["asset"])
            return loc
        if not re.fullmatch("[0-9a-f]{32}", req["nonce"]):
            raise ValueError("暂存标识无效")
        pending = ".incoming-" + req["nonce"]
        if action == "clean":
            if os.path.isdir(pending):
                shutil.rmtree(pending)
            return {}
        if action == "receive":
            space_check(fd, dict(root), req["size"], False)
            os.mkdir(pending, 0o700)
            os.fchdir(open_folder(fd, pending))
            if server_args is not None:
                if not server_args or server_args[0] != "--server" or server_args[-1] != "./":
                    raise ValueError("无效的 rsync 请求")
                os.execvp("rsync", ["rsync", *server_args])
            return {}
        if action != "publish":
            raise ValueError("不支持的快照操作")
        # Two runs can publish on different GPUs at the same time.
        lockfd = open_folder(fd, ".")
        with contextlib.ExitStack() as lock:
            lock.callback(os.close, lockfd)
            fcntl.flock(lockfd, fcntl.LOCK_EX)
            return publish(req, lockfd, path, pending, job)


def publish(req, fd, path, pending, job):
    previous, entries = baseline()
    identical = req.get("run_digest") == req["expected"] and fingerprint(entries) == req["expected"]
    if not identical and fingerprint([previous, entries]) != req["base"]:
        raise ValueError("目标快照已变化，请重新预览")
    incoming = open_folder(fd, pending)
    try:
        if fingerprint(manifest(incoming, flush=True)) != req["expected"]:
            raise ValueError("目标快照校验失败")
    finally:
        os.close(incoming)
    if os.path.lexists(job):
        raise ValueError("快照已存在")
    if identical:
        # Preserve the existing baseline and publish only the pinned copy.
        os.rename(pending, job)
        os.fsync(fd)
        return {"snapshot": os.path.join(path, job)}
    tmp = ".current-" + req["nonce"]
    try:
        with open(tmp, "x", encoding="ascii") as f:
            f.write(job)
            f.flush()
            os.fsync(f.fileno())
        os.rename(pending, job)
        os.replace(tmp, "current")
        os.fsync(fd)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)
    return {"snapshot": os.path.join(path, job)}
