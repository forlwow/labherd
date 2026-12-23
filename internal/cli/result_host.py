"""Read one run's files through pinned descriptors. Never read the control area as user data."""

import base64
import datetime
import fcntl
import heapq


def result_parts(path):
    if not path:
        return []
    if len(path.encode()) > 4096 or not path.isprintable():
        raise ValueError("无效的结果路径")
    return [checked_name(name) for name in path.split("/")]


@contextlib.contextmanager
def result_dir(parent, parts, create=False):
    with contextlib.ExitStack() as stack:
        for name in parts:
            checked_name(name)
            if create and not _exists(parent, name):
                try:
                    os.mkdir(name, 0o700, dir_fd=parent)
                    os.fsync(parent)
                except FileExistsError:
                    pass
            parent = open_folder(parent, name)
            stack.callback(os.close, parent)
            if create:
                private(parent)
        yield parent


def result_identity(fd):
    st = os.fstat(fd)
    return [mount_id(fd), st.st_dev, st.st_ino]


def result_version(st):
    return fingerprint([st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns, st.st_mode])


def result_entry(name, st):
    kind = ("directory" if stat.S_ISDIR(st.st_mode) else
            "file" if stat.S_ISREG(st.st_mode) and st.st_nlink == 1 else "other")
    stamp = datetime.datetime.fromtimestamp(st.st_mtime, datetime.timezone.utc)
    return dict(name=name, kind=kind, size=st.st_size if kind == "file" else 0,
                modified=stamp.isoformat(), version=result_version(st))


@contextlib.contextmanager
def result_fd(root, parts):
    # Pin a regular file before opening its bytes. Even a FIFO/device swapped
    # into the tree by a running experiment must never be opened for reading.
    if not parts:
        yield root
        return
    with result_dir(root, parts[:-1]) as parent, contextlib.ExitStack() as stack:
        name = parts[-1]
        pin = os.open(name, os.O_PATH | os.O_NOFOLLOW, dir_fd=parent)
        stack.callback(os.close, pin)
        st = os.fstat(pin)
        if mount_id(pin) != mount_id(root):
            raise ValueError("结果路径跨挂载点")
        if stat.S_ISDIR(st.st_mode):
            fd = open_folder(pin, ".")
        elif stat.S_ISREG(st.st_mode) and st.st_nlink == 1:
            fd = os.open("/proc/self/fd/%d" % pin, os.O_RDONLY | os.O_NONBLOCK)
        else:
            raise ValueError("不能读取链接、设备或特殊文件")
        stack.callback(os.close, fd)
        yield fd


def result_cursor(fd, offset, size, version):
    # Include bytes near the cursor to detect copytruncate followed by rapid
    # re-growth within one poll. Timestamps alone change on every append.
    key = fingerprint([result_identity(fd), offset, size, version, os.pread(fd, min(offset, 128), 0).hex(),
                       os.pread(fd, min(offset, 4096), max(0, offset - 4096)).hex()])
    return str(size) + ":" + version + ":" + key


def result_read(req, root, parts, fd, entry):
    size, offset = entry["size"], req.get("offset", 0)
    limit, lines, cursor = req.get("limit", 65536), req.get("tail", 0), req.get("cursor")
    if entry["kind"] != "file" or not 0 < limit <= 262144 or not 0 <= lines <= 10000 or offset < 0:
        raise ValueError("需要普通文件及有效的读取范围")
    reset = False
    if cursor:
        old, sep, rest = cursor.partition(":")
        old_size = int(old)
        old_version = rest.partition(":")[0]
        reset = (not sep or not 0 <= offset <= old_size <= size or
                 (size == old_size and old_version != entry["version"]) or
                 result_cursor(fd, offset, old_size, old_version) != cursor)
        if reset:
            offset = 0
    if offset > size:
        raise ValueError("偏移超过文件长度")
    if lines and not reset:
        offset = max(0, size-limit)
    data = os.pread(fd, min(size-offset, limit), offset)
    end = offset + len(data)
    if len(data) != min(size-offset, limit):
        raise ValueError("读取期间文件已截短，请刷新")
    if lines and not reset:
        data = b"".join(data.splitlines(keepends=True)[-lines:])
    with result_fd(root, parts) as latest:
        now = os.fstat(latest)
        if result_identity(latest) != result_identity(fd) or (result_version(now) != entry["version"] and
                (now.st_size <= size or os.pread(latest, len(data), end-len(data)) != data)):
            raise ValueError("文件正在更新，请刷新后重试")
    return dict(entry=entry, data=base64.b64encode(data).decode("ascii"), next_offset=end,
                cursor=result_cursor(fd, end, size, entry["version"]), reset=reset, eof=end >= size)


