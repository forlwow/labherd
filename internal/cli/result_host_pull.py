"""Receiver for the private project's results. Only a confirmed request writes to disk."""


@contextlib.contextmanager
def pull_sender(args):
    target = args["target"]
    # Send helpers over stdin, not in argv. Leave the rest of the pipe open
    # for small per-file resume requests; no project name enters a shell.
    code = result_program + b"\nserve_pull(json.loads(base64.b64decode('" + base64.b64encode(canonical(target)) + b"')))\n"
    cli = ["python3", "-I", "-B", "-c", "import sys;f=sys.stdin.buffer;exec(f.read(int(f.readline())))"]
    if args["ssh"]:
        cli = [*ssh_args(args), "--", args["ssh"], shlex.join(cli)]
    with subprocess.Popen(cli, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        try:
            child.stdin.write(str(len(code)).encode() + b"\n" + code)
            child.stdin.flush()
            yield child
            if child.stdout.read(1) or child.wait():
                raise ValueError("目标机未完成文件检查，请重新预览")
        finally:
            if child.poll() is None:
                child.kill()


def pull_line(pipe):
    try:
        record = read_line(pipe)
    except ValueError as exc:
        raise ValueError("取回传输中断，请检查文件与连接后重新预览") from exc
    if isinstance(record, dict) and "error" in record:
        raise ValueError(record["error"])
    return record


def pull_records(child, base):
    pipe = child.stdout
    count, binding, root = pull_line(pipe)
    if not isinstance(count, int) or not 1 <= count <= 100000:
        raise ValueError("无效的文件清单")
    manifest = {}
    for i in range(count):
        rel, size, version = pull_line(pipe)
        result_parts(rel)
        if (not isinstance(size, int) or size < -1 or rel in manifest or
                (i == 0 and rel != base) or
                (i and (not rel or manifest.get(os.path.dirname(rel), [0])[0] != -1))):
            raise ValueError("清单超出预览范围")
        manifest[rel] = [size, version]
    return manifest, [binding, root]


def pull_target(args):
    path = args["source"]
    fd = os.open(path, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY)
    st = os.fstat(fd)
    if os.path.realpath(path) != path or args["identity"] != [st.st_dev, st.st_ino]:
        os.close(fd)
        raise ValueError("开发机项目目录已变化")
    return fd


def pull_candidate(root, parts, size):
    try:
        with result_fd(root, parts) as fd:
            st = os.fstat(fd)
            if stat.S_ISDIR(st.st_mode) != (size == -1):
                raise ValueError("本地已有不同类型的同名文件或目录")
            return result_version(st) if size >= 0 else result_identity(fd)
    except FileNotFoundError:
        return None


def pull_partial(run, name, size):
    if run is None or not _exists(run, name):
        return 0
    with result_fd(run, [name]) as fd:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode) or st.st_uid != os.geteuid() or st.st_mode & 0o077:
            raise ValueError("暂存文件归属或类型异常")
        return min(size, st.st_size)


