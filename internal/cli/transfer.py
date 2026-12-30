"""Framed, restartable transfers between two personal SSH endpoints."""

# File boundaries and metadata travel in a small header. On a retry we offer
# the same batches and let the destination prove what it still has by reading
# the exact extents. No growing journal, bitmap, or full archive on either host.
TRANSFER_BYTES = 4 * CHUNK
TRANSFER_RECORDS = 64


class BlockWriter:
    def __init__(self, offer):
        self.offer = offer
        self.remaining = 0
        self.headers = []
        self.payload = bytearray()
        self.header_size = 0

    def flush(self):
        if self.headers:
            self.offer(self.headers, self.payload)
            self.headers = []
            self.payload = bytearray()
            self.header_size = 0

    def write(self, data):
        if self.remaining:
            self.remaining -= len(data)
            self.payload.extend(data)
            self.headers.append(len(data))
        else:
            entry = json.loads(data)
            if len(entry) == 1 and entry != ["end"]:
                self.flush()
                sys.stdout.buffer.write(data)
                sys.stdout.buffer.flush()
                return
            if entry[0] == "file":
                self.remaining = entry[2]
            # Long Unicode file names and relative links expand when escaped.
            # Leave space for the checksum, lengths, JSON framing and newline.
            if self.header_size + len(data) > 60000:
                self.flush()
            self.header_size += len(data)
            self.headers.append(entry)
        if len(self.payload) >= TRANSFER_BYTES or len(self.headers) >= TRANSFER_RECORDS:
            self.flush()


def send_blocks(req):
    out = sys.stdout.buffer

    def offer(headers, payload):
        digest = hashlib.sha256(payload).hexdigest()
        out.write(canonical([headers, digest]) + b"\n")
        if req["compare"] and payload:
            out.flush()
            answer = sys.stdin.buffer.read(1)
            if answer == b"=":
                return
            if answer != b"+":
                raise ValueError("未收到目标机分块确认")
        out.write(payload)

    send_or_clean(dict(req, op="send"), BlockWriter(offer))


