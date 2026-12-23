#!/usr/bin/env python3
"""Local process fixture used by both individual host commands and the full Runner."""
import json
import os
import secrets
import sys
from pathlib import Path

root = Path(os.environ["LABHERD_FAKE_DIR"])
args = sys.argv[1:]


def value(key):
    return args[args.index(key) + 1]


def save(data):
    file = root / data["Name"][1:]
    tmp = root / (".container-" + secrets.token_hex(6))
    tmp.write_text(json.dumps(data))
    tmp.replace(file)


def find(key):
    for file in root.glob("labherd-*"):
        if not file.is_file():
            continue
        data = json.loads(file.read_text())
        if key in (file.name, data["Id"]):
            return data
    sys.exit("Error: No such container: " + key)


def state(status, code=0):
    empty = "0001-01-01T00:00:00Z"
    return {"Status": status, "ExitCode": code, "Error": "", "OOMKilled": False,
            "StartedAt": "2020-01-01T12:12:00Z" if status != "created" else empty,
            "FinishedAt": "2020-01-01T12:13:00Z" if status == "exited" else empty}


if Path(sys.argv[0]).name == "nvidia-smi":
    if "-i" not in args:
        print("0, GPU-123, 550, 8.9")
        print("1, GPU-456, 550, 8.6")
    elif "--query-compute-apps=pid" in args:
        if (root / "busy").exists():
            print(999)
    elif (root / "unknown").exists():
        print("N/A")
    else:
        print(value("-i") + ", 10, 24576, 0")
    sys.exit()

assert args[:2] == ["--host", "unix:///var/run/docker.sock"]
args = args[2:]
with open(root / "calls.jsonl", "a") as log:
    log.write(json.dumps(args) + "\n")
if args[0] == "version":
    print("26.0.0")
elif args[:2] == ["image", "inspect"]:
    print("sha256:" + "a" * 64)
elif args[:2] == ["container", "inspect"]:
    data = find(args[-1])
    if (root / "wrong-owner").exists():
        data["Config"]["Labels"]["labherd.identity"] = "mismatch"
    if data["State"]["Status"] == "running" and (root / "exit").exists():
        data["State"] = state("exited", int((root / "exit").read_text()))
        save(data)
    print(json.dumps(data))
elif args[0] == "create":
    name = value("--name")
    if (root / name).exists():
        sys.exit("Conflict: container already exists")
    assert "--pull=never" in args and "--network=none" in args and "--read-only" in args
    assert "--cap-drop=ALL" in args and value("--user") == "%d:%d" % (os.geteuid(), os.getegid())
    assert "--privileged" not in args and "--gpus" in args
    cid = secrets.token_hex(32)
    label = value("--label").split("=", 1)
    save({"Id": cid, "Name": "/" + name, "Config": {"Labels": {label[0]: label[1]}},
          "GPU": value("--gpus").split("=")[1], "State": state("created"),
          "Command": args[args.index("--entrypoint") + 1:], "Args": args})
    print(cid)
elif args[0] == "start":
    data = find(args[-1])
    if "--attach" in args:
        cmd = data["Command"]
        bad = root / "failed-check"
        fail = bad.exists() and bad.read_text().strip() in " ".join(cmd)
        if cmd[0] == "nvidia-smi":
            print(data["GPU"])
        elif cmd[0] == "build-demo":
            mount = next(a for a in data["Args"] if "dst=/labherd/build," in a)
            output = mount.split("src=", 1)[1].split(",")[0]
            (Path(output) / "extension.so").write_text("library")
        elif cmd[0] == "test-demo":
            fail = not any("dst=/labherd/build," in a for a in data["Args"])
        else:
            print("mocked Python runtime")
        data["State"] = state("exited", int(fail))
        save(data)
        if fail:
            sys.exit("scripted check failure")
    else:
        data["State"] = state("running")
        save(data)
        print(data["Id"])
elif args[0] == "stop":
    data = find(args[-1])
    data["State"] = state("exited", 143)
    save(data)
elif args[0] == "rm":
    data = find(args[-1])
    (root / data["Name"][1:]).unlink()
elif args[0] == "run":
    print(value("--gpus").split("=")[1])
else:
    sys.exit("unexpected docker command " + args[0])
