"""Single endpoint for a storage operation. Opens everything relative to pinned directories."""

import signal
import time
import uuid

CHUNK = 1024 * 1024
SYNC_WORKERS = 32
SYNC_BATCH_FILES = 128
SYNC_BATCH_BYTES = 32 * CHUNK


def progress(stage, done=0, total=0, files=0, count=0, **metrics):
    # Never put progress in the payload stream or include filenames.
    print("LH-PROGRESS", json.dumps(dict(stage=stage, bytes=done, total_bytes=total,
                                         files=files, total_files=count, **metrics)), file=sys.stderr, flush=True)


class CopyProgress:
    def __init__(self, loc):
        self.total, self.count = loc["bytes"], loc.get("files", 0)
        self.done = self.files = self.last = 0
        self.update()

    def update(self, size=0, files=0):
        self.done += size
        if self.count:
            self.files += files
        now = time.monotonic()
        if now - self.last >= 0.5:
            self.last = now
            progress("transfer", self.done, self.total, self.files, self.count)


def checked_id(value):
    if str(uuid.UUID(value)) != value:
        raise ValueError("无效的资源标识")
    return value


def checked_name(name):
    if not name or name in (".", "..") or "/" in name or "\0" in name:
        raise ValueError("文件名无效")
    return name


def private(fd):
    st = os.fstat(fd)
    if st.st_uid != os.geteuid() or st.st_mode & 0o077:
        raise ValueError("托管目录不属于当前账号或权限过宽")


def read_line(stream):
    line = stream.readline(65537)
    if not line.endswith(b"\n") or len(line) > 65536:
        raise ValueError("传输中断或文件头无效")
    return json.loads(line)


def link_target(value, depth):
    if value.startswith("/"):
        raise ValueError("副本不接受绝对符号链接")
    # A previous component may itself be a symlink to an ancestor. Counting
    # it as an extra directory would allow a subsequent '..' to escape.
    descended = False
    for part in value.split("/"):
        if part == "..":
            if descended or depth == 0:
                raise ValueError("符号链接可能指向资源外部")
            depth -= 1
        elif part not in ("", "."):
            descended = True
    return value


class Tree:
    """Scanning reads metadata only. Transfer and readback hash the same framed byte stream."""
    def __init__(self, stream=None, verify=False):
        self.stream = stream
        self.version = hashlib.sha256()
        self.content = hashlib.sha256() if stream or verify else None
        self.size = self.files = self.allocated = 0

    def send(self, data):
        if self.content:
            self.content.update(data)
            if self.stream:
                self.stream.write(data)

    def walk(self, parent, name, depth=0):
        st = os.stat(name, dir_fd=parent, follow_symlinks=False)
        # The pinned snapshot root is renamed for cleanup. Its ctime changes
        # even on a pure rename. Keep the inode, mode, mtime and all child stats.
        ctime = 0 if not depth and name == "." else st.st_ctime_ns
        self.version.update(canonical([name, st.st_dev, st.st_ino, st.st_mode,
                                       st.st_size, st.st_mtime_ns, ctime]))
        label = name if depth else "data"
        if stat.S_ISDIR(st.st_mode):
            fd = open_folder(parent, name)
            try:
                if not os.path.samestat(os.fstat(fd), st):
                    raise ValueError("目录已变化")
                self.send(canonical(["dir", label]) + b"\n")
                for child in sorted(os.listdir(fd)):
                    self.walk(fd, child, depth + 1)
                self.send(b'["end"]\n')
            finally:
                os.close(fd)
        elif stat.S_ISREG(st.st_mode):
            if not depth:
                fd = os.open(name, os.O_PATH | os.O_NOFOLLOW, dir_fd=parent)
                try:
                    if mount_id(fd) != mount_id(parent):
                        raise ValueError("文件挂载已变化")
                finally:
                    os.close(fd)
            self.size += st.st_size
            self.allocated += min(st.st_size, st.st_blocks * 512)
            self.files += 1
            if self.content:
                self.send(canonical(["file", label, st.st_size, bool(st.st_mode & 0o111)]) + b"\n")
                with os.fdopen(plain_fd(parent, name), "rb") as src:
                    if not os.path.samestat(st, os.fstat(src.fileno())) or mount_id(src.fileno()) != mount_id(parent):
                        raise ValueError("文件或挂载已变化")
                    remaining = st.st_size
                    while remaining:
                        block = src.read(min(remaining, CHUNK))
                        if not block:
                            raise ValueError("传输期间文件已变化")
                        remaining -= len(block)
                        self.send(block)
        elif depth and stat.S_ISLNK(st.st_mode):
            value = os.readlink(name, dir_fd=parent)
            self.version.update(canonical(value))
            self.files += 1
            if self.content:
                self.send(canonical(["link", label, link_target(value, depth - 1)]) + b"\n")
        else:
            raise ValueError("不支持的文件类型或原件路径为符号链接")
        return self