class BlockReader:
    def __init__(self, req, stage, sync, report):
        self.dirs = [stage]
        self.file = None
        self.sync = sync
        self.report = report
        self.size = req["from"]["bytes"]
        self.code = req["asset"]["kind"] == "code"
        self.done = self.files = self.reused = 0
        self.started = False
        self.content = hashlib.sha256()

    def close(self):
        if self.file is not None:
            os.close(self.file)
        for fd in self.dirs[1:]:
            os.close(fd)

    def metadata(self, entry, close):
        if self.file is not None:
            raise ValueError("文件传输不完整")
        if entry == ["end"] and len(self.dirs) > 1:
            self.sync(self.dirs[-1])
            os.close(self.dirs.pop())
            return
        kind, name, *rest = entry
        checked_name(name)
        parent = self.dirs[-1]
        if len(self.dirs) == 1:
            if self.started or name != "data" or (self.code and kind != "dir"):
                raise ValueError("无效的传输根目录")
            self.started = True
        if kind == "dir":
            with contextlib.suppress(FileExistsError):
                os.mkdir(name, 0o700, dir_fd=parent)
            self.dirs.append(open_folder(parent, name))
            private(self.dirs[-1])
        elif kind == "link" and len(self.dirs) > 1:
            target = link_target(rest[0], len(self.dirs) - 2)
            try:
                os.symlink(target, name, dir_fd=parent)
            except FileExistsError:
                if os.readlink(name, dir_fd=parent) != target:
                    raise ValueError("暂存符号链接已变化")
            self.files += 1
        elif kind == "file":
            self.length, executable = rest
            if not 0 <= self.length <= self.size - self.done:
                raise ValueError("文件超出预览大小或写入预算")
            mode = 0o700 if executable else 0o600
            flags = os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK
            self.file = os.open(name, flags, mode, dir_fd=parent)
            st = os.fstat(self.file)
            if (not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_uid != os.geteuid()
                    or stat.S_IMODE(st.st_mode) != mode or mount_id(self.file) != mount_id(parent)
                    or st.st_size > self.length):
                raise ValueError("暂存文件身份、挂载或大小已变化")
            self.offset = 0
            if not self.length:
                self.sync(self.file)
                self.finish_file(close)
        else:
            raise ValueError("未知文件类型")

    def finish_file(self, close):
        close.callback(os.close, self.file)
        self.file = None
        self.files += 1

    def consume(self, headers, payload=None, digest=None, compare=False):
        if not 0 < len(headers) <= TRANSFER_RECORDS:
            raise ValueError("分块文件头无效")
        with contextlib.ExitStack() as close:
            parts, touched = [], {}
            size = 0
            for item in headers:
                if type(item) is int:
                    if self.file is None or not 0 < item <= min(CHUNK, self.length - self.offset):
                        raise ValueError("无效文件分块")
                    parts.append((self.file, self.offset, item))
                    self.offset += item
                    size += item
                    self.done += item
                    if self.offset == self.length:
                        touched[self.file] = self.length
                        self.finish_file(close)
                else:
                    self.metadata(item, close)
            if size > TRANSFER_BYTES + CHUNK:
                raise ValueError("分块超过限制")
            reuse = False
            if payload is None:
                if compare and size:
                    previous = b"".join(os.pread(fd, n, pos) for fd, pos, n in parts)
                    reuse = len(previous) == size and hashlib.sha256(previous).hexdigest() == digest
                    sys.stdout.buffer.write(b"=" if reuse else b"+")
                    sys.stdout.buffer.flush()
                payload = previous if reuse else sys.stdin.buffer.read(size)
                if len(payload) != size or hashlib.sha256(payload).hexdigest() != digest:
                    raise ValueError("传输中断或分块校验失败")
            if reuse:
                self.reused += size
            view = memoryview(payload)
            extents = iter(parts)
            for item in headers:
                if type(item) is int:
                    fd, pos, n = next(extents)
                    if not reuse and os.pwrite(fd, view[:n], pos) != n:
                        raise StorageError("short_write", "分块写入不完整")
                    self.content.update(view[:n])
                    view = view[n:]
                else:
                    self.content.update(canonical(item) + b"\n")
            for fd, length in touched.items():
                self.sync(fd, length)
            self.report(self)

    def check(self, expected):
        if (not self.started or len(self.dirs) != 1 or self.file is not None or self.done != self.size
                or self.content.hexdigest() != expected):
            raise ValueError("传输清单、字节数或内容摘要不符")


def _transfer_binding(req):
    source = req["from"]
    return fingerprint([req["owner"], req["job"], req["account"], req["node"], req["asset"],
                        req["root"]["path"], req["root"]["mount"],
                        *[source.get(k) for k in ("node_id", "path", "version", "mount", "copy_id", "bytes")]])


def _transfer_code(req):
    asset = req.get("asset", {})
    return asset["asset_id"] if asset.get("kind") == "code" else None


def _transfer_json(fd, name, value):
    tmp = ".writing-" + secrets.token_hex(12)
    with os.fdopen(os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=fd), "wb") as out:
        try:
            out.write(canonical(value) + b"\n")
            out.flush()
            os.fsync(out.fileno())
            os.rename(tmp, name, src_dir_fd=fd, dst_dir_fd=fd)
            os.fsync(fd)
        finally:
            with contextlib.suppress(FileNotFoundError):
                os.unlink(tmp, dir_fd=fd)


def _transfer_read(fd):
    try:
        with os.fdopen(plain_fd(fd, "state.json"), "rb") as f:
            private(f.fileno())
            if mount_id(f.fileno()) != mount_id(fd):
                raise ValueError("传输记录挂载异常")
            return read_line(f)
    except FileNotFoundError:
        return {}


def _transfer_update(fd, state, stage, **fields):
    updated = dict(state, **fields, stage=stage)
    _transfer_json(fd, "state.json", updated)
    state.update(updated)


def _transfer_volume(fd):
    stat = os.fstat(fd)
    return [stat.st_dev, stat.st_ino]


