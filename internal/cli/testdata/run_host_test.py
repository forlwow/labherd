"""Exercise host state transitions without a daemon, network, or GPU."""
from pathlib import Path
from unittest import mock

tmp = Path(os.environ["LABHERD_FAKE_DIR"])
work = Path(tempfile.mkdtemp(dir=tmp))
extra = Path(tempfile.mkdtemp(dir=tmp))
incoming = work / ".labherd" / "snapshots" / str(uuid.uuid4()) / str(uuid.uuid4())
incoming.mkdir(mode=0o700, parents=True)
(incoming / "train.py").write_text("x = 2")

def identity(path):
    fd = os.open(path, os.O_PATH)
    try:
        return dict(device=os.fstat(fd).st_dev, mount=mount_path(fd), mount_id=mount_id(fd))
    finally:
        os.close(fd)


def root(path):
    return dict(path=str(path), reserve_bytes=0, **identity(path))


def call(op, want, **override):
    result = run_host(dict(req, op=op, **override))
    assert result["state"] == want, (op, result)
    return result


def launches():
    return [line for line in (tmp / "calls.jsonl").read_text().splitlines()
            if line.startswith('["start",') and "--attach" not in line]


fd = os.open(incoming, os.O_RDONLY | os.O_DIRECTORY)
digest = fingerprint(manifest(fd))
os.close(fd)

owner, key = str(uuid.uuid4()), str(uuid.uuid4())
asset = dict(kind="dataset", name="features", source="/source/data", asset_id="ab")
details = dict(owner=owner, root=root(work), node="test")
with folder(details, create=True) as fd:
    data = Path(storage_path(details)) / key / "data"
    data.parent.mkdir(mode=0o700)
    data.write_text("a feature")
    (data.parent / "asset.json").write_bytes(canonical(asset) + b"\n")
    loc, _ = observe_copy(details, fd, key)

feature = dict(kind="dataset", path=str(data), dest="/source/data", content="checksum",
               identity=[data.stat().st_dev, data.stat().st_ino], mount_id=identity(data)["mount_id"],
               asset=asset, version=loc["version"], root=root(work), copy_id=key)
req = dict(id=str(uuid.uuid4()), owner=owner, account=pwd.getpwuid(os.geteuid()).pw_name,
           expected={"0": "GPU-123", "1": "GPU-456"}, gpu="GPU-123", root=root(work),
           output_root=root(extra), cache_root=root(extra), source="/source", output="/source/results",
           env_prefix="", snapshot=str(incoming), digest=digest, snapshot_bytes=5, image="test:local",
           argv=["python", "train.py", "a b", "'quote'", "$(touch bad)", ";", "雪"], inputs=[feature])

preview = run_host(dict(req, op="inspect"))
assert preview["image_id"] == "sha256:" + 64 * "a"
assert not (work / ".labherd" / "runs").exists()
assert not Path(preview["output_path"]).exists()
req["image_id"] = preview["image_id"]
req["libraries_digest"] = preview["libraries_digest"]
assert req["libraries_digest"] == fingerprint([])
library = tmp / "libcudart.so.12"
library.write_text("one")
linked = dict(req, libraries=[str(library)], env_prefix="/env")
lib_preview = run_host(dict(linked, op="inspect"))
libs = _runtime_paths(linked)
opts = _base_command(linked, "label", "/work", "/out", "/temp", libs)
assert any(arg.startswith("LD_LIBRARY_PATH=/labherd/libs/0:/env/lib:/usr/local/nvidia/lib:") for arg in opts)
assert libs[2] == ["/labherd/libs/0"]
library.write_text("replacement")
changed = call("launch", "failed", libraries=linked["libraries"], libraries_digest=lib_preview["libraries_digest"])
assert "运行库已改变" in changed["message"]
req["id"] = str(uuid.uuid4())
preview = run_host(dict(req, op="inspect"))
call("status", "missing")
call("cancel", "unknown", gpu="GPU-bad")
assert not (work / ".labherd" / "runs" / req["id"]).exists()
call("launch", "failed", image_id="sha256:" + 64 * "b")
call("launch", "failed", digest="changed")
data.write_text("different")
changed = call("launch", "failed")
assert "等待期间已改变" in changed["message"]
with folder(details) as fd:
    feature.update(version=observe_copy(details, fd, key)[0]["version"])
call("launch", "failed", inputs=[dict(feature, identity=[0, 0])])
call("launch", "failed", root=dict(root(work), max_write_bytes=2))
call("launch", "unknown", root=dict(root(work), mount_id="0"))
(tmp / "unknown").touch()
call("launch", "failed")
(tmp / "unknown").unlink()
(tmp / "busy").touch()
call("launch", "waiting")
call("hold", "waiting", hold=True)
(tmp / "busy").unlink()
assert not launches()

