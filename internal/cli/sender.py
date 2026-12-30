"""Sender runs only on the developer machine. SSH receives fixed code and separate encoded data."""

import base64
import fnmatch
import shlex
import signal

SSH = ["ssh", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oForwardAgent=no",
       "-oClearAllForwardings=yes", "-oConnectTimeout=6", "-oServerAliveInterval=10", "-oServerAliveCountMax=3"]
SKIP = {".git", ".hg", ".svn", ".labherd", ".env", ".ssh", ".aws", ".gnupg", ".netrc", ".pypirc",
        ".npmrc", ".git-credentials", ".venv", "__pycache__", ".cache", ".pytest_cache", ".mypy_cache",
        ".config", ".docker", ".kube", ".codex", "session.json", "agents.md",
        ".ruff_cache", "node_modules", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "credentials.json"}


def ignore_rules(fd):
    try:
        f = plain_fd(fd, ".labherdignore")
    except FileNotFoundError:
        return []
    with os.fdopen(f, "rb") as rules:
        if mount_id(f) != mount_id(fd):
            raise ValueError(".labherdignore 跨挂载")
        raw = rules.read(65537)
    if len(raw) > 65536:
        raise ValueError(".labherdignore 超过 64 KiB")
    patterns = []
    for line in raw.decode("utf8").splitlines():
        rule = line.strip()
        if not rule or rule.startswith("#"):
            continue
        if rule.startswith("!") or ".." in rule.split("/") or not rule.strip("/"):
            raise ValueError(".labherdignore 只支持项目内的排除规则")
        patterns.append(("/" in rule.rstrip("/"), rule.strip("/")))
    return patterns


def exclude_files(work, fd):
    patterns = ignore_rules(fd)
    excluded = {"deploy/local.md", ".labherdignore"}
    for value in [work.get("dataset_path"), work.get("output_path"), *work.get("input_paths", [])]:
        if value:
            rel = os.path.relpath(value, work["source_path"])
            if rel == ".":
                raise ValueError("数据和输出目录不能等于源码目录")
            if not rel.startswith("../"):
                excluded.add(rel)

    def skip(rel):
        name = os.path.basename(rel).lower()
        return (rel in excluded or name in SKIP
                or any(fnmatch.fnmatchcase(rel if anchored else os.path.basename(rel), pattern)
                       for anchored, pattern in patterns) or name.startswith(".env.")
                or name.endswith((".pyc", ".pyo", ".key", ".pem", ".p12", ".pfx")))

    return skip


def remote_cmd(req, server=False):
    encoded = base64.b64encode(canonical(req)).decode("ascii")
    script = "import base64;exec(base64.b64decode(%r));" % receiver_source
    script += "req=json.loads(base64.b64decode(%r));" % encoded
    script += ("receive(req,sys.argv[1:])" if server else "print(json.dumps(receive(req)))")
    return shlex.join(["python3", "-I", "-B", "-c", script])


def ssh_args(options):
    return [*SSH, "-oIdentitiesOnly=yes", "-i", options["key_file"]] if options.get("key_file") else SSH