def _transfer_budget(req, fd, meta):
    need, root = req["from"]["bytes"], req["root"]
    if root.get("max_write_bytes", need) < need:
        raise StorageError("limit_exceeded", "超过目录单次写入上限")
    if root.get("budget", {}).get("unavailable"):
        raise StorageError("budget_unavailable", "无法核实配额")
    if "pending" in os.listdir(meta):
        with _transfer_dir(meta, "pending") as stage:
            if "data" in os.listdir(stage):
                need = max(0, need - Tree().walk(stage, "data").allocated)
    space_check(fd, dict(root), need, False)


@contextlib.contextmanager
def _transfer_dir(parent, name, create=False):
    if create:
        try:
            os.mkdir(name, 0o700, dir_fd=parent)
            os.fsync(parent)
        except FileExistsError:
            pass
    fd = open_folder(parent, name)
    try:
        private(fd)
        yield fd
    finally:
        os.close(fd)


def _transfer_tmp(req, need):
    mount = "/dev/shm"
    with directory(mount, mount, False) as (fd, _):
        mid = mount_id(fd)
        with open("/proc/self/mountinfo", encoding="utf-8", errors="replace") as info:
            entry = next(line.split() for line in info if line.split()[0] == mid)
        if entry[entry.index("-")+1] != "tmpfs":
            raise ValueError("/dev/shm 不是 tmpfs")
        noexec = req["asset"]["kind"] == "environment" and "noexec" in entry[5].split(",")
        if noexec and req.get("memory"):
            raise ValueError("tmpfs 禁止执行环境程序")
        with open("/proc/meminfo", encoding="ascii") as info:
            available = next(int(line.split()[1]) * 1024 for line in info if line.startswith("MemAvailable:"))
        try:
            with open("/sys/fs/cgroup/memory.max", encoding="ascii") as limit, \
                    open("/sys/fs/cgroup/memory.current", encoding="ascii") as used:
                available = min(available, int(limit.read()) - int(used.read()))
        except (OSError, ValueError):
            pass
        estimate = need + req["from"].get("files", 0) * 4096 + TRANSFER_BYTES
        if estimate > available // 2:
            raise ValueError("可用内存不足")
        root = dict(path=_transfer_cache_path(req), mount=mount, mount_id=mid, reserve_bytes=0)
        if noexec:
            # Another run may join this staging-only transfer while it is
            # being written back. It must wait for the executable disk copy.
            root["staging_only"] = True
        if os.path.commonpath([req["root"]["path"], root["path"]]) == root["path"]:
            raise ValueError("暂存路径与目标重叠")
        space_check(fd, dict(root), estimate, False)
        with directory(os.path.dirname(root["path"]), mount, True, mid, keep=True) as (base, _):
            private(base)
        return root


def _transfer_cache_path(req):
    return os.path.join("/dev/shm", "labherd-" + str(os.geteuid()),
                        fingerprint([req["root"]["path"], req["root"]["mount"]]))


def _transfer_item(req, memory):
    # Never use a path supplied by a remote state file for recursive cleanup.
    if (memory.get("path") != _transfer_cache_path(req) or memory.get("mount") != "/dev/shm"
            or not memory.get("mount_id")):
        raise ValueError("内存暂存根目录已变化")
    return dict(req, root=memory)


def _transfer_claim_memory(stack, memory, resume):
    # Serialize admission for this OS account. Once this receiver closes its
    # handles, statvfs and MemAvailable include the bytes it has consumed.
    base, _ = stack.enter_context(directory(os.path.dirname(memory["path"]), memory["mount"],
                                            True, memory["mount_id"], keep=True))
    private(base)
    lock = open_folder(base, ".")
    stack.callback(os.close, lock)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | (0 if resume else fcntl.LOCK_NB))
    except BlockingIOError as exc:
        raise ValueError("当前账号正在接收另一份内存暂存") from exc
    # The detached disk writer inherits the open file description. Release
    # admission explicitly after receipt, while retaining its per-job lock.
    stack.callback(fcntl.flock, lock, fcntl.LOCK_UN)


