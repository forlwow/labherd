"""Resolve only Runner-authorized originals and verify each mounted copy."""


def input_request(ep, data, asset, root, key="", op="content"):
    if not ep.get("expected"):
        raise ValueError("无法核实输入节点 " + ep["id"])
    req = dict(op=op, node=ep["id"], account=ep["account"], owner=data["owner"],
               root=root, asset=asset, copy_id=key)
    if op != "content" or not data.get("transfers"):
        return invoke(ep, req, verify_program)
    # Scope every hint to the actual login, host, resource, volume and copy.
    slot = fingerprint([req, ep["ssh"], ep["expected"]])
    req["known"] = (data.get("known") or {}).get(slot)
    reply = invoke(ep, req, verify_program)
    value = dict(version=reply["location"]["version"], content=reply["content"])
    data.setdefault("digests", {})[slot] = value
    if req["known"] == value:
        size = reply["location"]["bytes"]
        progress("reuse", size, size)
    return reply


def input_copy_id(data, original, root, keys):
    if data.get("transfers"):
        # Different experiments confirming the same immutable input share a
        # target-side lock and one pinned copy, including across Runner restarts.
        binding = [data["owner"], data["target"], root["path"], root["mount"],
                   original["location"], original["content"]]
        identifier = str(uuid.UUID(hex=fingerprint(binding)[:32], version=5))
        if identifier not in keys:
            return identifier
        # The previously published directory no longer matches the original.
        # Leave that user-owned copy alone and pin a new destination.
    return str(uuid.uuid4())


def original_source(nodes, asset):
    options = [(ep, o) for ep in nodes.values() for o in match_origin(ep, asset)]
    # A namesake environment on the target may have another CUDA ABI.
    local = [p for p in options if not p[0]["ssh"]]
    choices = local or options
    if len(choices) != 1:
        raise ValueError(asset["name"] + " 需要一个明确授权的原件，优先匹配开发机 origins")
    return choices[0]


def inspect_inputs(data, nodes):
    target = nodes[data["target"]]
    result = []
    for asset in data.get("assets") or []:
        kind = asset["kind"]
        if kind not in ("environment", "input", "dataset"):
            raise ValueError("无效的输入类型")
        src, origin = original_source(nodes, asset)
        original_data = input_request(src, data, asset, origin)
        root = select_root(target, data["roots"][kind], kind)
        keys = input_request(target, data, asset, root, op="candidates")
        selected = None
        for key in keys:
            copy = input_request(target, data, asset, root, key)
            if copy["content"] == original_data["content"]:
                selected = copy
                break
        # A managed input stays pinned for the whole run. A mutable original
        # never becomes a writable training directory, even on the same host.
        result.append({"from": (selected or original_data)["location"], "dest": origin["path"],
                       "root": root["path"], "content": original_data["content"],
                       "copy_id": selected["location"]["copy_id"] if selected else input_copy_id(data, original_data, root, keys),
                       "copy": selected is None})
    lexer = shlex.shlex(data.get("command") or "", posix=True, punctuation_chars="|&;<>")
    lexer.whitespace_split, lexer.commenters = True, ""
    argv = data.get("argv") or list(lexer)
    if not argv or not argv[0] or (not data.get("argv") and any(re.fullmatch("[|&;<>]+", s) for s in argv)):
        raise ValueError("请提供单个程序和参数，管道或重定向请放在项目脚本内")
    return dict(inputs=result, argv=argv)


def mount_inputs(data, nodes):
    target = nodes[data["target"]]
    inputs, locations = [], []
    for item in data.get("inputs") or []:
        loc = item["from"]
        asset = {k: loc[k] for k in ("asset_id", "kind", "source", "name")}
        kind, key = asset["kind"], checked_id(item["copy_id"])
        if kind not in ("environment", "input", "dataset"):
            raise ValueError("无效的输入类型")
        src, origin = original_source(nodes, asset)
        if origin["path"] != item["dest"] or item["root"] != data["roots"][kind]:
            raise ValueError("资源授权或挂载目标已变化")
        root = select_root(target, item["root"], kind)
        if item["copy"] and (data["copy"] or data.get("cache") == "memory"):
            if src["id"] != loc["node_id"] or item["dest"] != loc["path"] or loc.get("copy_id"):
                raise ValueError("原件来源不匹配")
            work = dict(action="copy", storage_work={"owner": data["owner"], "from": loc},
                        target=dict(node_id=target["id"], storage=item["root"], cache=data.get("cache", "")))
            reply = transfer_copy(dict(job=key, work=work, run_id=data.get("run_id"),
                                       memory=data.get("cache") == "memory"), nodes, receiver_source)
            if reply.get("memory_root"):
                if data.get("cache") != "memory" or not data.get("transfers"):
                    raise ValueError("未授权从内存挂载输入")
                root = reply["memory_root"]
        progress("verify")
        copy = input_request(target, data, asset, root, key)
        found = copy["location"]
        if (copy["content"] != item["content"] or found["bytes"] != loc["bytes"]
                or (not item["copy"] and (found["version"] != loc["version"] or found["path"] != loc["path"]))):
            raise ValueError(asset["name"] + " 的内容或位置与预览不一致")
        inputs.append(dict(path=found["path"], dest=item["dest"], kind=kind, content=copy["content"],
                           mount_id=copy["mount_id"], identity=copy["identity"], version=found["version"],
                           asset={k: found[k] for k in asset}, copy_id=key, root=root))
        # Volatile inputs are never reported as durable managed copies.
        if root["path"] == item["root"]:
            locations.append(found)
    return dict(mounts=inputs, locations=locations)


def run_bridge(data):
    nodes = {ep["id"]: ep for ep in data["endpoints"]}
    if data["op"] == "inspect":
        reply = inspect_inputs(data, nodes)
    else:
        reply = mount_inputs(data, nodes)
    reply["digests"] = data.get("digests", {})
    return reply