def remote(ssh, req, options=None):
    if not ssh:
        original = os.open(".", os.O_DIRECTORY | os.O_RDONLY)
        try:
            return receive(req)
        finally:
            os.fchdir(original)
            os.close(original)
    p = subprocess.run([*ssh_args(options or {}), "--", ssh, remote_cmd(req)], stdin=subprocess.DEVNULL,
                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
    if p.returncode:
        detail = p.stderr.decode("utf-8", "replace").strip().splitlines()
        raise ValueError("目标机校验或写入失败 " + (detail[-1][:300] if detail else "SSH 连接中断"))
    return json.loads(p.stdout)


def send_files(ssh, req, stage, previous, total, options=None):
    # %b makes rsync print this record after each file, without its path.
    # Short transfers can finish without a parseable progress2 sample.
    args = ["rsync", "--checksum", "--recursive", "--perms", "--info=progress2",
            "--out-format=LH-FILE %i %l %b", "--no-human-readable", "--outbuf=N"]
    if previous:
        args.append("--copy-dest=../" + previous)

    def run(dest):
        # rsync's percentage includes unchanged --copy-dest files. Divide the
        # actual logical transfer count by the verified diff size instead.
        progress("transfer", 0, total)
        last = completed = 0
        next_report = 0
        with subprocess.Popen([*args, "--", stage + "/", dest], stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, text=True, errors="replace") as proc:
            for line in proc.stdout:
                # Count only sent files, never unchanged --copy-dest entries.
                # Both sources describe the same bytes, so never add them.
                record = re.match(r"LH-FILE [<>]f\S*\s+(\d+)\s+", line)
                if record:
                    completed += int(record[1])
                sample = re.match(r"\s*(\d+(?:,\d{3})*)\s+\d+(?:\.\d+)?%", line)
                done = max(completed, int(sample[1].replace(",", "")) if sample else 0)
                if last < done < total and time.monotonic() >= next_report:
                    last = done
                    next_report = time.monotonic() + 0.5
                    progress("transfer", last, total)
            if proc.wait():
                raise subprocess.CalledProcessError(proc.returncode, "rsync")
        # Progress lines are optional, and the last one can precede an I/O
        # error. Only a successful exit completes the transfer. The receiver
        # still verifies the snapshot before publishing it.
        if total:
            progress("transfer", total, total)

    if ssh:
        args.extend(["-e", shlex.join(ssh_args(options or {})), "--rsync-path=" + remote_cmd(req, True)])
        run(ssh + ":./")
    else:
        original = os.open(".", os.O_DIRECTORY | os.O_RDONLY)
        try:
            receive(req)
            run("./")
        finally:
            os.fchdir(original)
            os.close(original)


def prepare(args):
    progress("inspect")
    req, work, ssh = args["request"], args["work"], args["ssh"]
    sync = work["action"] == "sync"
    source = work["source_path"]
    os.umask(0o077)
    out = {}
    with contextlib.ExitStack() as stack:
        if os.path.realpath(source) != source:
            raise ValueError("源码路径包含符号链接")
        fd = os.open(source, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY)
        stack.callback(os.close, fd)
        info = os.fstat(fd)
        if [info.st_dev, info.st_ino] != args["identity"]:
            raise ValueError("源码目录身份不符，请重新授权")
        stage = stack.enter_context(tempfile.TemporaryDirectory(prefix="labherd-source-")) if sync else None
        if stage and os.path.commonpath([stage, source]) == source:
            raise ValueError("请将 TMPDIR 设在源码目录之外")
        entries = manifest(fd, exclude_files(work, fd), stage)
        if not entries:
            raise ValueError("没有可同步的普通文件")
        last, old = remote(ssh, dict(req, op="inspect"), args)
        if last and not re.fullmatch("[a-f0-9-]{36}", last):
            raise ValueError("无效基准")
        base = fingerprint([last, old])
        new = entries.keys() - old.keys()
        changed = {k for k in entries.keys() & old.keys() if entries[k] != old[k]}
        removed = old.keys() - entries.keys()
        changes = []
        for marker, names in (("+ ", new), ("~ ", changed), ("- ", removed)):
            changes.extend(marker + name[:180] for name in sorted(names)[:max(0, 60-len(changes))])
        size = sum(v[0] for v in entries.values())
        expected = fingerprint(entries)
        digest = fingerprint([req["project"], req["root"]["path"], req["device"], req["mount_id"], expected, base])
        out.update(source_digest=expected, snapshot_id=(last if last and not (new or changed or removed) else req["job"]),
                   added=len(new), changed=len(changed), deleted=len(removed), snapshot_bytes=size,
                   transfer_bytes=sum(entries[k][0] for k in new | changed), changes=changes, digest=digest)
        if (new or changed or removed) and size > args["usable"]:
            return dict(out, shortfall_bytes=size-args["usable"], error="目标盘空间或写入预算不足")
        if not sync:
            return out
        # Two GPUs can confirm the same change before either transfer
        # finishes. Keep the promised snapshot ID and use --copy-dest from
        # the identical version. Never accept a different source or disk.
        identical = req.get("run_digest") == expected and old == entries
        if digest != work["digest"] and not identical:
            raise ValueError("源码、目标盘或基准快照已改变，请重新预览")
        if identical:
            out["snapshot_id"] = req["job"]
        elif not new and not changed and not removed and last:
            out["snapshot"] = os.path.join(req["root"]["path"], ".labherd", "snapshots", req["project"], last)
            return out
        req["nonce"] = secrets.token_hex(16)
        try:
            send_files(ssh, dict(req, op="receive", size=size), stage, last, out["transfer_bytes"], args)
            progress("verify", out["transfer_bytes"], out["transfer_bytes"])
            out.update(remote(ssh, dict(req, op="publish", expected=expected, base=base), args))
        except BaseException:
            try:
                remote(ssh, dict(req, op="clean"), args)
            except Exception:
                raise ValueError("同步未确认，目标机可能残留暂存目录，请检查磁盘后重试") from None
            raise
        return out


def main(args):
    def interrupt(signum, frame):
        raise InterruptedError("准备已取消")

    signal.signal(signal.SIGTERM, interrupt)
    try:
        reply = prepare(args)
        if "snapshot" in reply:
            work = args["work"]
            asset = dict(kind="code", asset_id=work["project_id"], source=work["source_path"],
                         name=work.get("project_name", work["project_id"]))
            req = dict(args["request"], op="location", node=work["target"]["node_id"],
                       asset=asset, copy=os.path.basename(reply["snapshot"]))
            loc = remote(args["ssh"], req, args)
            reply["inventory"] = dict(snapshot_only=True, locations=[loc])
        print(json.dumps(reply))
    except subprocess.CalledProcessError:
        print(json.dumps({"error": "rsync 传输失败，请检查磁盘、配额、SSH 和 rsync 版本"}))
    except (OSError, ValueError, KeyError) as e:
        print(json.dumps({"error": str(e)[:500]}))