def _transfer_prune(req, meta, state):
    if not state.get("cache_root") or any(s.startswith("pin-") for s in os.listdir(meta)):
        return
    item = _transfer_item(req, state["cache_root"])
    try:
        with folder(item) as cached:
            if cached is None:
                return
            for name in [".transfer-" + req["job"], req["job"]]:
                if name in os.listdir(cached):
                    remove_tree(cached, name)
            os.fsync(cached)
    except StorageError as exc:
        if exc.code != "mount_changed":
            raise
        # The original tmpfs no longer exists in this mount namespace.
        # Do not attempt cleanup against its replacement.


@contextlib.contextmanager
def _transfer_pins(meta):
    # The worker holds the task lock throughout writeback. A separate lock
    # serializes pin acquisition, last-reader release and tmpfs reclamation.
    with _transfer_dir(meta, "readers", True) as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        yield


def _transfer_reply(meta, req, pin=False, release=False, stopped=False):
    run = req.get("run_id")
    marker = "pin-" + checked_id(run) if run else None
    with _transfer_pins(meta):
        state = _transfer_read(meta)
        if not state:
            return {}
        if "asset" in req and state["binding"] != _transfer_binding(req):
            raise ValueError("任务对应的来源、版本或目标已变更")
        if release:
            if marker and marker in os.listdir(meta):
                os.unlink(marker, dir_fd=meta)
                os.fsync(meta)
            if state.get("verified") or (state.get("experiment") and (stopped or state["stage"] == "failed")):
                _transfer_prune(req, meta, state)
            return {}
        if (marker and state.get("cache_root") and state.get("memory_ready")
                and not state["cache_root"].get("staging_only")):
            if pin and not state.get("verified") and state["stage"] in ("memory", "persist"):
                with contextlib.suppress(FileExistsError):
                    os.close(os.open(marker, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600, dir_fd=meta))
                    os.fsync(meta)
            if marker in os.listdir(meta):
                state["memory_root"] = _transfer_item(req, state["cache_root"])["root"]
        return state


def _transfer_for_run(root, owner, job, run_id, release):
    req = dict(root=root, owner=owner, job=checked_id(job), run_id=run_id)
    with folder(req) as fd:
        if fd is None or ".transfer-" + job not in os.listdir(fd):
            return {}
        with _transfer_dir(fd, ".transfer-" + job) as meta:
            busy = False
            try:
                fcntl.flock(meta, fcntl.LOCK_SH | fcntl.LOCK_NB)
            except BlockingIOError:
                busy = True
            if release:
                return _transfer_reply(meta, req, release=True, stopped=not busy)
            state = _transfer_reply(meta, req)
            if state.get("verified"):
                if job not in os.listdir(fd):
                    return dict(stage="failed", error="已发布的副本已被移除")
                with _transfer_dir(fd, job):
                    pass
            elif not busy and state and state["stage"] not in ("failed", "canceled"):
                return dict(stage="failed", error="后台写入中断，请检查磁盘空间、配额和挂载后续传")
            return state


def transfer_status(root, owner, job, run_id=""):
    return _transfer_for_run(root, owner, job, run_id, False)


def release_transfer_memory(root, owner, job, run_id):
    return _transfer_for_run(root, owner, job, checked_id(run_id), True)


def _transfer_check(req, stage, expected):
    tree = Tree(verify=True).walk(stage, "data")
    if tree.content.hexdigest() != expected or tree.size != req["from"]["bytes"]:
        raise ValueError("写入后读回校验失败，重新执行可按块修复")


