"""Personal Runner. Relay file bytes between two endpoints without local staging."""

import threading
import zlib


class AlreadyPublished(ValueError):
    pass


def permits(root, kind):
    use = "dataset" if kind == "input" else kind
    return not root["uses"] or use in root["uses"]


def match_origin(ep, asset):
    for o in ep["origins"] or []:
        value = o["name"] if o["kind"] == "environment" else o["path"]
        if asset["kind"] == o["kind"] and asset["source"] == value:
            yield o


def endpoint_cmd(ep, req, program):
    data = base64.b64encode(canonical(dict(req, expected=ep["expected"]))).decode("ascii") if req["op"] != "scan" else ""
    # Only a fixed program and a small operation descriptor are passed on argv.
    read = "json.load(sys.stdin)" if req["op"] == "scan" else "json.loads(base64.b64decode(%r))" % data
    packed = base64.b64encode(zlib.compress(base64.b64decode(program))).decode("ascii")
    script = "import base64,zlib;exec(zlib.decompress(base64.b64decode(%r)));reply=endpoint(%s);" % (packed, read)
    script += "print(json.dumps(reply)) if reply is not None else None"
    cmd = ["python3", "-I", "-B", "-c", script]
    return [*ssh_args(ep), "--", ep["ssh"], shlex.join(cmd)] if ep["ssh"] else cmd


def invoke(ep, req, program):
    cmd = endpoint_cmd(ep, req, program)
    data = canonical(req) if req["op"] == "scan" else None
    proc = subprocess.run(cmd, input=data, capture_output=True, check=False)
    if proc.returncode:
        detail = proc.stderr.decode("utf8", "replace").strip().splitlines()
        raise ValueError(ep["id"] + " " + (detail[-1][:300] if detail else "SSH 连接中断"))
    return json.loads(proc.stdout)


def select_root(ep, root, kind):
    for d in ep["roots"] or []:
        if d["path"] == root and permits(d, kind):
            if d["budget"].get("unavailable"):
                raise ValueError("无法核实配额")
            return d
    raise ValueError("未授权该目录或用途")


def drain(pipe, tail, forward=False):
    # Drain SSH diagnostics independently of the payload. Retain only the error tail.
    while chunk := pipe.readline(4096):
        if forward and chunk.startswith(b"LH-PROGRESS "):
            sys.stderr.buffer.write(chunk)
            sys.stderr.buffer.flush()
        else:
            tail.extend(chunk)
            del tail[:-4096]