(tmp / "failed-check").write_text("bad_test")
call("launch", "failed", test=["bad_test"])
(tmp / "failed-check").unlink()
assert not launches()
base = work / ".labherd" / "runs" / req["id"]
assert not list(base.glob("work-*"))
check_record = tmp / ("labherd-" + req["id"] + "-check")
binding = json.loads((base / "owner.json").read_bytes())
check_record.write_text(json.dumps({"Id": "c" * 64, "Name": "/" + check_record.name, "State": {"Status": "running"},
                             "Config": {"Labels": {"labherd.identity": binding}}}))
with (base / "prepare.lock").open("rb") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    call("status", "missing")
    assert check_record.exists()
call("status", "missing")
assert not check_record.exists()

with mock.patch.object(os, "fsync", side_effect=OSError(errno.ENOSPC, "disk full")):
    assert "disk full" in call("launch", "failed")["message"]
assert not list(base.glob(".writing-*"))

continue_preparation = _must_continue


def interrupt_check(fd):
    if check_record.exists():
        signal.raise_signal(signal.SIGTERM)
    continue_preparation(fd)


with mock.patch.dict(globals(), {"_must_continue": interrupt_check}):
    assert "连接中断" in call("launch", "failed")["message"]
assert not check_record.exists()
assert not list(base.glob("work-*"))
with mock.patch.dict(globals(), {"_free": lambda *args, **kw: not check_record.exists()}):
    call("launch", "waiting")
assert not check_record.exists()
assert not list(base.glob("work-*"))
assert not launches()


def failed_build(argv, build="", write=False):
    if argv[0] == "test":
        return False, "GLIBCXX_3.4.32 not found"
    if argv[0] == "build":
        return False, "CUDA_HOME not found"
    return True, "mocked Python runtime"


with _area(root(extra), "build/" + owner) as cache:
    try:
        _operators(dict(req, test=["test"], build=["build"]), {}, req["image_id"], {"compute_cap": "8.6"},
                   [], failed_build, str(extra), cache)
    except ValueError as exc:
        assert "GLIBCXX_3.4.32" in str(exc) and "CUDA_HOME" in str(exc), exc
    else:
        raise AssertionError("failed build accepted")

for command_name, code in (("nonexistent-command", 127), (str(library), 126)):
    logdir = Path(tempfile.mkdtemp(dir=tmp))
    child = subprocess.run([sys.executable, "-I", "-B", "-c", _TRAIN.replace("/labherd/logs", str(logdir)),
                            command_name], capture_output=True)
    assert child.returncode == code and command_name in (logdir / "stderr.log").read_text(), child

req.update(test=["test-demo"], build=["build-demo"])
running = call("launch", "running")
assert running["operator"].startswith("built ")
assert running["started_at"] == "2020-01-01T12:12:00Z" and "finished_at" not in running
assert call("launch", "running")["container"] == running["container"]
assert call("status", "running")["output_path"] == preview["output_path"]
assert len(launches()) == 1
run = json.loads((tmp / ("labherd-" + req["id"])).read_text())
assert run["Command"][-len(req["argv"]):] == req["argv"]
assert run["GPU"] == req["gpu"]
assert any(str(data) in arg and ",readonly" in arg for arg in run["Args"])
assert not any(str(incoming) in arg for arg in run["Args"])
notes = json.loads((Path(preview["output_path"]).parent / "manifest.json").read_text())
assert notes["argv"] == req["argv"]
(Path(notes["work"]) / "train.py").write_text("x = 3")
assert (incoming / "train.py").read_text() == "x = 2"

call("cancel", "unknown", owner=str(uuid.uuid4()))
call("cancel", "unknown", container="a" * 64)
(tmp / "wrong-owner").touch()
call("cancel", "unknown")
(tmp / "wrong-owner").unlink()
call("status", "running")
call("cancel", "canceled")
call("status", "canceled")
call("launch", "canceled")
assert len(launches()) == 1

req["id"] = str(uuid.uuid4())
call("cancel", "canceled")
call("launch", "canceled")
assert len(launches()) == 1