def _transfer_publish(req, fd, parent, name, stage):
    key = req["job"]
    code = _transfer_code(req)
    if key in os.listdir(fd):
        raise ValueError("目标副本已存在")
    if not os.path.samestat(os.fstat(stage), os.stat(name, dir_fd=parent, follow_symlinks=False)):
        raise ValueError("传输暂存目录已变化")
    with folder(req, code) as current_fd:
        if current_fd is None or not os.path.samestat(os.fstat(current_fd), os.fstat(fd)):
            raise ValueError("目标目录或挂载已变化")
    if code:
        os.rename("data", key, src_dir_fd=stage, dst_dir_fd=fd)
        if not current(fd):
            # Only install an index if no other snapshot became current.
            with os.fdopen(os.open("current", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=stage), "wb") as f:
                f.write(key.encode("ascii"))
                f.flush()
                os.fsync(f.fileno())
            with contextlib.suppress(FileExistsError):
                os.link("current", "current", src_dir_fd=stage, dst_dir_fd=fd)
    else:
        _transfer_json(stage, "asset.json", req["asset"])
        if sorted(os.listdir(stage)) != ["asset.json", "data"]:
            raise ValueError("暂存目录含额外文件，拒绝发布")
        os.rename(name, key, src_dir_fd=parent, dst_dir_fd=fd)
    os.fsync(fd)
    os.fsync(parent)


def _transfer_materialize(req, cached, meta, state):
    # A local pass only. Tree emits the exact same records as the sender.
    started = time.monotonic()
    last = 0

    def report(block):
        nonlocal last
        now = time.monotonic()
        if now - last >= 1:
            last = now
            _transfer_update(meta, state, "persist", bytes=block.done, files=block.files,
                             bytes_per_second=int(block.done / max(now - started, 0.001)))

    with _transfer_dir(meta, "pending", True) as stage, replica_sync() as sync, \
            contextlib.closing(BlockReader(req, stage, sync, report)) as reader:
        writer = BlockWriter(reader.consume)
        tree = Tree(writer).walk(cached, "data")
        writer.flush()
        reader.check(state["content"])
        if tree.content.hexdigest() != state["content"]:
            raise ValueError("内存暂存内容已变化")


def _transfer_recover(req, fd, state):
    key = req["job"]
    code = req["asset"] if _transfer_code(req) else None
    loc, tree = observe_copy(dict(req, verify_content=True), fd, key, code)
    if (tree.content.hexdigest() != state.get("content")
            or any(loc[k] != v for k, v in req["asset"].items())):
        raise ValueError("已发布副本与传输内容不符")
    os.fsync(fd)
    return loc


def _transfer_finalize(req, fd, meta, state):
    key = req["job"]
    started = time.monotonic()
    total = req["from"]["bytes"]
    files = req["from"].get("files", 0)
    _transfer_update(meta, state, "verify", bytes=total, files=files, bytes_per_second=0, error="")
    if key in os.listdir(fd):
        # Publication may have succeeded immediately before an SSH disconnect
        # or a failed state update. Revalidate before acknowledging it.
        loc = _transfer_recover(req, fd, state)
    else:
        if state.get("cache_root"):
            item = _transfer_item(req, state["cache_root"])
            with folder(item) as cache:
                if cache is None:
                    raise ValueError("内存暂存已丢失，需要重新发送")
                if key not in os.listdir(cache):
                    name = ".transfer-" + key
                    with _transfer_dir(cache, name) as stage:
                        _transfer_check(req, stage, state["content"])
                        _transfer_publish(item, cache, cache, name, stage)
                else:
                    _transfer_recover(item, cache, state)
                with _transfer_dir(cache, key) as cached:
                    _transfer_budget(req, fd, meta)
                    _transfer_update(meta, state, "memory", memory_ready=True)
                    _transfer_materialize(req, cached, meta, state)
        with _transfer_dir(meta, "pending") as stage:
            _transfer_check(req, stage, state["content"])
            _transfer_publish(req, fd, meta, "pending", stage)
        loc, _ = observe_copy(req, fd, key, req["asset"] if _transfer_code(req) else None)
    with _transfer_pins(meta):
        _transfer_update(meta, state, "publish", verified=key, location=loc, bytes=total, files=files,
                         bytes_per_second=0, verify_seconds=time.monotonic() - started)
        _transfer_prune(req, meta, state)


