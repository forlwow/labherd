"""Target side of a confirmed experiment. Loaded after probe, snapshot and replica."""

import fcntl
import select
import signal


def _root_at(root, suffix, create):
    base = root["path"]
    if not base.startswith(root["mount"].rstrip("/") + "/") or os.path.normpath(base) != base:
        raise ValueError("运行目录超出授权挂载点")
    return directory(os.path.join(base, ".labherd", suffix), root["mount"], create,
                     root.get("mount_id"), keep=True)


@contextlib.contextmanager
def _area(root, suffix, create=True):
    with _root_at(root, suffix, create) as (parent, partial):
        if root.get("device") is not None and root["device"] != os.fstat(parent).st_dev:
            raise ValueError("实验所在磁盘已改变")
        if partial:
            yield None
            return
        private(parent)
        fd = open_folder(parent, ".")
        try:
            yield fd
        finally:
            os.close(fd)


@contextlib.contextmanager
def _locked(fd):
    fcntl.flock(fd, fcntl.LOCK_EX)
    try:
        yield
    finally:
        fcntl.flock(fd, fcntl.LOCK_UN)


def _exists(fd, name):
    try:
        os.stat(name, dir_fd=fd, follow_symlinks=False)
        return True
    except FileNotFoundError:
        return False


def _file(fd, name, data):
    """Publish control records only after successful fsync, including on disk-full."""
    part = ".writing-" + secrets.token_hex(12)
    try:
        with os.fdopen(os.open(part, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600, dir_fd=fd), "wb") as f:
            f.write(canonical(data))
            f.flush()
            os.fsync(f.fileno())
        os.replace(part, name, src_dir_fd=fd, dst_dir_fd=fd)
        os.fsync(fd)
    finally:
        if _exists(fd, part):
            os.unlink(part, dir_fd=fd)


def _read(fd, name):
    with os.fdopen(plain_fd(fd, name), "rb") as f:
        return json.loads(f.read(65536))


def _free(gpu, retries=0):
    """A failed or incomplete process query cannot establish availability."""
    for _ in range(retries + 1):
        ok, apps = command(["nvidia-smi", "-i", gpu, "--query-compute-apps=pid",
                            "--format=csv,noheader,nounits"])
        if not ok:
            raise ValueError("无法检查目标 GPU 的计算进程。" + apps)
        ok, sample = command(["nvidia-smi", "-i", gpu,
                              "--query-gpu=uuid,memory.used,memory.total,utilization.gpu",
                              "--format=csv,noheader,nounits"])
        row = [field.strip() for field in sample.split(",")]
        if (not ok or len(row) != 4 or row[0] != gpu or not all(x.isdigit() for x in row[1:])
                or not 0 <= int(row[1]) <= int(row[2]) or int(row[2]) == 0 or int(row[3]) > 100):
            raise ValueError("无法核对目标 GPU 的显存和利用率")
        if not apps and int(row[1]) * 10 < int(row[2]) and int(row[3]) < 10:
            return True
        if retries:
            time.sleep(0.5)
    return False


# A separate local process owns both the GPU memory and a file lock. No process
# is signalled using a PID from disk. It exits on release or loss of heartbeats.
_HOLDER = r"""
import ctypes as C, json, os, sys, time, uuid
fd, lock, pipe = map(int, sys.argv[1:])
try:
    lib = C.CDLL("libcuda.so.1")
    def call(fn, *args):
        status = getattr(lib, fn)(*args)
        if status:
            raise ValueError("%s (%d)" % (fn, status))
    call("cuInit", 0)
    dev, ctx = C.c_int(), C.c_void_p()
    call("cuDeviceGet", C.byref(dev), 0)
    uid = C.create_string_buffer(16)
    call("cuDeviceGetUuid", uid, dev)
    if "GPU-" + str(uuid.UUID(bytes=uid.raw)) != os.environ["CUDA_VISIBLE_DEVICES"]:
        raise ValueError("CUDA UUID mismatch")
    call("cuDevicePrimaryCtxRetain", C.byref(ctx), dev)
    call("cuCtxSetCurrent", ctx)
    free, total, data = C.c_size_t(), C.c_size_t(), C.c_uint64()
    call("cuMemGetInfo_v2", C.byref(free), C.byref(total))
    size = free.value - 1024**3
    if size < 1 or free.value < total.value * 0.85:
        raise ValueError("GPU busy")
    call("cuMemAlloc_v2", C.byref(data), C.c_size_t(size))
except Exception as exc:
    os.write(pipe, str(exc).encode()[:256])
    sys.exit(1)
os.write(pipe, b"ready")
os.close(pipe)
try:
    while True:
        with open("hold.keep", "r") as f:
            stamp = json.load(f)
        if not 0 <= time.monotonic() - stamp < 45:
            break
        time.sleep(0.25)
except (OSError, ValueError):
    pass
finally:
    call("cuMemFree_v2", data)
"""