def receive_stream(dest, request, program, source):
    tail = bytearray()
    with subprocess.Popen(endpoint_cmd(dest, request, program), stdin=source,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as receiver:
        reader = threading.Thread(target=drain, args=(receiver.stderr, tail, True))
        reader.start()
        reply = receiver.stdout.read()
        reader.join()
        if receiver.wait():
            detail = tail.decode("utf8", "replace").strip().splitlines()
            raise ValueError(dest["id"] + " " + (detail[-1][:300] if detail else "SSH 连接中断"))
        return json.loads(reply)


def relay(src, cmd, dest, request, program):
    tail = bytearray()

    with subprocess.Popen(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE) as sender:
        reader = threading.Thread(target=drain, args=(sender.stderr, tail))
        reader.start()
        try:
            try:
                reply = receive_stream(dest, request, program, sender.stdout)
            finally:
                sender.stdout.close()
                sender.wait()
                reader.join()
        except Exception as exc:
            detail = tail.decode("utf8", "replace").strip().splitlines()
            if sender.returncode and detail and b"BrokenPipe" not in tail:
                raise ValueError(src["id"] + " " + detail[-1][:300] + "。" + str(exc)) from exc
            raise
        if sender.returncode or reply.get("verified") != request["job"]:
            raise ValueError("传输未确认，保留来源")
        return reply


def _relay_blocks(src, req, dest, request, program):
    # First claim the target job. A concurrent consumer only observes this
    # claim and never opens the source connection. On resumes the target may
    # acknowledge existing blocks directly over the reverse SSH stream.
    tail, errors = bytearray(), bytearray()
    with subprocess.Popen(endpoint_cmd(dest, request, program), stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as receiver:
        reader = threading.Thread(target=drain, args=(receiver.stderr, tail, True))
        reader.start()
        try:
            line = receiver.stdout.readline()
            reply = json.loads(line) if line else {}
            if reply.get("stream"):
                cmd = endpoint_cmd(src, dict(req, op="transfer_send", compare=reply["compare"]), program)
                with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=receiver.stdin,
                                      stderr=subprocess.PIPE) as sender:
                    receiver.stdin.close()
                    diagnostics = threading.Thread(target=drain, args=(sender.stderr, errors))
                    diagnostics.start()
                    try:
                        # OpenSSH reads ahead on stdin. Forward only the one-byte
                        # replies so it cannot consume the final JSON receipt.
                        while True:
                            prefix = receiver.stdout.read(1)
                            if prefix not in (b"+", b"="):
                                line = prefix + receiver.stdout.readline()
                                break
                            sender.stdin.write(prefix)
                            sender.stdin.flush()
                    finally:
                        sender.stdin.close()
                        diagnostics.join()
                        sender.wait()
                reply = json.loads(line) if line else {}
                if (sender.returncode and errors and b"BrokenPipe" not in errors
                        and "未收到目标机分块确认".encode() not in errors):
                    detail = errors.decode("utf8", "replace").strip().splitlines()
                    raise ValueError(src["id"] + " " + detail[-1][:300])
                if sender.returncode and reply:
                    raise ValueError("来源传输未确认，保留来源")
        finally:
            receiver.stdin.close()
            reader.join()
        if receiver.wait() or not reply:
            detail = tail.decode("utf8", "replace").strip().splitlines()
            raise ValueError(dest["id"] + " " + (detail[-1][:300] if detail else "SSH 连接中断"))
        return reply


def _resume_transfer(args, src, req, dest, request, program):
    cache = args["work"]["target"].get("cache", "")
    if cache not in ("", "tmpfs", "memory"):
        raise ValueError("未知的暂存方式")
    memory = bool(cache == "memory" and args.get("memory") and args.get("run_id"))
    request.update(op="transfer_open", cache=cache, memory=memory, experiment=bool(args.get("run_id")),
                   run_id=args.get("run_id") if memory else None)
    loc, key = request["from"], request["job"]
    size, count = loc["bytes"], loc.get("files", 0)
    try:
        reply = _relay_blocks(src, req, dest, request, program)
    except (OSError, ValueError) as exc:
        # A dropped data connection can lose the ACK even after the detached
        # worker took the lock. Reconcile by ID before considering a retry.
        try:
            reply = invoke(dest, dict(request, op="transfer_poll"), program)
        except (OSError, ValueError):
            raise exc
        if reply.get("stage") not in ("received", "verify", "memory", "persist", "publish"):
            raise exc
        reply["accepted"] = key
    reused = reply.get("reused_bytes", 0)
    if reply.get("accepted") == key:
        progress("received", size, size, count, count, reused_bytes=reused)
        progress("verify", size, size, count, count, reused_bytes=reused)
    elif reply.get("busy") or reply.get("verified") == key:
        progress("reuse", size if reply.get("verified") else 0, size, 0, count, reused_bytes=reused)
    else:
        raise ValueError("目标机未确认接管，保留来源")
    while True:
        if reply.get("verified") == key:
            progress("publish", size, size, count, count, reused_bytes=reused)
            return reply
        if reply.get("stage") == "failed" or reply.get("error"):
            raise ValueError(reply.get("error") or "目标机后台写入失败")
        if memory and reply.get("memory_root"):
            progress("memory", size, size, count, count, reused_bytes=reused)
            return reply
        if reply.get("stage") in ("verify", "persist", "memory", "receive"):
            progress(reply["stage"], reply.get("bytes", 0), size, reply.get("files", 0) if count else 0,
                     count, reused_bytes=reused, bytes_per_second=reply.get("bytes_per_second", 0))
        if reply.get("busy"):
            time.sleep(0.5)
        reply = invoke(dest, dict(request, op="transfer_poll"), program)


def transfer_copy(args, nodes, program):
    work = args["work"]
    op, plan = work["action"], work["storage_work"]
    if op not in ("copy", "move", "clean"):
        raise ValueError("未知的存储操作")
    loc = plan["from"]
    asset = {k: loc[k] for k in ("asset_id", "kind", "name", "source")}
    kind = asset["kind"]
    if kind not in ("code", "environment", "dataset", "input", "output"):
        raise ValueError("未知的存储用途")
    if args.get("discard"):
        if op not in ("copy", "move") or "transfer_endpoint" not in globals():
            raise ValueError("该操作不支持清理传输暂存")
        dest = nodes[work["target"]["node_id"]]
        target = select_root(dest, work["target"]["storage"], kind)
        request = {"owner": plan["owner"], "from": loc, "asset": asset, "node": dest["id"],
                   "root": target, "account": dest["account"], "job": args["job"], "op": "transfer_discard"}
        reply = invoke(dest, request, program)
        if reply.get("already_published"):
            raise AlreadyPublished("目标副本已经发布，未执行取消，请重新盘点")
        if reply.get("discarded") != args["job"]:
            raise ValueError("暂存清理未确认")
        return None
    src = nodes[loc["node_id"]]
    if loc.get("copy_id"):
        root = select_root(src, loc["root"], kind)
    else:
        root = next((o for o in match_origin(src, asset) if o["path"] == loc["path"]), None)
        if not root or kind == "code" or op != "copy":
            raise ValueError("原件只允许从已授权的精确位置复制")
    req = {"owner": plan["owner"], "from": loc, "asset": asset, "node": src["id"],
           "root": root, "account": src["account"], "job": args["job"]}
    transfer = None
    if op != "clean":
        dest = nodes[work["target"]["node_id"]]
        target = select_root(dest, work["target"]["storage"], kind)
        if src == dest and target["path"] == root["path"]:
            raise ValueError("请选择不同的目标位置")
        request = dict(req, root=target, node=dest["id"], account=dest["account"], op="receive")
        # Both endpoints may be remote. Neither host needs credentials for the other.
        if "transfer_endpoint" in globals():
            transfer = _resume_transfer(args, src, req, dest, request, program)
        else:
            cmd = endpoint_cmd(src, dict(req, op="send"), program)
            transfer = relay(src, cmd, dest, request, program)
    if op != "copy":
        progress("clean")
        try:
            reply = invoke(src, dict(req, op="clean"), program)
            if reply.get("removed") != loc["copy_id"]:
                raise ValueError("没有收到清理确认")
        except Exception as exc:
            prefix = "新副本已校验，原副本清理未确认" if op == "move" else "清理未确认"
            raise ValueError(prefix + "，请重新盘点。" + str(exc)) from exc
    return transfer


def scan_sources(args, local, report):
    for asset in args["work"]["storage_work"].get("assets", []):
        path = asset["source"]
        if asset["kind"] != "code" or path not in args["sources"]:
            continue
        try:
            if os.path.realpath(path) != path:
                raise ValueError("源码路径包含符号链接")
            fd = os.open(path, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY)
            try:
                st = os.fstat(fd)
                if [st.st_dev, st.st_ino] != args["sources"][path]:
                    raise ValueError("源码目录身份已改变")
                report["locations"].append(dict(asset, node_id=local, root="", mount=mount_path(fd),
                                                 path=path, version=fingerprint([st.st_dev, st.st_ino]), bytes=0, files=0))
            finally:
                os.close(fd)
        except (ValueError, OSError) as exc:
            report["errors"][local] = str(exc)[:300]


def manage(args, program):
    nodes = {ep["id"]: ep for ep in args["endpoints"]}
    work = args["work"]
    plan, op = work["storage_work"], work["action"]
    report = dict(locations=[], errors={})
    error = ""
    started = time.monotonic()
    transfer = None
    already_published = False
    try:
        checked_id(plan["owner"])
        if op != "scan":
            progress("inspect")
            transfer = transfer_copy(args, nodes, program)
    except Exception as exc:
        already_published = isinstance(exc, AlreadyPublished)
        error = str(exc)[:500] or "存储操作未确认，请重新盘点"
    if not error:
        progress("scan")
    scanning = time.monotonic()
    assets = plan.get("assets", [])
    code = [a for a in assets if a["kind"] == "code"]
    local = next((ep["id"] for ep in nodes.values() if not ep["ssh"]), os.uname().nodename)
    scan_sources(args, local, report)
    for node, ep in nodes.items():
        try:
            origins = [[o, a] for a in assets for o in match_origin(ep, a)]
            req = dict(op="scan", owner=plan["owner"], account=ep["account"], node=node,
                       origins=origins, code=code, roots=ep["roots"] or [], expected=ep["expected"])
            got = invoke(ep, req, program)
            report["locations"].extend(got["locations"])
            if got["errors"]:
                report["errors"][node] = "；".join(got["errors"])[:500]
        except Exception as exc:
            report["errors"][node] = str(exc)[:500] or "节点检查失败"
    message = {"scan": "盘点完成", "copy": "副本已校验", "move": "已校验新副本并清理原副本",
               "clean": "托管副本已清理"}.get(op, "")
    if args.get("discard"):
        message = "已取消，保留来源并清理未发布的暂存"
    if transfer:
        elapsed = transfer["receive_seconds"]
        transferred = plan["from"]["bytes"] - transfer.get("reused_bytes", 0)
        speed = f"（{transferred/elapsed/1e6:.1f} MB/s）" if elapsed >= 1 else ""
        end = time.monotonic()
        phase = "接收并交接" if transfer.get("stage") else "接收与落盘"
        finish = "后台落盘、读回校验与发布" if transfer.get("stage") else "读回校验与发布"
        duration = "本次尝试" if transfer.get("stage") else "任务共"
        if transferred or not transfer.get("stage"):
            message += f"，{phase} {elapsed:.2f} 秒{speed}，{finish} {transfer['verify_seconds']:.2f} 秒"
        message += f"，盘点 {end-scanning:.2f} 秒，{duration} {end-started:.2f} 秒"
        if transfer.get("fallback"):
            message += "。" + transfer["fallback"]
        if transfer.get("reused_bytes"):
            message += f"，复用 {transfer['reused_bytes']} 字节"
    if report["errors"]:
        message += "，部分位置未核实"
    print(json.dumps(dict(report=report, message=error or message, error=error, already_published=already_published)))