def _transfer_background(req, fd, meta, state):
    # Only the command endpoint forks, after the receive fsync pool joined.
    # Inherit the open task lock. Detach all three SSH descriptors before ACK.
    if state["stage"] == "failed":
        _transfer_update(meta, state, "received", error="")
    read, write = os.pipe()
    if os.fork() == 0:
        try:
            os.close(read)
            signal.signal(signal.SIGHUP, signal.SIG_IGN)
            os.setsid()
            null = os.open(os.devnull, os.O_RDWR)
            for dst in (0, 1, 2):
                os.dup2(null, dst)
            os.close(null)
            os.write(write, b"1")
            os.close(write)
            try:
                _transfer_finalize(req, fd, meta, state)
            except Exception as exc:
                if not state.get("verified"):
                    with _transfer_pins(meta):
                        try:
                            _transfer_update(meta, state, "failed", error=str(exc)[:400] or type(exc).__name__)
                        finally:
                            # A full disk can also prevent the failure receipt.
                            # Keep disk extents but not unclaimed training RAM.
                            if state.get("experiment"):
                                _transfer_prune(req, meta, state)
        finally:
            os._exit(0)
    os.close(write)
    try:
        if os.read(read, 1) != b"1":
            raise ValueError("后台接管未确认，请重连核实")
    finally:
        os.close(read)
    return dict(accepted=req["job"], stage="received", reused_bytes=state.get("reused_bytes", 0))


def _transfer_receive(req, fd, meta, state, stage, compare):
    started = time.monotonic()
    last = 0
    total, count = req["from"]["bytes"], req["from"].get("files", 0)

    def report(block, force=False):
        nonlocal last
        now = time.monotonic()
        if force or now - last >= 0.5:
            last = now
            speed = int((block.done - block.reused) / max(0.001, now - started))
            progress("receive", block.done, total, block.files if count else 0, count,
                     bytes_per_second=speed, reused_bytes=block.reused)

    _transfer_update(meta, state, "receive", error="")
    progress("resume" if compare else "transfer", 0, total, 0, count)
    print(json.dumps(dict(stream=True, compare=compare)), flush=True)
    with replica_sync() as sync, contextlib.closing(BlockReader(req, stage, sync, report)) as reader:
        while True:
            entry = read_line(sys.stdin.buffer)
            if len(entry) == 1:
                expected, = entry
                reader.check(expected)
                report(reader, True)
                break
            headers, digest = entry
            reader.consume(headers, digest=digest, compare=compare)
    os.fsync(stage)
    _transfer_update(meta, state, "received", content=expected, reused_bytes=reader.reused,
                     receive_seconds=time.monotonic() - started, bytes=reader.done, files=reader.files)
    return _transfer_background(req, fd, meta, state)


def _transfer_open(req, fd, meta, state, stack):
    key = req["job"]
    need = req["from"]["bytes"]
    if key in os.listdir(fd):
        if not state.get("content"):
            raise ValueError("目标已有另一份副本，拒绝覆盖")
        loc = _transfer_recover(req, fd, state)
        _transfer_update(meta, state, "publish", verified=key, location=loc, error="",
                         verify_seconds=state.get("verify_seconds", 0))
        with _transfer_pins(meta):
            _transfer_prune(req, meta, state)
        return dict(_transfer_reply(meta, req), reused_bytes=need)
    if state.get("verified"):
        # An explicit cleanup may have removed this version from disk.
        with _transfer_pins(meta):
            if any(name.startswith("pin-") for name in os.listdir(meta)):
                raise ValueError("旧内存副本仍在使用，暂时不能重新创建")
            _transfer_prune(req, meta, state)
        state.clear()
    _transfer_budget(req, fd, meta)
    if not state:
        state.update(binding=_transfer_binding(req), mount_id=mount_id(fd), volume=_transfer_volume(fd),
                     experiment=bool(req.get("experiment")))
        if req.get("cache") and _transfer_code(req):
            state["fallback"] = "源码快照使用所选磁盘"
        if req.get("cache") in ("tmpfs", "memory") and not _transfer_code(req):
            try:
                memory = _transfer_tmp(req, need)
                _transfer_claim_memory(stack, memory, False)
                state["cache_root"] = _transfer_tmp(req, need)
            except (ValueError, OSError, StopIteration) as exc:
                state["fallback"] = "内存暂存不可用，使用所选磁盘。" + str(exc)[:120]
    if state.get("cache_root"):
        # Reserve the lock directory before accepting a volatile input.
        with _transfer_pins(meta):
            pass
        item = _transfer_item(req, state["cache_root"])
        try:
            with folder(item) as cache:
                cached = cache is not None and key in os.listdir(cache)
                pending = cache is not None and ".transfer-" + key in os.listdir(cache)
        except StorageError:
            cached = pending = False
        if state.get("stage") and not cached and not pending:
            # Lost tmpfs (e.g. target reboot). Offer all surviving disk
            # extents back to the sender; never mount the stale memory path.
            state = dict(binding=state["binding"], mount_id=mount_id(fd), volume=_transfer_volume(fd),
                         fallback="内存暂存已丢失，改用所选磁盘续传")
    if state.get("content") and state.get("stage") in ("received", "verify", "persist", "memory"):
        return _transfer_background(req, fd, meta, state)
    if state.get("cache_root") and state.get("memory_ready"):
        return _transfer_background(req, fd, meta, state)
    if state.get("cache_root") and state.get("stage"):
        _transfer_claim_memory(stack, state["cache_root"], True)
    with contextlib.ExitStack() as stack:
        parent, name = meta, "pending"
        if state.get("cache_root"):
            parent = stack.enter_context(folder(_transfer_item(req, state["cache_root"]), create=True))
            name = ".transfer-" + key
        stage = stack.enter_context(_transfer_dir(parent, name, True))
        compare = "data" in os.listdir(stage)
        return _transfer_receive(req, fd, meta, state, stage, compare)