req["id"] = str(uuid.uuid4())
result = call("launch", "running")
assert result["operator"].startswith("cache ")
assert result["output_path"] != preview["output_path"]
(tmp / "exit").write_text("0")
finished = call("status", "succeeded")
assert finished["exit_code"] == 0 and finished["finished_at"] == "2020-01-01T12:13:00Z"
(tmp / "exit").unlink()
container_file = tmp / ("labherd-" + req["id"])
renamed = tmp / "labherd-renamed"
container_file.rename(renamed)
call("status", "unknown")
call("launch", "unknown")
with mock.patch.dict(globals(), {"host_gpu": lambda expected: ([], {})}):
    call("cancel", "unknown")
control = work / ".labherd" / "runs" / req["id"]
assert not (control / "cancel").exists()
call("cancel", "unknown")
renamed.unlink()
with mock.patch.dict(globals(), {"command": lambda *args: (False, "permission denied")}):
    call("cancel", "unknown")
call("status", "unknown")
closed = call("cancel", "canceled", container=result["container"])
assert "无法核实退出码" in closed["message"] and "exit_code" not in closed
assert len(launches()) == 2

# A disconnect after saving intent but before obtaining a container ID
# must not hold the GPU forever. A malformed record is still uncertain.
req["id"] = str(uuid.uuid4())
call("cancel", "canceled")
control = work / ".labherd" / "runs" / req["id"]
(control / "cancel").unlink()
(control / "launch.json").write_text("{}")
call("cancel", "unknown")
(control / "cancel").unlink()
(control / "launch.json").write_text(json.dumps(dict(output_path=preview["output_path"], operator="Python / CUDA")))
call("status", "unknown")
with mock.patch.dict(globals(), {"host_gpu": lambda expected: ([], {})}):
    call("cancel", "unknown")
assert not (control / "cancel").exists()
with mock.patch.object(os, "fsync", side_effect=OSError(errno.ENOSPC, "disk full")):
    call("cancel", "unknown")
call("cancel", "canceled")
call("cancel", "canceled")
call("launch", "canceled")
assert len(launches()) == 2

# A log signature is evidence, not a replacement for the Docker exit state.
for code, oom, line, kind in (
        (1, False, "Traceback (most recent call last):\nRuntimeError: CUDA out of memory. Tried to allocate", "cuda_oom"),
        (0, False, "torch.cuda.OutOfMemoryError: recovered, retry succeeded", "cuda_oom"),
        (1, False, "FileNotFoundError: missing 'config.yml'", "missing_file"),
        (1, False, "RuntimeError: CUDA out of memory\nValueError: bad input", "exception"),
        (1, False, "OSError: [Errno 28] No space left on device", "disk_full"),
        (137, True, "CUDA out of memory", "host_oom"),
        (137, False, "", "killed"),
        (74, False, "", "io"),
        (0, False, "90%|######### | 90/100\r", None)):
    with _area(req["output_root"], "runs/" + req["id"] + "/logs") as parent:
        outdir = Path(_run_base(req["output_root"], req)) / "logs"
        (outdir / "stderr.log").write_text(line)
        st = {"Status": "exited", "OOMKilled": oom, "ExitCode": code}
        result = _terminal_state({"Id": "a" * 64, "State": st})
        result["output_path"] = str(outdir.parent / "output")
        _diagnose(req, result, st)
        assert result.get("diagnosis", {}).get("kind") == kind, result
        assert result["state"] == ("failed" if code else "succeeded")
        assert bool(result.get("last_output_at")) == bool(line)
        if kind == "cuda_oom":
            result = dict(state="running", output_path=result["output_path"])
            _diagnose(req, result, {"Status": "running"})
            assert result["diagnosis"]["kind"] == kind and result["state"] == "running"
        (outdir / "stderr.log").unlink()

logdir = Path(tempfile.mkdtemp(dir=tmp))
child = subprocess.run([sys.executable, "-I", "-B", "-c", _TRAIN.replace("/labherd/logs", str(logdir)),
                        sys.executable, "-c", "import sys; print('train'); print('progress',file=sys.stderr)"],
                       capture_output=True)
assert child.returncode == 0, child
assert sorted((logdir / "combined.log").read_text().splitlines()) == ["progress", "train"]
assert (logdir / "stdout.log").read_text().strip() == "train"
assert (logdir / "stderr.log").read_text().strip() == "progress"

# A full log volume must not turn a successful child into a successful run.
logdir = Path(tempfile.mkdtemp(dir=tmp))
fault = "import os\ndef no_space(*args): raise OSError(28, 'No space left on device')\nos.fsync = no_space\n"
child = subprocess.run([sys.executable, "-I", "-B", "-c", fault + _TRAIN.replace("/labherd/logs", str(logdir)),
                        sys.executable, "-c", "print('last message')"], capture_output=True)
assert child.returncode == 74, child