@contextlib.contextmanager
def replica_sync():
    """Keep the original write handles alive until every fsync has completed."""
    from concurrent.futures import ThreadPoolExecutor
    import resource

    # Two batches share at most a quarter of the descriptor budget. Leave
    # room for the pinned parent chain, source pipe and diagnostics.
    soft, _ = resource.getrlimit(resource.RLIMIT_NOFILE)
    limit = SYNC_BATCH_FILES if soft == resource.RLIM_INFINITY else min(SYNC_BATCH_FILES, max(1, soft // 8))
    # On cancellation or a worker error, join the pool before releasing any
    # descriptors. A late fsync must never see a recycled descriptor number.
    with contextlib.ExitStack() as current, contextlib.ExitStack() as previous, \
            ThreadPoolExecutor(max_workers=SYNC_WORKERS) as pool:
        pending, jobs = [], []
        total = 0

        def finish():
            for job in jobs:
                job.result()
            previous.close()
            jobs.clear()

        def enqueue(fd, size=0):
            nonlocal total, current, previous
            # dup shares the open file description, including writeback errors.
            saved = os.dup(fd)
            current.callback(os.close, saved)
            pending.append(saved)
            total += size
            if len(pending) >= limit or total >= SYNC_BATCH_BYTES:
                # Overlap one batch of fsyncs with receiving the next one.
                finish()
                jobs.extend(pool.submit(os.fsync, f) for f in pending)
                previous, current = current, previous
                pending.clear()
                total = 0

        yield enqueue
        finish()
        if len(pending) == 1:
            os.fsync(pending[0])
        elif pending:
            list(pool.map(os.fsync, pending))


def unpack(fd, record, limit, stats, sync, depth=0):
    kind, name, *rest = record
    checked_name(name)
    stream = sys.stdin.buffer
    if kind == "dir":
        os.mkdir(name, 0o700, dir_fd=fd)
        child = open_folder(fd, name)
        try:
            while (entry := read_line(stream)) != ["end"]:
                limit = unpack(child, entry, limit, stats, sync, depth+1)
            sync(child)
        finally:
            os.close(child)
    elif kind == "file":
        size, executable = rest
        if size < 0 or size > limit:
            raise ValueError("文件超出预览大小或写入预算")
        limit -= size
        flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW
        with os.fdopen(os.open(name, flags, 0o700 if executable else 0o600, dir_fd=fd), "wb") as dst:
            remaining = size
            while remaining:
                block = stream.read(min(remaining, CHUNK))
                if not block:
                    raise ValueError("文件传输中断")
                dst.write(block)
                stats.update(size=len(block))
                remaining -= len(block)
            dst.flush()
            sync(dst.fileno(), size)
        stats.update(files=1)
    elif depth and kind == "link":
        os.symlink(link_target(rest[0], depth - 1), name, dir_fd=fd)
        stats.update(files=1)
    else:
        raise ValueError("未知文件类型")
    return limit


def storage_path(req, code=None):
    base = os.path.join(req["root"]["path"], ".labherd")
    if code:
        return os.path.join(base, "snapshots", checked_id(code))
    return os.path.join(base, "copies", checked_id(req["owner"]))


@contextlib.contextmanager
def folder(req, code=None, create=False):
    path = storage_path(req, code)
    with directory(path, req["root"]["mount"], create, req["root"].get("mount_id"), keep=True) as (handle, partial):
        if partial:
            yield None
            return
        private(handle)
        fd = open_folder(handle, ".")
        try:
            yield fd
        finally:
            os.close(fd)


def current(fd):
    try:
        with os.fdopen(plain_fd(fd, "current"), "rb") as f:
            return checked_id(f.read(64).decode("ascii"))
    except FileNotFoundError:
        return ""


def location(req, asset, fd, name, path, copy="", active=False, stream=None):
    tree = Tree(stream, verify=req.get("verify_content", False)).walk(fd, name)
    version = fingerprint([tree.version.hexdigest(), mount_id(fd), asset])
    return dict(asset, node_id=req["node"], root=req["root"]["path"] if copy else "",
                path=path, mount=req["root"]["mount"], copy_id=copy, version=version,
                bytes=tree.size, files=tree.files, current=active), tree


def observe_copy(req, fd, key, code=None, stream=None):
    checked_id(key)
    child = open_folder(fd, key)
    try:
        return inspect_pinned(req, fd, key, child, code, stream)
    finally:
        os.close(child)


def inspect_pinned(req, fd, key, child, code, stream=None):
    base = os.path.join(storage_path(req, code and code["asset_id"]), key)
    private(child)
    if code:
        return location(req, code, child, ".", base, key, current(fd) == key, stream)
    with os.fdopen(plain_fd(child, "asset.json"), "rb") as meta:
        asset = read_line(meta)
        if meta.read(1) or mount_id(meta.fileno()) != mount_id(child):
            raise ValueError("副本元数据已变化")
        st = os.fstat(meta.fileno())
    if (not isinstance(asset, dict) or set(asset) != {"kind", "asset_id", "name", "source"}
            or not all(isinstance(v, str) and v for v in asset.values())
            or asset["kind"] not in ("environment", "dataset", "input", "output")):
        raise ValueError("副本元数据无效")
    if sorted(os.listdir(child)) != ["asset.json", "data"]:
        raise ValueError("托管目录含额外文件，拒绝操作")
    loc, tree = location(req, asset, child, "data", base + "/data", key, False, stream)
    parent = os.fstat(child)
    loc["version"] = fingerprint([loc["version"], parent.st_dev, parent.st_ino, parent.st_mtime_ns,
                                  st.st_dev, st.st_ino, st.st_ctime_ns])
    return loc, tree


def original(req, asset, stream=None):
    root = req["root"]
    path = root["path"]
    with directory(os.path.dirname(path), root["mount"], False) as (fd, partial):
        if partial:
            raise ValueError("原件目录不存在")
        return location(req, asset, fd, os.path.basename(path), path, stream=stream)


def scan(req):
    result, errors = [], []
    for origin, asset in req["origins"]:
        try:
            loc, _ = original(dict(req, root=origin), asset)
            result.append(loc)
        except (OSError, ValueError) as exc:
            errors.append(origin["path"] + " " + str(exc))
    for root in req["roots"]:
        item = dict(req, root=root)
        for code in [None, *req["code"]]:
            if code and root["uses"] and "code" not in root["uses"]:
                continue
            try:
                with folder(item, code and code["asset_id"]) as fd:
                    if fd is None:
                        continue
                    for key in sorted(os.listdir(fd)):
                        if key.startswith((".removing-", ".incoming-")):
                            errors.append(root["path"] + " 存在中断的暂存目录 " + key)
                            continue
                        if key == "current" or key.startswith("."):
                            continue
                        try:
                            loc, _ = observe_copy(item, fd, key, code)
                            result.append(loc)
                        except (ValueError, OSError, KeyError) as exc:
                            errors.append(root["path"] + " " + key + " " + str(exc))
            except (ValueError, OSError, KeyError) as exc:
                errors.append(root["path"] + " " + str(exc))
    return dict(locations=result, errors=errors)


def remove_tree(parent, name, pinned=None):
    """Unlink only the tree inside the checked private directory, without crossing mounts."""
    fd = open_folder(parent, name)
    try:
        if pinned is not None and not os.path.samestat(os.fstat(fd), os.fstat(pinned)):
            raise ValueError("待清理目录被替换，已停止清理")
        for child in os.listdir(fd):
            if stat.S_ISDIR(os.stat(child, dir_fd=fd, follow_symlinks=False).st_mode):
                remove_tree(fd, child)
            else:
                os.unlink(child, dir_fd=fd)
        if not os.path.samestat(os.fstat(fd), os.stat(name, dir_fd=parent, follow_symlinks=False)):
            raise ValueError("清理时目录已变化")
    finally:
        os.close(fd)
    os.rmdir(name, dir_fd=parent)


def send_or_clean(req, output=None):
    loc, asset = req["from"], req["asset"]
    key = loc.get("copy_id")
    stream = (output or sys.stdout.buffer) if req["op"] == "send" else None
    with contextlib.ExitStack() as stack:
        if key:
            code = asset if asset["kind"] == "code" else None
            fd = stack.enter_context(folder(req, code and code["asset_id"]))
            if fd is None:
                raise ValueError("托管目录不存在")
            child = open_folder(fd, checked_id(key))
            stack.callback(os.close, child)

            def observe(output=None):
                return inspect_pinned(req, fd, key, child, code, output)
        elif stream and asset["kind"] != "code":
            def observe(output=None):
                return original(req, asset, output)
        else:
            raise ValueError("不能清理或移动原件")
        actual, _ = observe()
        if (any(actual[k] != loc[k] for k in ("version", "path", "asset_id", "kind", "bytes", "mount"))
                or actual["current"] != loc.get("current", False)):
            raise ValueError("来源已变化，请重新盘点")
        if stream:
            # Preflight before sending a byte, then recheck before the trailer.
            sent, tree = observe(stream)
            latest, _ = observe()
            if sent != actual or latest != actual or (key and not os.path.samestat(
                    os.fstat(child), os.stat(key, dir_fd=fd, follow_symlinks=False))):
                raise ValueError("传输期间来源已变化")
            stream.write(canonical([tree.content.hexdigest()]) + b"\n")
            return
        # An interrupted recursive delete must never expose a partial copy as complete.
        trash = ".removing-" + secrets.token_hex(16)
        os.rename(key, trash, src_dir_fd=fd, dst_dir_fd=fd)
        try:
            moved = os.stat(trash, dir_fd=fd, follow_symlinks=False)
            if not os.path.samestat(os.fstat(child), moved) or observe()[0] != actual:
                raise ValueError("隔离前后副本已变化")
            if actual["current"]:
                if current(fd) != key:
                    raise ValueError("当前快照已变化")
                os.unlink("current", dir_fd=fd)
            remove_tree(fd, trash, child)
        except (ValueError, OSError) as exc:
            raise ValueError("清理中止，请核实隔离目录 " + trash + "。" + str(exc)) from exc
        os.fsync(fd)
        return {"removed": key}


@contextlib.contextmanager
def receive_signals():
    # The CLI cancels the entire helper process group. Let the recipient
    # unwind any partial writes, then finish publication or cleanup atomically.
    signals = (signal.SIGTERM, signal.SIGHUP)
    def protect():
        for sig in signals:
            signal.signal(sig, signal.SIG_IGN)
    def interrupt(signum, frame):
        protect()
        raise InterruptedError("副本接收已取消")
    previous = {sig: signal.signal(sig, interrupt) for sig in signals}
    try:
        yield protect
    finally:
        for sig, handler in previous.items():
            signal.signal(sig, handler)


def receive_copy(req):
    asset, key = req["asset"], checked_id(req["job"])
    code = asset["asset_id"] if asset["kind"] == "code" else None
    with folder(req, code, True) as fd, receive_signals() as protect:
        need = req["from"]["bytes"]
        space_check(fd, dict(req["root"]), need, False)
        pending = ".incoming-" + secrets.token_hex(16)
        os.mkdir(pending, 0o700, dir_fd=fd)
        stage = open_folder(fd, pending)
        try:
            stream = sys.stdin.buffer
            started = time.monotonic()
            header = read_line(stream)
            if header[1] != "data" or (code and header[0] != "dir"):
                raise ValueError("无效的传输根目录")
            stats = CopyProgress(req["from"])
            with replica_sync() as sync:
                if unpack(stage, header, need, stats, sync) != 0:
                    raise ValueError("传输大小不符")
            expected, = read_line(stream)
            received = time.monotonic()
            progress("verify", stats.done, need, stats.files, stats.count)
            tree = Tree(verify=True).walk(stage, "data")
            if tree.content.hexdigest() != expected or tree.size != need:
                raise ValueError("写入后读回校验失败")
            if key in os.listdir(fd):
                raise ValueError("目标副本已存在")
            protect()
            if code:
                os.rename("data", key, src_dir_fd=stage, dst_dir_fd=fd)
                if not current(fd):
                    with os.fdopen(os.open("current", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=stage), "wb") as f:
                        f.write(key.encode("ascii"))
                        f.flush()
                        os.fsync(f.fileno())
                    os.link("current", "current", src_dir_fd=stage, dst_dir_fd=fd)
            else:
                with os.fdopen(os.open("asset.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=stage), "wb") as f:
                    f.write(canonical(asset) + b"\n")
                    f.flush()
                    os.fsync(f.fileno())
                os.fsync(stage)
                os.rename(pending, key, src_dir_fd=fd, dst_dir_fd=fd)
                pending = None
            os.fsync(fd)
        finally:
            protect()
            try:
                if pending:
                    remove_tree(fd, pending, stage)
            finally:
                os.close(stage)
    return dict(verified=key, receive_seconds=received-started, verify_seconds=time.monotonic()-received)


def endpoint(req):
    os.umask(0o077)
    if req["account"] and pwd.getpwuid(os.geteuid()).pw_name != req["account"]:
        raise ValueError("登录账号与个人配置不符")
    op = req["op"]
    _, gpu = host_gpu(req.get("expected"))
    if gpu["status"] != "pass":
        raise ValueError("节点身份未核实，拒绝操作。" + gpu["message"])
    if op == "scan":
        return scan(req)
    if op.startswith("transfer_"):
        return transfer_endpoint(req)
    if op == "receive":
        return receive_copy(req)
    if op in ("send", "clean"):
        return send_or_clean(req)
    raise ValueError("无效的存储操作")