def transfer_endpoint(req):
    op = req["op"]
    if op == "transfer_send":
        return send_blocks(req)
    if op not in ("transfer_open", "transfer_poll", "transfer_discard"):
        raise ValueError("无效的传输操作")
    key = checked_id(req["job"])
    name = ".transfer-" + key
    discard = op == "transfer_discard"
    with folder(req, _transfer_code(req), True) as fd, _transfer_dir(fd, name, True) as meta:
        try:
            fcntl.flock(meta, fcntl.LOCK_EX | (0 if discard else fcntl.LOCK_NB))
        except BlockingIOError:
            state = _transfer_reply(meta, req, pin=bool(req.get("memory")))
            if state.get("verified") and key not in os.listdir(fd):
                return dict(busy=True)
            return dict(state, busy=True)
        if not os.path.samestat(os.fstat(meta), os.stat(name, dir_fd=fd, follow_symlinks=False)):
            raise ValueError("传输记录已被替换")
        state = _transfer_read(meta)
        if state and state["binding"] != _transfer_binding(req):
            raise ValueError("任务对应的来源、版本或目标已变更")
        if state:
            if state["volume"] != _transfer_volume(fd):
                raise ValueError("目标目录或设备已变化")
            # Kernel mount IDs can change across a reboot. The configured
            # mount and the pinned private parent must both still match.
            state["mount_id"] = mount_id(fd)
        if discard:
            if key in os.listdir(fd) or state.get("verified"):
                return dict(already_published=True)
            with _transfer_pins(meta):
                if any(s.startswith("pin-") for s in os.listdir(meta)):
                    raise ValueError("内存副本仍在使用")
                _transfer_update(meta, state, "canceled", binding=_transfer_binding(req),
                                 mount_id=mount_id(fd), volume=_transfer_volume(fd))
                _transfer_prune(req, meta, state)
                if "pending" in os.listdir(meta):
                    remove_tree(meta, "pending")
                    os.fsync(meta)
            return dict(discarded=key)
        if state.get("stage") == "canceled":
            raise ValueError("传输已取消")
        if op == "transfer_poll":
            if state.get("verified") and key not in os.listdir(fd):
                raise ValueError("已发布的副本已被移除")
            if state.get("stage") in ("publish", "failed"):
                return _transfer_reply(meta, req)
            raise ValueError("目标接收或后台写入中断，请检查磁盘空间、配额和挂载后续传")
        with receive_signals(), contextlib.ExitStack() as stack:
            return _transfer_open(req, fd, meta, state, stack)