def result_list(req, fd, entry):
    limit = req.get("limit", 100)
    if entry["kind"] != "directory" or not 0 < limit <= 200:
        raise ValueError("需要结果目录及有效的分页大小")
    version = entry["version"]
    after = ""
    if req.get("cursor"):
        marker, encoded = req["cursor"].split(":", 1)
        if marker != version:
            raise ValueError("目录已变化，请重新加载")
        after = base64.b64decode(encoded, validate=True).decode()
    with os.scandir(fd) as items:
        names = heapq.nsmallest(limit+1, (x.name for x in items if x.name > after and x.name.isprintable()))
    entries = [result_entry(name, os.stat(name, dir_fd=fd, follow_symlinks=False))
               for name in names[:limit]]
    if version != result_version(os.fstat(fd)):
        raise ValueError("目录正在更新，请重新加载")
    cursor = version + ":" + base64.b64encode(names[limit-1].encode()).decode() if len(names) > limit else ""
    return dict(entries=entries, entry=entry, cursor=cursor, eof=not cursor)


def result_usage(parent, name, *, top=True):
    # Count only regular files and links themselves. Never traverse a symlink.
    st = os.stat(name, dir_fd=parent, follow_symlinks=False)
    if not stat.S_ISDIR(st.st_mode):
        return st.st_size, 1, result_version(st)
    total = files = 0
    # Isolating the root for deletion changes its ctime, but not its children.
    key = [st.st_dev, st.st_ino, st.st_mode, st.st_mtime_ns] if top else result_version(st)
    digest = hashlib.sha256(canonical(key))
    with result_dir(parent, [name]) as fd:
        for item in sorted(os.listdir(fd)):
            size, count, version = result_usage(fd, item, top=False)
            digest.update(canonical([item, version]))
            total += size
            files += count
    return total, files, digest.hexdigest()


