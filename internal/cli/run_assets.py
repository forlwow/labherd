"""Read-only, targeted checks used before mounting personal training inputs."""


def checked_asset(req):
    if req["account"] and pwd.getpwuid(os.geteuid()).pw_name != req["account"]:
        raise ValueError("输入节点的登录账号不符")
    if host_gpu(req.get("expected"))[1]["status"] != "pass":
        raise ValueError("输入节点身份未核实")
    checked_id(req["owner"])
    asset, key = req["asset"], req.get("copy_id")
    if req["op"] == "candidates":
        # Only consider the user's own managed copies on the chosen volume.
        with folder(req) as fd:
            if fd is None:
                return []
            keys = []
            for name in sorted(os.listdir(fd)):
                if name.startswith("."):
                    continue
                child = open_folder(fd, checked_id(name))
                try:
                    private(child)
                    with os.fdopen(plain_fd(child, "asset.json"), "rb") as f:
                        data = read_line(f)
                    if all(data.get(k) == asset[k] for k in ("asset_id", "kind", "source")):
                        keys.append(name)
                finally:
                    os.close(child)
            return keys
    with contextlib.ExitStack() as stack:
        if key:
            fd = stack.enter_context(folder(req))
            if fd is None:
                raise ValueError("托管位置不存在")
            child = open_folder(fd, checked_id(key))
            stack.callback(os.close, child)
            def see(verify):
                return inspect_pinned(dict(req, verify_content=verify), fd, key, child, None)
            parent, name = child, "data"
        else:
            root = req["root"]
            parent, partial = stack.enter_context(directory(os.path.dirname(root["path"]), root["mount"], False))
            if partial:
                raise ValueError("原件目录不存在")
            name = os.path.basename(root["path"])
            def see(verify):
                return location(dict(req, verify_content=verify), asset, parent, name, root["path"])
        # A trusted Runner supplies only previously verified version/digest pairs.
        # Never key on size/mtime alone. The version walks the entire tree and
        # binds inode, mode, ctime, mount, links, and the managed copy metadata.
        known = req.get("known")
        loc, tree = see(not known)
        if known and known["version"] != loc["version"]:
            loc, tree = see(True)
        content = tree.content.hexdigest() if tree.content else known["content"]
        if any(loc[k] != asset[k] for k in ("asset_id", "kind", "source")):
            raise ValueError("资源标识或来源已改变")
        pin = os.open(name, os.O_PATH | os.O_NOFOLLOW, dir_fd=parent)
        stack.callback(os.close, pin)
        st = os.fstat(pin)
        if not (stat.S_ISDIR(st.st_mode) or stat.S_ISREG(st.st_mode)) or mount_id(pin) != mount_id(parent):
            raise ValueError("输入类型或挂载异常")
        if see(False)[0] != loc or not os.path.samestat(os.stat(loc["path"], follow_symlinks=False), st):
            raise ValueError("读取时资源已变化")
        return dict(location=loc, content=content, mount_id=mount_id(pin),
                    identity=[st.st_dev, st.st_ino])