def _release(fd):
    if _exists(fd, "hold.keep"):
        os.unlink("hold.keep", dir_fd=fd)
    if not _exists(fd, "hold.lock"):
        return
    with os.fdopen(plain_fd(fd, "hold.lock"), "rb") as f:
        for _ in range(60):
            try:
                fcntl.flock(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return
            except BlockingIOError:
                time.sleep(0.1)
        raise ValueError("不能核实本次占位进程已退出")


def _hold(fd, gpu):
    lock = os.open("hold.lock", os.O_CREAT | os.O_RDONLY | os.O_NOFOLLOW, 0o600, dir_fd=fd)
    read, write = os.pipe()
    try:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            if not _exists(fd, "hold.keep"):
                raise ValueError("显存占位正在释放")
            _file(fd, "hold.keep", time.monotonic())
            return
        if not _free(gpu):
            raise _Occupied()
        _file(fd, "hold.keep", time.monotonic())
        proc = subprocess.Popen([sys.executable, "-I", "-B", "-c", _HOLDER, str(fd), str(lock), str(write)],
                                pass_fds=(fd, lock, write), cwd="/proc/self/fd/%d" % fd,
                                env=dict(os.environ, CUDA_VISIBLE_DEVICES=gpu),
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, start_new_session=True)
        os.close(write)
        write = None
        msg = os.read(read, 256) if select.select([read], [], [], 12)[0] else b"timeout"
        if msg != b"ready":
            if proc.poll() is None:
                proc.kill()
                proc.wait()
            if msg == b"GPU busy":
                raise _Occupied()
            raise ValueError("临时显存占位失败。" + msg.decode("utf8", "replace"))
    finally:
        for handle in (read, write, lock):
            if handle is not None:
                os.close(handle)


def _image(req):
    ok, image = command(DOCKER + ["image", "inspect", "--format", "{{.Id}}", "--", req["image"]])
    if not ok or not re.fullmatch("sha256:[0-9a-f]{64}", image):
        raise ValueError("请检查 Docker 权限并提前导入本机实验镜像。" + image[:240])
    if req.get("image_id") and image != req["image_id"]:
        raise ValueError("实验镜像已变化，请重新预览")
    return image


def _lookup_container(reference):
    ok, reply = command(DOCKER + ["container", "inspect", "--format", "{{json .}}", "--", reference])
    if not ok:
        if reply.endswith(("No such container: " + reference, "No such object: " + reference)):
            return None
        raise ValueError("无法读取实验容器状态。" + reply)
    return json.loads(reply)


def _inspect_container(name, binding, expected=""):
    data = _lookup_container(name)
    if data is None:
        return None
    labels = data["Config"].get("Labels") or {}
    if (not re.fullmatch("[0-9a-f]{64}", data["Id"]) or data["Name"] != "/" + name
            or (expected and data["Id"] != expected)
            or labels.get("labherd.identity") != binding):
        raise ValueError("容器归属或身份不符，拒绝操作")
    return data


def _stop(container):
    ok, message = command(DOCKER + ["stop", "--time", "5", container["Id"]], 15)
    if not ok:
        raise ValueError("未能确认停止实验。" + message)


# Diagnostic evidence is best effort. No log can determine the container state,
# delay cancellation, or turn a confirmed exit into an uncertain one.
def _diagnose(req, result, state):
    from datetime import datetime, timezone
    if result["state"] not in ("running", "succeeded", "failed"):
        return
    root = req.get("output_root")
    samples = []
    if root and _run_base(root, req) + "/output" == result.get("output_path"):
        try:
            with _area(root, "runs/" + req["id"] + "/logs", False) as logs:
                if logs is not None:
                    for name in ("stderr.log", "stdout.log"):
                        try:
                            with os.fdopen(plain_fd(logs, name), "rb") as f:
                                st = os.fstat(f.fileno())
                                if (not st.st_size or st.st_nlink != 1 or st.st_uid != os.geteuid()
                                        or mount_id(f.fileno()) != mount_id(logs)):
                                    continue
                                stamp = datetime.fromtimestamp(st.st_mtime, timezone.utc).isoformat()
                                result["last_output_at"] = max(result.get("last_output_at", ""), stamp)
                                f.seek(max(0, st.st_size - 32768))
                                samples.append(f.read(32768).decode("utf-8", errors="replace"))
                        except (OSError, ValueError, OverflowError):
                            continue
        except (OSError, ValueError):
            pass
    failed = result["state"] == "failed"
    code = result.get("exit_code")
    if state.get("OOMKilled"):
        result["diagnosis"] = dict(kind="host_oom", summary="容器因系统内存不足被终止", evidence="Docker OOMKilled")
    elif failed and code == 137:
        result["diagnosis"] = dict(kind="killed", summary="可能被强制终止，原因待核实", evidence="exit 137")
    elif failed and code in (126, 127):
        result["diagnosis"] = dict(kind="launch", summary="请核对程序路径和执行权限", evidence="exit " + str(code))
    else:
        diagnosis = _classify([state.get("Error") or ""] + samples, failed)
        if diagnosis:
            result["diagnosis"] = diagnosis
        elif failed and code == 74:
            result["diagnosis"] = dict(kind="io", summary="可能发生日志写入故障，请检查磁盘或程序退出原因",
                                       evidence="exit 74")


def _classify(samples, failed):
    # Use the final exception of a chained traceback. Warnings are observations,
    # including when the program handles its own error and returns success.
    patterns = [
        (r"torch\.cuda\.OutOfMemoryError\b|CUDA (?:error: )?out of memory\b|CUDA_ERROR_OUT_OF_MEMORY",
         "cuda_oom", "GPU 显存不足"),
        (r"No space left on device|Disk quota exceeded|\[Errno (?:28|122)\]|磁盘空间不足|写入配额耗尽",
         "disk_full", "磁盘空间或写入配额不足"),
        (r"FileNotFoundError:|No such file or directory", "missing_file", "找不到文件或目录"),
        (r"PermissionError:|Permission denied", "permission", "权限不足"),
        (r"^(?:[\w.]+\.)?([A-Za-z_][\w]{0,70}(?:Error|Exception)|Exception):", "exception", "程序异常"),
    ]
    for sample in samples:
        # Limit work even for a terminal dumping huge numbers of progress updates.
        if not sample:
            continue
        for raw in reversed(sample.splitlines()[-200:]):
            line = re.sub(r"\x1b\[[0-9;]*m", "", raw[:1024]).strip()
            for expr, kind, label in patterns:
                match = re.search(expr, line, flags=re.I)
                if not match:
                    continue
                if kind == "exception":
                    label += " · " + match.group(1)
                evidence = "".join(c if c.isprintable() else " " for c in line)[:400]
                return dict(kind=kind, summary=label if failed else "输出中出现" + label, evidence=evidence)
    return None


def _terminal_state(container):
    state = container["State"]
    times = {}
    for src, key in (("StartedAt", "started_at"), ("FinishedAt", "finished_at")):
        stamp = state.get(src)
        if stamp and not stamp.startswith("0001-") and (src == "StartedAt" or state["Status"] == "exited"):
            times[key] = stamp
    if state["Status"] == "exited":
        code = state["ExitCode"]
        failed = code != 0 or bool(state.get("Error")) or state.get("OOMKilled")
        return dict(times, container=container["Id"], exit_code=code, state="failed" if failed else "succeeded",
                    message=state.get("Error", "")[:300] or ("训练异常退出，请检查日志" if failed else "训练已结束"))
    if state["Status"] == "running":
        return dict(times, container=container["Id"], state="running", message="训练容器正在运行")
    return dict(times, container=container["Id"], state="unknown", message="容器状态待核实 " + state["Status"])


def _drop_check(name, binding):
    check = _inspect_container(name + "-check", binding)
    if check:
        ok, error = command(DOCKER + ["rm", "-f", check["Id"]], 12)
        if not ok and _inspect_container(name + "-check", binding, check["Id"]):
            raise ValueError("未能回收验证容器。" + error)


def _reap_check(fd, name, binding):
    # Never take over verification from a live, possibly slow build. Holding
    # the experiment's control lock prevents a new check while we inspect.
    if not _exists(fd, "prepare.lock"):
        return
    with os.fdopen(plain_fd(fd, "prepare.lock"), "rb") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return
        _drop_check(name, binding)


def _confirm_host(gpu):
    if gpu not in [item["uuid"] for item in host_gpu(None)[0]]:
        raise ValueError("当前主机无法核实目标 GPU，不能确认取消")


def _status(req, fd, name, binding, cancel):
    """Run with the short control lock held, serializing cancellation and start."""
    created = _exists(fd, "launch.json")
    record = _read(fd, "launch.json") if created else {}
    known = record.get("container", "")
    if req.get("container") and known and req["container"] != known:
        raise ValueError("记录的训练容器已变化")
    container = _inspect_container(name, binding, known or req.get("container"))
    if container and not created:
        raise ValueError("容器缺少本地启动记录，拒绝操作")
    if cancel:
        if created and not container:
            _confirm_host(req["gpu"])
        _release(fd)
        if not _exists(fd, "cancel"):
            try:
                _file(fd, "cancel", bool(container and container["State"]["Status"] != "exited"))
            except OSError:
                # Existing experiments must remain stoppable when the disk is full.
                if not created or not container:
                    raise
        _drop_check(name, binding)
    elif not created:
        _reap_check(fd, name, binding)
    if not container:
        # Someone may have removed the stopped container. Only an explicit,
        # durable cancellation can close that record. A rename or a failed
        # Docker query must never be mistaken for removal.
        identifier = known or req.get("container")
        if cancel and created and _exists(fd, "cancel") and isinstance(_read(fd, "cancel"), bool):
            # create and start share this lock with cancellation. We persist
            # the full ID before start, so this exact intent cannot have run.
            if (not identifier and set(record) == {"output_path", "operator"}
                    and isinstance(record["output_path"], str) and os.path.isabs(record["output_path"])
                    and isinstance(record["operator"], str) and record["operator"]):
                return dict(state="canceled", message="容器创建中断，已取消启动，保留已写入的文件")
            if identifier and re.fullmatch("[0-9a-f]{64}", identifier) and _lookup_container(identifier) is None:
                return dict(state="canceled", container=identifier,
                            message="目标机已无对应名称和 ID 的训练容器，已取消实验，无法核实退出码")
        if created or req.get("container"):
            return dict(state="unknown", message="有启动记录但容器已不可见，不会自动重跑")
        if _exists(fd, "cancel"):
            return dict(state="canceled", message="已取消启动，保留已写入的文件")
        return dict(state="missing", message="未发现启动记录")
    result = _terminal_state(container)
    if cancel and container["State"]["Status"] in ("running", "paused", "restarting"):
        _stop(container)
        container = _inspect_container(name, binding, container["Id"])
        if container is None:
            return dict(state="unknown", message="停止后无法核实容器身份")
        result = _terminal_state(container)
        if result["state"] in ("failed", "succeeded"):
            result.update(state="canceled", message="训练已停止，保留已有输出")
    elif (cancel or _exists(fd, "cancel")) and container["State"]["Status"] == "created":
        result.update(state="canceled", message="容器尚未启动，已取消实验")
    elif _exists(fd, "cancel") and _read(fd, "cancel") and result["state"] in ("failed", "succeeded"):
        result.update(state="canceled", message="训练已停止，保留已有输出")
    result.update(operator=record.get("operator", ""), output_path=record.get("output_path", ""))
    _diagnose(req, result, container["State"])
    return result


# Training owns its output streams on the target even when the Runner detaches.
# A log write error must surface as a nonzero container exit, even for a script
# that catches its own errors while writing stdout.
_TRAIN = r"""
import os, selectors, signal, subprocess, sys
os.umask(0o077)
def io_failure(kind, value, trace):
    if issubclass(kind, OSError):
        # The log filesystem itself may be full, including at fsync/close.
        os._exit(74)
    sys.__excepthook__(kind, value, trace)
sys.excepthook = io_failure
with open("/labherd/logs/stdout.log", "xb") as out, open("/labherd/logs/stderr.log", "xb") as err, open("/labherd/logs/combined.log", "xb") as combined:
    try:
        p = subprocess.Popen(sys.argv[1:], stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
    except OSError as exc:
        for f in (err, combined):
            f.write(("Failed to start training: %s\n" % exc).encode("utf-8", errors="replace"))
            f.flush()
            os.fsync(f.fileno())
        sys.exit(127 if isinstance(exc, FileNotFoundError) else 126)
    def forward(signum, frame):
        if p.poll() is None:
            os.killpg(p.pid, signum)
    signal.signal(signal.SIGTERM, forward)
    try:
        with selectors.DefaultSelector() as sel:
            sel.register(p.stdout, selectors.EVENT_READ, out)
            sel.register(p.stderr, selectors.EVENT_READ, err)
            while sel.get_map():
                for event, _ in sel.select():
                    data = os.read(event.fd, 65536)
                    if data:
                        event.data.write(data)
                        event.data.flush()
                        combined.write(data)
                        combined.flush()
                    else:
                        sel.unregister(event.fd)
        code = p.wait()
        for f in (out, err, combined):
            os.fsync(f.fileno())
    finally:
        forward(signal.SIGKILL, None)
sys.exit(code if code >= 0 else 128 - code)
"""

_RUNTIME = r"""
import importlib.util, json, os, sys, shutil, subprocess
prefix = os.environ.get("CONDA_PREFIX")
if prefix and os.path.realpath(sys.prefix) != os.path.realpath(prefix):
    raise RuntimeError("Conda prefix mismatch " + sys.prefix)
info = [sys.version, prefix]
if importlib.util.find_spec("torch") is not None:
    import torch
    if not torch.cuda.is_available() or torch.cuda.device_count() != 1:
        raise RuntimeError("PyTorch cannot access one CUDA device")
    torch.ones(1, device="cuda").sum().item()
    info += [torch.__version__, torch.version.cuda, torch._C._GLIBCXX_USE_CXX11_ABI]
for tool in ("nvcc", "c++"):
    if shutil.which(tool):
        info.append(subprocess.check_output([tool, "--version"]).decode(errors="replace")[:512])
print(json.dumps(info))
"""

_PDVC = r"""
import torch, MultiScaleDeformableAttention as op
v = torch.arange(16, dtype=torch.float32, device="cuda").reshape(1, 4, 1, 4)
shape = torch.tensor([[2, 2]], device="cuda", dtype=torch.long)
start = torch.zeros(1, device="cuda", dtype=torch.long)
loc = torch.full((1, 1, 1, 1, 1, 2), 0.5, device="cuda")
attn = torch.ones((1, 1, 1, 1, 1), device="cuda")
args = (v, shape, start, loc, attn)
result = op.ms_deform_attn_forward(*args, 1)
if not torch.allclose(result, v.mean(1)):
    raise RuntimeError("CUDA forward sample mismatch")
grad = op.ms_deform_attn_backward(*args, torch.ones_like(result), 1)
if (len(grad) != 3 or not all(torch.isfinite(g).all() for g in grad)
        or not torch.allclose(grad[0], torch.full_like(v, 0.25))):
    raise RuntimeError("CUDA backward sample mismatch")
"""


def _path(value):
    if (not value.startswith("/") or value.startswith("//") or value == "/" or os.path.normpath(value) != value
            or not value.isprintable() or any(c in value for c in ',"')):
        raise ValueError("实验挂载需要规范的绝对路径，不能包含逗号或双引号")
    return value


def _bind(src, dst, writable=False):
    return ["--mount", "type=bind,src=%s,dst=%s,bind-recursive=disabled%s" %
            (_path(src), _path(dst), "" if writable else ",readonly")]


def _runtime_paths(req):
    paths, mounts, search, toolkit = [], [], [], ""
    for index, path in enumerate(req.get("libraries") or []):
        actual = os.path.realpath(_path(path))
        st = os.stat(actual)
        if stat.S_ISDIR(st.st_mode):
            dest = path
            search.extend([dest, dest + "/lib64"])
            if os.path.isfile(actual + "/bin/nvcc"):
                toolkit = dest
        elif stat.S_ISREG(st.st_mode):
            folder = "/labherd/libs/" + str(index)
            dest = folder + "/" + os.path.basename(path)
            search.append(folder)
        else:
            raise ValueError("额外运行库必须是已授权的普通文件或目录")
        mounts += _bind(actual, dest)
        paths.append([actual, dest, st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns])
    return paths, mounts, search, toolkit


def _inspect_mounts(req):
    source = _path(req["source"])
    destinations = [_path(i["dest"]) for i in req.get("inputs") or []]
    if req.get("output"):
        destinations.append(_path(req["output"]))
    for path in destinations + [source]:
        if any((path + "/").startswith(p) for p in ("/labherd/", "/proc/", "/dev/", "/sys/")):
            raise ValueError("项目路径与容器保留路径冲突")
    for i, path in enumerate(destinations):
        if ((source + "/").startswith(path + "/")
                or any(os.path.commonpath([path, d]) in (path, d) for d in destinations[i + 1:])):
            raise ValueError("运行时输入、输出或代码目录相互冲突")
    if req.get("env_prefix"):
        _path(req["env_prefix"])
    if not req.get("argv") or not req["argv"][0]:
        raise ValueError("缺少实验启动命令")


def _check_mounts(req, directories, libs):
    for path, handle in directories:
        if os.path.realpath(path) != path or not os.path.samestat(os.stat(path), os.fstat(handle)):
            raise ValueError("执行前实验目录已改变")
    for item in req.get("inputs") or []:
        path = item["path"]
        fd = os.open(path, os.O_PATH | os.O_NOFOLLOW)
        try:
            st = os.fstat(fd)
            if (not (stat.S_ISDIR(st.st_mode) or stat.S_ISREG(st.st_mode))
                    or os.path.realpath(path) != path or [st.st_dev, st.st_ino] != item["identity"]
                    or mount_id(fd) != item["mount_id"]):
                raise ValueError("输入或环境的目录身份、挂载已改变")
        finally:
            os.close(fd)
    if _runtime_paths(req)[0] != libs:
        raise ValueError("运行库已变化")


def _verify_inputs(req):
    # The bridge already hashed the complete payload. Compare every inode,
    # size, ctime, mode and link again after waiting/building, before start.
    for item in req.get("inputs") or []:
        args = dict(owner=req["owner"], root=item["root"], node="")
        with folder(args) as fd:
            if fd is None:
                raise ValueError("实验输入已移除")
            loc, _ = observe_copy(args, fd, item["copy_id"])
            if (loc["version"] != item["version"] or loc["path"] != item["path"]
                    or any(loc[k] != v for k, v in item["asset"].items())):
                raise ValueError("实验输入或环境在等待期间已改变，未启动实验")


def _base_command(req, binding, work, output, temp, libs):
    _, linked, search, toolkit = libs
    prefix = req.get("env_prefix") or ""
    data_dest = req.get("output") or "/labherd/output"
    cmd = ["--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
           "--security-opt=no-new-privileges", "--log-driver=none", "--init", "--shm-size=1g",
           "--label", "labherd.identity=" + binding, "--workdir", req["source"],
           "--user", "%d:%d" % (os.geteuid(), os.getegid()), "--gpus", "device=" + req["gpu"]]
    cmd += _bind(work, req["source"], True) + _bind(output, data_dest, True) + _bind(temp, "/tmp", True)
    for item in req.get("inputs") or []:
        cmd += _bind(item["path"], item["dest"])
    cmd += linked
    env = {"HOME": "/tmp/home", "PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
           "PYTHONUNBUFFERED": "1", "PYTHONDONTWRITEBYTECODE": "1", "PYTHONNOUSERSITE": "1",
           "LABHERD_BUILD_DIR": "/labherd/build", "LABHERD_OUTPUT": data_dest, "LABHERD_RUN_ID": req["id"],
           "TORCH_EXTENSIONS_DIR": "/tmp/torch_extensions", "CUDA_CACHE_PATH": "/tmp/cuda",
           "MAX_JOBS": "2", "NVIDIA_DRIVER_CAPABILITIES": "compute,utility"}
    if toolkit:
        env["CUDA_HOME"] = toolkit
        env["PATH"] = toolkit + "/bin:" + env["PATH"]
    if prefix:
        env["CONDA_PREFIX"] = prefix
        env["PATH"] = prefix + "/bin:" + env["PATH"]
        search = search + [prefix + "/lib"]
    if search:
        env["LD_LIBRARY_PATH"] = ":".join(search + ["/usr/local/nvidia/lib", "/usr/local/nvidia/lib64",
                                                    "/usr/local/cuda/lib64"])
    for key, val in env.items():
        cmd += ["--env", key + "=" + val]
    return cmd


def _build_mount(path, write=False):
    if not path:
        return []
    return _bind(path, "/labherd/build", write) + ["--env", "PYTHONPATH=/labherd/build"]


def _must_continue(fd):
    if _exists(fd, "cancel"):
        raise ValueError("本次实验已取消")
    if not 0 <= time.monotonic() - _read(fd, "runner.keep") < 45:
        raise ValueError("准备期间 Runner 失联，未启动训练")


class _Occupied(Exception):
    pass


def _check_program(fd, name, binding, image, opts, argv, logs, gpu):
    """Run a named, stoppable check. Keep stdout/stderr bounded in memory."""
    key = name + "-check"
    env = dict(os.environ, LC_ALL="C")
    for k in ("DOCKER_CONTEXT", "DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"):
        env.pop(k, None)
    log = os.open("check-" + secrets.token_hex(6) + ".log",
                  os.O_RDWR | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=logs)
    with os.fdopen(log, "w+b") as out:
        cid = None
        try:
            with _locked(fd):
                _must_continue(fd)
                ok, reply = command(DOCKER + ["create", "--name", key, *opts,
                                               "--entrypoint", argv[0], image, *argv[1:]], 30)
                if not ok or not re.fullmatch("[a-f0-9]{64}", reply):
                    raise ValueError("无法创建验证容器。" + reply[:300])
                cid = reply
                if not _free(gpu, retries=3):
                    raise _Occupied()
                _must_continue(fd)
                proc = subprocess.Popen(DOCKER + ["start", "--attach", cid], stdin=subprocess.DEVNULL,
                                        stdout=out, stderr=subprocess.STDOUT, env=env)
            with proc:
                try:
                    while proc.poll() is None:
                        _must_continue(fd)
                        try:
                            proc.wait(1)
                        except subprocess.TimeoutExpired:
                            pass
                except BaseException:
                    proc.kill()
                    raise
            os.fsync(out.fileno())
            out.seek(max(0, out.tell() - 2048))
            tail = out.read().decode("utf8", errors="replace").strip()
            got = _inspect_container(key, binding, cid)
            if got is None or got["State"]["Status"] != "exited":
                raise ValueError("验证容器退出状态未确认。" + tail[-300:])
            return proc.returncode == 0 and got["State"]["ExitCode"] == 0, tail
        finally:
            if not cid or not command(DOCKER + ["rm", "-f", cid], 12)[0]:
                _drop_check(name, binding)


def _operators(req, entries, image, device, libs, check, cache_path, cache):
    python = req["env_prefix"] + "/bin/python" if req.get("env_prefix") else "python3"
    passed, runtime = check([python, "-c", _RUNTIME])
    if not passed:
        raise ValueError("Python、Conda 或 CUDA 验证失败。" + runtime[-360:])
    build, test = req.get("build"), req.get("test")
    if "pdvc/ops/setup.py" in entries:
        test = test or [python, "-c", _PDVC]
        build = build or [python, "-c", "import os,sys;os.chdir('pdvc/ops');"
                          "os.execv(sys.executable,[sys.executable,'setup.py','build_ext',"
                          "'--build-lib','/labherd/build','--build-temp','/tmp/build'])"]
    if not build and not test:
        return "", "Python / CUDA"
    native = {k: v for k, v in entries.items() if k.endswith((".h", ".hpp", ".cuh", ".cu", ".c", ".cpp",
                                                              ".cc", ".cxx", "setup.py", "CMakeLists.txt"))}
    # Explicit project-specific build hooks may read any file in the
    # snapshot. The built-in extension only consumes native sources/setup.
    if req.get("build"):
        native = req["digest"]
    key = fingerprint([req["owner"], req["source"], native, build, test, runtime, image, device["compute_cap"],
                       libs, [i["content"] for i in req.get("inputs") or [] if i["kind"] == "environment"]])
    final = os.path.join(cache_path, key)
    if _exists(cache, key):
        cached = open_folder(cache, key)
        try:
            private(cached)
            if test and not check(test, final)[0]:
                raise ValueError("缓存算子验证失败，请检查工具链和测试命令")
            return final, "cache " + key
        finally:
            os.close(cached)
    prebuilt = ""
    if test:
        passed, detail = check(test)
        if passed:
            return "", "prebuilt " + key
        if not build:
            raise ValueError("算子测试失败。" + detail[-360:])
        prebuilt = "原算子测试失败。" + detail[-170:] + "。"
    name = ".incoming-" + secrets.token_hex(12)
    path = os.path.join(cache_path, name)
    os.mkdir(name, 0o700, dir_fd=cache)
    try:
        try:
            passed, detail = check(build, path, True)
        except ValueError as exc:
            raise ValueError(prebuilt + "算子编译失败。" + str(exc)[-190:]) from exc
        if not passed:
            raise ValueError(prebuilt + "算子编译失败。" + detail[-(190 if prebuilt else 360):])
        stage = open_folder(cache, name)
        try:
            if not manifest(stage, flush=True):
                raise ValueError(prebuilt + "编译未向 LABHERD_BUILD_DIR 写入文件")
            if test:
                passed, detail = check(test, path)
                if not passed:
                    raise ValueError(prebuilt + "新编译算子验证失败。" + detail[-190:])
            os.fsync(stage)
        finally:
            os.close(stage)
        with _locked(cache):
            if not _exists(cache, key):
                os.rename(name, key, src_dir_fd=cache, dst_dir_fd=cache)
                os.fsync(cache)
                name = None
        return final, "built " + key
    finally:
        if name:
            remove_tree(cache, name)


def _run_base(root, req):
    return os.path.join(root["path"], ".labherd", "runs", req["id"])


def _discard_work(ctl, stage, workfd, name, binding):
    # Never remove a tree that might have been passed to a training process.
    # A check interrupted during Docker startup is also ambiguous until reaped.
    if not _exists(ctl, "launch.json") and not _inspect_container(name + "-check", binding):
        remove_tree(ctl, stage, workfd)


def _work(req, ctl, stack, name, binding):
    source = _path(req["snapshot"])
    snapshots = os.path.join(req["root"]["path"], ".labherd", "snapshots")
    if os.path.commonpath([source, snapshots]) != snapshots:
        raise ValueError("代码快照不在目标磁盘")
    with directory(source, req["root"]["mount"], False, req["root"]["mount_id"]) as (src, partial):
        if partial:
            raise ValueError("代码快照不可用")
        private(src)
        space_check(ctl, dict(req["root"]), req["snapshot_bytes"], False)
        stage = "work-" + secrets.token_hex(8)
        os.mkdir(stage, 0o700, dir_fd=ctl)
        workfd = open_folder(ctl, stage)
        stack.callback(os.close, workfd)
        stack.callback(_discard_work, ctl, stage, workfd, name, binding)
        entries = manifest(src, stage="/proc/self/fd/%d" % workfd)
        if (not entries or fingerprint(entries) != req["digest"] or
                sum(v[0] for v in entries.values()) != req["snapshot_bytes"]
                or manifest(workfd, flush=True) != entries):
            raise ValueError("代码工作副本与预览不符，未启动实验")
        os.fsync(workfd)
    return stage, entries


def _launch(req, fd, name, binding, device):
    root, dest, cache_root = req["root"], req["output_root"], req["cache_root"]
    code_base, out_base = _run_base(root, req), _run_base(dest, req)
    cache_path = os.path.join(cache_root["path"], ".labherd", "build", req["owner"])
    with _locked(fd):
        status = _status(req, fd, name, binding, False)
        if status["state"] != "missing":
            return status
        _file(fd, "runner.keep", time.monotonic())
    image = _image(req)
    _inspect_mounts(req)
    libs = _runtime_paths(req)
    if fingerprint(libs[0]) != req["libraries_digest"]:
        raise ValueError("授权的运行库已改变，请重新预览")
    progress("building")
    with contextlib.ExitStack() as stack:
        dirs = [(code_base, fd)]
        def area(r, label, path):
            handle = stack.enter_context(_area(r, label))
            space_check(handle, dict(r), 1, False)
            dirs.append((path, handle))
            return handle

        sub = "runs/" + req["id"]
        output = area(dest, sub + "/output", out_base + "/output")
        logs = area(dest, sub + "/logs", out_base + "/logs")
        temp = area(root, sub + "/tmp", code_base + "/tmp")
        area(root, sub + "/tmp/home", code_base + "/tmp/home")
        record = area(dest, sub, out_base)
        cache = area(cache_root, "build/" + req["owner"], cache_path)
        with _locked(fd):
            _must_continue(fd)
        if not req.get("hold") and not _free(req["gpu"], retries=3):
            raise _Occupied()
        _verify_inputs(req)
        stage, entries = _work(req, fd, stack, name, binding)
        # Never reuse a workspace modified by a previous attempt. Keep the
        # published input snapshot entirely outside the writable container.
        work = code_base + "/" + stage
        area(root, sub + "/" + stage, work)
        opts = _base_command(req, binding, work, out_base + "/output", code_base + "/tmp", libs)
        # Keep an optional reservation while copying a large project. The
        # first verification container also needs the device, so hand it off
        # now and recheck immediately before every Docker start.
        with _locked(fd):
            _must_continue(fd)
            _release(fd)

        def verify(argv, build="", write=False):
            _check_mounts(req, dirs, libs[0])
            return _check_program(fd, name, binding, image, opts + _build_mount(build, write), argv, logs, req["gpu"])

        ok, uuid_out = verify(["nvidia-smi", "--query-gpu=uuid", "--format=csv,noheader"])
        if not ok or uuid_out != req["gpu"]:
            raise ValueError("验证容器未能隔离选定的单张 GPU。" + uuid_out[-240:])
        compiled, operator = _operators(req, entries, image, device, libs[0], verify, cache_path, cache)
        if compiled:
            area(cache_root, "build/" + req["owner"] + "/" + os.path.basename(compiled), compiled)
        progress("starting")
        # An external user may have started a job during the build or probe.
        _verify_inputs(req)
        if not _free(req["gpu"], retries=3):
            raise _Occupied()
        with _locked(fd):
            _must_continue(fd)
            _check_mounts(req, dirs, libs[0])
            for root_item, handle in ((dest, output), (dest, logs), (root, temp)):
                space_check(handle, dict(root_item), 1, False)
            if _exists(fd, "launch.json"):
                return _status(req, fd, name, binding, False)
            run = dict(id=req["id"], gpu=req["gpu"], image_id=image, output_path=out_base + "/output",
                       operator=operator, argv=req["argv"], snapshot=req["snapshot"], digest=req["digest"],
                       work=work, source=req["source"], output=req.get("output"), inputs=req.get("inputs"),
                       libraries=libs[0], build=compiled)
            _file(record, "manifest.json", run)
            launch = dict(output_path=run["output_path"], operator=operator)
            _file(fd, "launch.json", launch)
            python = req["env_prefix"] + "/bin/python" if req.get("env_prefix") else "python3"
            ok, cid = command(DOCKER + ["create", "--name", name, *opts, *_build_mount(compiled),
                                         *_bind(out_base + "/logs", "/labherd/logs", True),
                                         "--entrypoint", python, image, "-I", "-B", "-c", _TRAIN, *req["argv"]], 30)
            if not ok or not re.fullmatch("[a-f0-9]{64}", cid):
                # An interrupted create is uncertain. It cannot have started
                # training because only the separate, gated start can do so.
                if not ok and cid != "执行超时" and _inspect_container(name, binding) is None:
                    os.unlink("launch.json", dir_fd=fd)
                    raise ValueError("创建实验容器失败。" + cid[:300])
                return dict(state="unknown", message="实验容器创建结果待核实。" + cid[:240])
            launch["container"] = cid
            _file(fd, "launch.json", launch)
            _check_mounts(req, dirs, libs[0])
            _must_continue(fd)
            if not _free(req["gpu"], retries=3):
                if not command(DOCKER + ["rm", cid], 12)[0]:
                    return dict(state="unknown", message="交接遇到冲突，无法确认未启动容器已回收")
                os.unlink("launch.json", dir_fd=fd)
                os.fsync(fd)
                raise _Occupied()
            ok, detail = command(DOCKER + ["start", cid], 30)
            result = _status(req, fd, name, binding, False)
            if not ok and result["state"] == "unknown":
                result.update(message="启动结果待核实。" + detail[:240])
            return result


@contextlib.contextmanager
def _interruptible():
    def interrupt(signum, frame):
        for sig in old:
            signal.signal(sig, signal.SIG_IGN)
        raise InterruptedError("准备期间连接中断")
    old = {sig: signal.getsignal(sig) for sig in (signal.SIGTERM, signal.SIGHUP)}
    try:
        for sig in old:
            signal.signal(sig, interrupt)
        yield
    finally:
        for sig, handler in old.items():
            signal.signal(sig, handler)


def _host_request(req):
    os.umask(0o077)
    owner, identifier = checked_id(req["owner"]), checked_id(req["id"])
    op, gpu, root = req["op"], req["gpu"], req["root"]
    account = pwd.getpwuid(os.geteuid()).pw_name
    if req.get("account") and account != req["account"]:
        raise ValueError("登录账号与个人配置不符")
    if op in ("inspect", "launch", "hold"):
        devices, status = host_gpu(req.get("expected"))
        if status["status"] != "pass" or gpu not in [d["uuid"] for d in devices]:
            raise ValueError("目标节点的设备清单与监控不符")
        device = next(d for d in devices if d["uuid"] == gpu)
    if op == "inspect":
        _inspect_mounts(req)
        return dict(image_id=_image(req), output_path=_run_base(req["output_root"], req) + "/output",
                    libraries_digest=fingerprint(_runtime_paths(req)[0]))
    if op == "cancel":
        with _area(root, "runs/" + identifier, False) as fd:
            if fd is None or not _exists(fd, "owner.json"):
                _confirm_host(gpu)
    binding = fingerprint([owner, identifier, gpu, account, os.geteuid(), root["path"]])
    name = "labherd-" + identifier
    with _area(root, "runs/" + identifier, op in ("hold", "launch", "cancel")) as fd:
        if fd is None:
            if op == "status" and (req.get("container") or _inspect_container(name, binding)):
                return dict(state="unknown", message="训练容器的控制目录不可用")
            return dict(state="missing", message="未发现启动记录")
        with _locked(fd):
            if not _exists(fd, "owner.json"):
                if req.get("container") or _exists(fd, "launch.json"):
                    raise ValueError("缺少已有实验的归属记录，无法核实容器")
                if op not in ("hold", "launch", "cancel"):
                    return dict(state="missing", message="未找到实验归属")
                _file(fd, "owner.json", binding)
            if _read(fd, "owner.json") != binding:
                raise ValueError("本地实验归属或 GPU 不匹配")
            if op in ("cancel", "status"):
                return _status(req, fd, name, binding, op == "cancel")
            if op == "release":
                _release(fd)
                return dict(state="starting", message="已释放本次占位")
            if _exists(fd, "cancel"):
                return dict(state="canceled", message="本次实验已取消")
            if op == "renew":
                if not _exists(fd, "launch.json"):
                    _file(fd, "runner.keep", time.monotonic())
                    if _exists(fd, "hold.keep"):
                        _file(fd, "hold.keep", time.monotonic())
                return dict(state="starting", message="已确认准备进程在线")
            if op == "hold" and req.get("hold"):
                if _exists(fd, "launch.json"):
                    return _status(req, fd, name, binding, False)
                try:
                    _hold(fd, gpu)
                except _Occupied:
                    _release(fd)
                    return dict(state="waiting", message="目标 GPU 已占用，等待空闲后再尝试占位")
                return dict(state="starting", message="已在目标卡临时占位")
            if op != "launch":
                raise ValueError("未授权的实验操作")
        with os.fdopen(os.open("prepare.lock", os.O_CREAT | os.O_RDONLY | os.O_NOFOLLOW,
                               0o600, dir_fd=fd), "rb") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                return dict(state="starting", message="本实验正在准备，请等待")
            try:
                with _interruptible():
                    return _launch(req, fd, name, binding, device)
            except _Occupied:
                return dict(state="waiting", message="交接时检测到其他占用，保留已准备文件")
            except Exception as exc:
                with _locked(fd):
                    if _exists(fd, "launch.json"):
                        return dict(state="unknown", message=("启动状态待核实。" + str(exc))[:400])
                    if _exists(fd, "cancel"):
                        return dict(state="canceled", message="已取消启动，保留已写入的文件")
                    failure = dict(state="failed", message=str(exc)[:400])
                    diagnosis = _classify([str(exc)], True)
                    if diagnosis:
                        failure["diagnosis"] = diagnosis
                    return failure
            finally:
                with _locked(fd):
                    _release(fd)


def _report_transfers(req, result):
    """Training outcome is independent of the asynchronous disk publication."""
    owner, run = req["owner"], req["id"]
    terminal = result["state"] in ("succeeded", "failed", "canceled")
    locations, notes = [], []
    if req.get("transfer_unavailable"):
        notes.append("部分输入目录已不在授权范围，未核实落盘和内存释放")
    for item in req.get("transfer_inputs") or []:
        root, key = item["root"], item["copy_id"]
        try:
            entry = transfer_status(root, owner, key, run)
            loc = entry.get("location") or {}
            if entry.get("verified") == key and entry.get("content") == item["content"]:
                expected = os.path.join(storage_path(dict(root=root, owner=owner)), key, "data")
                if (loc.get("copy_id") == key and loc.get("path") == expected
                        and loc.get("root") == root["path"] and loc.get("node_id") == req["node"]
                        and loc.get("asset_id") == item["asset_id"] and loc.get("kind") == item["kind"]
                        and loc.get("source") == item["source"]):
                    locations.append(loc)
                    if entry.get("fallback"):
                        notes.append(str(entry["fallback"])[:150])
                else:
                    notes.append("已发布的输入位置不匹配，请重新盘点")
            elif entry.get("stage") == "failed":
                notes.append("输入落盘失败，" + str(entry.get("error", "请检查目标盘"))[:120])
            elif entry.get("memory_root") or entry.get("stage") in ("memory", "persist"):
                notes.append("输入仍在后台落盘" + ("，稍后请盘点" if terminal else ""))
        except Exception:
            notes.append("磁盘副本状态未核实")
        if terminal:
            try:
                release_transfer_memory(root, owner, key, run)
            except Exception:
                notes.append("内存引用释放未确认")
    if locations:
        result["inventory"] = dict(locations=locations, errors={})
        if not notes:
            notes.append("输入已在目标盘发布")
    if notes:
        result["message"] = (result.get("message", "") + "。" + "。".join(dict.fromkeys(notes)))[:500]
    return result


def run_host(req):
    """Inspect without side effects, or supervise one confirmed user-owned run."""
    if req["op"] == "inspect":
        return _host_request(req)
    if req["op"] == "unpin":
        if req["account"] and req["account"] != pwd.getpwuid(os.geteuid()).pw_name:
            raise ValueError("登录账号已改变，无法释放内存副本")
        _confirm_host(req["gpu"])
        for item in req.get("transfer_inputs") or []:
            release_transfer_memory(item["root"], req["owner"], item["copy_id"], req["id"])
        return {}
    try:
        result = _host_request(req)
    except Exception as exc:
        return dict(state="failed" if req["op"] == "hold" else "unknown", message=str(exc)[:400])
    if (req.get("transfer_inputs") or req.get("transfer_unavailable")) and result["state"] in ("running", "succeeded", "failed", "canceled"):
        return _report_transfers(req, result)
    return result