def result_clean(req, ctl, dest, binding):
    request = req["request"]
    if request.get("path") or request.get("area"):
        raise ValueError("清理不能指定路径")
    # Serialize with launch, cancel and any still-running validation step, but
    # never hold these locks during a log read or checkpoint transfer.
    with contextlib.ExitStack() as stack:
        fcntl.flock(ctl, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if _exists(ctl, "prepare.lock"):
            lock = plain_fd(ctl, "prepare.lock")
            stack.callback(os.close, lock)
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        name = "labherd-" + req["id"]
        launch = _read(ctl, "launch.json") if _exists(ctl, "launch.json") else {}
        cid = launch.get("container", "")
        if req["container"] != cid or (launch and not cid) or _inspect_container(name+"-check", binding):
            raise ValueError("容器身份或验证状态未核实，不能清理")
        container = _inspect_container(name, binding, cid)
        if container:
            if not cid or container["State"]["Status"] != "exited":
                raise ValueError("训练容器尚未确认退出")
        elif cid and _lookup_container(cid):
            raise ValueError("容器已改名，拒绝清理")
        names = sorted(x for x in os.listdir(ctl) if x == "tmp" or re.fullmatch(r"work-[0-9a-f]{16}", x))
        pinned = {n: stack.enter_context(result_dir(ctl, [n])) for n in names}
        usage = {n: result_usage(ctl, n) for n in names}
        mount = result_identity(ctl)
        version = fingerprint([binding, mount, cid, container and container["State"], usage])
        total = sum(v[0] for v in usage.values())
        count = sum(v[1] for v in usage.values())
        retained = sum(result_usage(dest, n)[0] for n in ("logs", "output") if _exists(dest, n))
        msg = "保留日志和输出共 %d 字节、控制记录、快照及所有共享输入。" % retained
        if request.get("version"):
            if version != request["version"]:
                raise ValueError("待清理范围已变化，请重新预览")
            progress("clean")
            if container and not command(DOCKER + ["rm", cid], 15)[0]:
                raise ValueError("无法移除已退出容器，未清理实验目录")
            # Removing a container may take seconds. A file added in the
            # meantime was not in the confirmed scope. Recheck each isolated
            # tree as well as the set before deleting the first one.
            if any(result_usage(ctl, n) != usage[n] for n in names):
                raise ValueError("移除容器期间目录发生变化，已保留文件，请重新预览")
            for n in names:
                trash = ".removing-" + secrets.token_hex(16)
                os.rename(n, trash, src_dir_fd=ctl, dst_dir_fd=ctl)
                try:
                    if (not os.path.samestat(os.fstat(pinned[n]), os.stat(trash, dir_fd=ctl, follow_symlinks=False))
                            or result_usage(ctl, trash) != usage[n]):
                        raise ValueError("待清理文件已变化")
                    remove_tree(ctl, trash, pinned[n])
                except (ValueError, OSError) as exc:
                    raise ValueError("清理已中止，请核实隔离目录 " + trash + "。" + str(exc)) from exc
            os.fsync(ctl)
            msg = "已清理本次实验的工作副本、临时文件及已退出容器。" + msg
        else:
            msg = "仅清理本次实验的工作副本、临时文件及已退出容器。" + msg
        return dict(version=version, bytes=total, files=count, message=msg,
                    destination=_run_base(req["root"], req))


@contextlib.contextmanager
def result_areas(req):
    owner, identifier = checked_id(req["owner"]), checked_id(req["id"])
    account = pwd.getpwuid(os.geteuid()).pw_name
    if req.get("account") and account != req["account"]:
        raise ValueError("登录账号与个人配置不符")
    binding = fingerprint([owner, identifier, req["gpu"], account, os.geteuid(), req["root"]["path"]])
    sub = "runs/" + identifier
    with _area(req["root"], sub, False) as ctl, _area(req["output_root"], sub, False) as dest:
        if ctl is None or dest is None or _read(ctl, "owner.json") != binding:
            raise ValueError("找不到对应的实验目录或归属不符")
        if _exists(ctl, "launch.json"):
            launch = _read(ctl, "launch.json")
            if (launch["output_path"] != _run_base(req["output_root"], req) + "/output"
                    or (req["container"] and req["container"] != launch.get("container"))):
                raise ValueError("实验容器或输出盘已变化")
        elif req["container"]:
            raise ValueError("无法核对原启动记录")
        yield ctl, dest, binding


def result_host(req):
    request = req["request"]
    action, area = request["action"], request.get("area", "output")
    if area not in ("logs", "output"):
        raise ValueError("只能查看本人实验的输出和日志")
    with result_areas(req) as (ctl, dest, binding):
        if action == "clean":
            return dict(file_result=result_clean(req, ctl, dest, binding))
        parts = result_parts(request.get("path", ""))
        with result_dir(dest, [area]) as root, result_fd(root, parts) as fd:
            entry = result_entry(parts[-1] if parts else area, os.fstat(fd))
            if action == "files":
                return dict(file_result=result_list(request, fd, entry))
            if action == "read":
                return dict(file_result=result_read(request, root, parts, fd, entry))
            if action == "stat":
                return dict(file_result=dict(entry=entry))
            raise ValueError("不支持的结果操作")


def result_hash(fd, size, start=0, digest=None, stream=None):
    h = digest or hashlib.sha256()
    while start < size:
        block = os.pread(fd, min(CHUNK, size-start), start)
        if not block:
            raise ValueError("取回期间文件已截短，请重新预览")
        h.update(block)
        if stream:
            stream.write(block)
        start += len(block)
    return h


def pull_manifest(root, req):
    # Scope every name to the selected subtree. The manifest never enters the
    # database. An explicit single log may append after preview, provided the
    # entire approved prefix still matches.
    request = req["request"]
    path = request.get("path", "")
    records = []
    version = request.get("version", "")

    def visit(rel):
        if len(records) >= 100000:
            raise ValueError("单次最多取回十万个文件或目录，请按子目录取回")
        with result_fd(root, result_parts(rel)) as fd:
            st = os.fstat(fd)
            if stat.S_ISDIR(st.st_mode):
                records.append([rel, -1, result_version(st)])
                for child in sorted(os.listdir(fd)):
                    visit(os.path.join(rel, child))
            elif path == rel and rel.lower().endswith((".log", ".jsonl")):
                length = int(version.split(":")[1]) if version else st.st_size
                if length < 0 or length > st.st_size:
                    raise ValueError("日志已截短，请重新预览")
                records.append([rel, length, fingerprint([result_identity(fd), result_hash(fd, length).hexdigest()])])
            else:
                records.append([rel, st.st_size, result_version(st)])
    visit(path)
    return records


def serve_pull(req):
    try:
        send_result(req)
    except (OSError, ValueError) as exc:
        # Only control frames can carry an error. If the stream was cut off
        # inside a payload, its checksum and the final marker will also fail.
        sys.stdout.buffer.write(canonical({"error": str(exc)[:400]}) + b"\n")
        raise SystemExit(1) from exc


def send_result(req):
    """Interactive stream: manifest, per-file resume offsets, raw bytes and hash trailers."""
    pipe, output = sys.stdin.buffer, sys.stdout.buffer
    area = req["request"].get("area", "output")
    if area not in ("logs", "output") or req["request"]["action"] != "pull":
        raise ValueError("实验取回范围无效")
    with result_areas(req) as (_, dest, binding), result_dir(dest, [area]) as root:
        entries = pull_manifest(root, req)
        output.write(canonical([len(entries), binding, result_identity(root)]) + b"\n")
        for item in entries:
            output.write(canonical(item) + b"\n")
        output.flush()
        if not req["request"].get("version"):
            return
        # The receiver must first validate the bound preview and target space.
        if read_line(pipe) != ["start"]:
            raise ValueError("未确认取回")
        for rel, size, version in entries:
            if size < 0:
                continue
            start, known = read_line(pipe)
            with result_fd(root, result_parts(rel)) as fd:
                append = rel == req["request"].get("path") and rel.lower().endswith((".log", ".jsonl"))
                if not append and result_version(os.fstat(fd)) != version:
                    raise ValueError("取回前文件已变化，请重新预览")
                h = result_hash(fd, start) if 0 < start <= size else hashlib.sha256()
                if not 0 < start <= size or known != h.hexdigest():
                    start, h = 0, hashlib.sha256()
                output.write(canonical([start]) + b"\n")
                h = result_hash(fd, size, start, h, output)
                observed = (fingerprint([result_identity(fd), h.hexdigest()]) if append
                            else result_version(os.fstat(fd)))
                if observed != version:
                    raise ValueError("实际传输的文件与预览版本不同，请重新预览")
                output.write(canonical([h.hexdigest()]) + b"\n")
                output.flush()
        with result_areas(req) as (_, current, _), result_dir(current, [area]) as latest:
            if result_identity(root) != result_identity(latest) or entries != pull_manifest(latest, req):
                raise ValueError("取回期间文件已更新，请重新预览")
        output.write(b'["verified"]\n')