def pull_stage(child, run, name, size, stats, rate, started):
    offset = pull_partial(run, name, size)
    flags = os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_NONBLOCK
    fd = os.open(name, flags, 0o600, dir_fd=run)
    with os.fdopen(fd, "r+b", buffering=0):
        st = os.fstat(fd)
        private(fd)
        if st.st_nlink != 1 or not stat.S_ISREG(st.st_mode) or mount_id(run) != mount_id(fd):
            raise ValueError("暂存文件路径不安全")
        child.stdin.write(canonical([offset, result_hash(fd, offset).hexdigest()]) + b"\n")
        child.stdin.flush()
        start, = pull_line(child.stdout)
        if start not in (offset, 0):
            raise ValueError("断点超出文件范围")
        os.ftruncate(fd, start)
        os.lseek(fd, start, os.SEEK_SET)
        stats.update(start)
        remaining = size-start
        while remaining:
            data = child.stdout.read(min(remaining, CHUNK, max(rate//4, 4096) if rate else CHUNK))
            if not data or os.write(fd, data) != len(data):
                raise ValueError("传输中断或写入不完整，暂存文件可供重试")
            remaining -= len(data)
            stats.update(len(data))
            if rate:
                started[1] += len(data)
                time.sleep(max(0, started[1] / rate - (time.monotonic()-started[0])))
        expected, = pull_line(child.stdout)
        os.fsync(fd)
        if result_hash(fd, size).hexdigest() != expected:
            raise ValueError("读取本地暂存文件时校验失败")
        stats.update(files=1)
        return result_version(os.fstat(fd))


def pull_result(args):
    os.umask(0o077)
    target = args["target"]
    req = target["request"]
    area, path = req.get("area", "output"), req.get("path", "")
    if area not in ("output", "logs"):
        raise ValueError("未授权的实验区域")
    parent = [".labherd", "results", checked_id(target["id"])]
    dest = os.path.join(args["source"], *parent, area, *result_parts(path))
    if len(dest.encode()) > 4095:
        raise ValueError("取回路径过长")
    confirm = req.get("version")
    progress("inspect")
    with contextlib.ExitStack() as stack:
        source = pull_target(args)
        stack.callback(os.close, source)
        run = None
        try:
            run = stack.enter_context(result_dir(source, parent, bool(confirm)))
            private(run)
            if confirm:
                fcntl.flock(run, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except FileNotFoundError:
            if confirm:
                raise
        with pull_sender(args) as child:
            manifest, binding = pull_records(child, path)
            total = files = conflicts = resume = 0
            local, pending = {}, {}
            for rel, (size, _) in manifest.items():
                parts = [area, *result_parts(rel)]
                local[rel] = pull_candidate(run, parts, size) if run is not None else None
                if size < 0:
                    continue
                conflicts += local[rel] is not None
                files += 1
                total += size
                # Reuse partial bytes across fresh previews. The sender verifies
                # their hash before seeking, even if the source was replaced.
                pending[rel] = ".part-" + fingerprint([area, rel])
                resume += pull_partial(run, pending[rel], size)
            stamp = fingerprint([binding, result_identity(source), area, path, manifest, local, bool(req.get("overwrite"))])
            append = path.lower().endswith((".log", ".jsonl")) and manifest[path][0] >= 0
            if append:
                stamp += ":" + str(total)
            if confirm and confirm != stamp:
                raise ValueError("来源或本地文件已变化，请重新预览")
            if confirm and conflicts and not req.get("overwrite"):
                raise ValueError("本地文件已存在，请核对后明确选择覆盖")
            space_check(source, {"reserve_bytes": 0}, total-resume, False)
            summary = dict(version=stamp, destination=dest, bytes=total, files=files, conflicts=conflicts)
            if not confirm:
                note = "只取回预览时的日志前缀。" if append else "文件发生变化时须重新预览。"
                summary["message"] = "保留远端原件，本地已有 %d 个同名文件。%s" % (conflicts, note)
                return dict(file_result=summary)
            child.stdin.write(b'["start"]\n')
            child.stdin.flush()
            stats = CopyProgress(summary)
            staged = {}
            started = [time.monotonic(), 0]
            for rel, name in pending.items():
                staged[rel] = pull_stage(child, run, name, manifest[rel][0], stats, args["rate"], started)
            progress("verify", total, total, files, files)
            if pull_line(child.stdout) != ["verified"]:
                raise ValueError("未能校验来源，请重新预览")
        # Never publish a partial stream. Reopen and recheck local paths after
        # copying, including when an earlier file was replaced during a long pull.
        check = pull_target(args)
        stack.callback(os.close, check)
        with result_dir(check, parent) as current:
            if result_identity(current) != result_identity(run):
                raise ValueError("本地结果目录已变化")
        for rel, (size, _) in manifest.items():
            if local[rel] != pull_candidate(run, [area, *result_parts(rel)], size):
                raise ValueError("本地文件已变化，请重新预览")
        for rel, (size, _) in manifest.items():
            parts = [area, *result_parts(rel)]
            with result_dir(run, parts if size < 0 else parts[:-1], True) as directory:
                if size < 0:
                    continue
                tmp = pending[rel]
                if (pull_candidate(run, [tmp], size) != staged[rel] or
                        pull_candidate(directory, [parts[-1]], size) != local[rel]):
                    raise ValueError("暂存文件或目标已变化")
                if local[rel] is None:
                    os.link(tmp, parts[-1], src_dir_fd=run, dst_dir_fd=directory, follow_symlinks=False)
                    os.unlink(tmp, dir_fd=run)
                else:
                    os.replace(tmp, parts[-1], src_dir_fd=run, dst_dir_fd=directory)
                os.fsync(directory)
        os.fsync(run)
        summary["message"] = "已校验并取回，保留远端原件"
        return dict(file_result=summary)
