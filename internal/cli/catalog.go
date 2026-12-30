package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

var workspaceCommands = []string{"init", "login", "logout", "projects", "envs", "datasets", "runner", "prepare", "jobs", "transfers", "target", "storage", "run", "runs", "status", "cancel", "logs", "files", "stat", "head", "cat", "tail", "pull", "clean", "results", "notifications", "annotate", "rerun"}

type privateOptions struct {
	resultOptions
	config, controller, user, name, node, disk, gpu, sync, confirm, cache string
	json, check, execute, hold, dryRun, writeTest                         bool
	sources, inputs, argv                                                 []string
	jobTimeout                                                            time.Duration
	values                                                                map[string]string
	paths                                                                 map[string]string
}

func privateFlags(cmd string, o *privateOptions) *flag.FlagSet {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.config, "config", "", "个人配置 `PATH`")
	fs.StringVar(&o.controller, "controller", "", "工作区地址 `URL`")
	if cmd != "runner" {
		fs.BoolVar(&o.json, "json", false, "输出 JSON")
	}
	resultFlags(fs, cmd, o)
	switch cmd {
	case "init":
		fs.StringVar(&o.confirm, "confirm", "", "用核对后的摘要 `TOKEN` 新建配置、检查并同步摘要")
		fs.BoolVar(&o.writeTest, "write-test", false, "确认后在各合格目录临时写入 4 KiB、读回并清理")
		fs.BoolVar(&o.dryRun, "dry-run", false, "只预览，不连 SSH、不写文件")
		fs.Func("storage", "个人目录 `NODE=MOUNT:PATH`，可重复", func(v string) error { o.inputs = append(o.inputs, v); return nil })
		fs.Func("node", "选择已登记的节点 `ID`，可重复，默认全部", func(v string) error { o.sources = append(o.sources, v); return nil })
		fs.StringVar(&o.node, "local", "", "指定开发机本机对应的节点 `ID`")
	case "login":
		fs.StringVar(&o.user, "user", "", "网页用户名 `NAME`，密码从终端或标准输入读取")
	case "runner":
		fs.BoolVar(&o.execute, "execute", false, "允许在已授权的目录与目标上运行本人确认的实验")
		fs.StringVar(&o.name, "name", "personal", "实例名称 `NAME`")
		fs.DurationVar(&o.jobTimeout, "job-timeout", 0, "单次准备任务最长时间 `DURATION`，例如 2h，默认 0 不限时")
		fs.Func("source", "授权一个项目源码目录 `PATH`，可重复", func(v string) error { o.sources = append(o.sources, v); return nil })
	case "transfers":
		fs.BoolVar(&o.watch, "watch", false, "每 5 秒刷新列表，Ctrl+C 只停止查看")
	case "storage":
		fs.StringVar(&o.cache, "cache", "", "复制或移动时暂存到 disk（默认）或 tmpfs，均需落盘 `MODE`")
		fs.StringVar(&o.node, "node", "", "目标节点 ID 或别名 `NAME`")
		fs.StringVar(&o.disk, "disk", "", "目标目录或唯一挂载点 `PATH`")
		fs.StringVar(&o.confirm, "confirm", "", "核对预览后确认该操作 `TOKEN`")
	case "run", "rerun", "prepare", "target":
		if cmd == "run" || cmd == "rerun" {
			fs.StringVar(&o.cache, "cache", "", "输入使用 disk（默认）、tmpfs 暂存或 memory 校验后从内存启动，空间不足回退指定盘 `MODE`")
			fs.BoolVar(&o.hold, "hold", false, "准备时临时占用所选卡显存，GPU 验证前释放")
			fs.BoolVar(&o.dryRun, "dry-run", false, "创建实验预览记录，不启动或占卡")
			if cmd == "run" {
				fs.StringVar(&o.confirm, "confirm", "", "确认预览并启动实验，沿用预览的全部选项 `ID`")
			}
		}
		fs.StringVar(&o.node, "node", "", "节点 ID 或别名 `NAME`")
		suffix := "，auto 推荐"
		if cmd == "run" || cmd == "rerun" {
			suffix = "，须指定或已有明确默认值"
		}
		fs.StringVar(&o.disk, "disk", "", "已登记的代码目录或唯一挂载点 `PATH`"+suffix)
		fs.StringVar(&o.gpu, "gpu", "", "GPU 序号或 UUID `GPU`"+suffix)
		o.paths = map[string]string{}
		for _, use := range []string{"dataset", "environment", "output", "cache"} {
			fs.Func(use+"-disk", "该用途的目录 `PATH`，auto 跟随默认", func(v string) error { o.paths[use] = v; return nil })
		}
		if cmd == "prepare" {
			fs.BoolVar(&o.check, "check", false, "仅检查环境，默认预览代码")
			fs.StringVar(&o.sync, "sync", "", "确认对应预览 `ID` 并同步")
		}
	case "projects", "envs", "datasets":
		fields := map[string]string{"name": "名称"}
		if cmd == "projects" {
			fs.Func("input", "附加只读文件或目录 `PATH`，可重复，空值清除", func(v string) error {
				if v == "" {
					o.inputs = []string{}
				} else {
					o.inputs = append(o.inputs, v)
				}
				return nil
			})
			fields["source"] = "源码绝对路径"
			fields["env"] = "已有环境名，留空解除关联"
			fields["dataset"] = "已有数据集名，留空解除关联"
			fields["environment"] = "手填 Conda 环境名"
			fields["dataset-path"] = "手填数据目录"
			fields["output"] = "输出目录"
			fields["command"] = "单行启动命令，仅保存"
		} else {
			fs.StringVar(&o.confirm, "confirm", "", "确认删除登记并解绑预览中列出的全部项目 `TOKEN`")
			fields["description"] = "说明"
			if cmd == "datasets" {
				fields["path"] = "数据集绝对路径"
			}
		}
		o.values = map[string]string{}
		for key, desc := range fields {
			fs.Func(key, desc+" `VALUE`", func(v string) error { o.values[key] = v; return nil })
		}
	}
	return fs
}

func privateRun(ctx context.Context, cmd string, args []string, out, stderr io.Writer) error {
	var o privateOptions
	fs := privateFlags(cmd, &o)
	o.controller, o.config = os.Getenv("LABHERD_CONTROLLER_URL"), os.Getenv("LABHERD_CONFIG")
	if cmd == "run" || cmd == "rerun" {
		if i := slices.Index(args, "--"); i >= 0 {
			if i+1 == len(args) {
				return errors.New("-- 后请给出完整的启动命令")
			}
			args, o.argv = args[:i], args[i+1:]
		}
	}
	var pos []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		pos = append(pos, args[0])
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp(out, cmd)
		}
		return err
	}
	pos = append(pos, fs.Args()...)
	var empty string
	fs.Visit(func(f *flag.Flag) {
		if ((f.Name == "node" && cmd != "init") || f.Name == "local" || f.Name == "gpu" || f.Name == "disk" || f.Name == "sync" || f.Name == "confirm" || f.Name == "cache") && f.Value.String() == "" {
			empty = f.Name
		}
	})
	if empty != "" {
		return fmt.Errorf("--%s 不能为空", empty)
	}
	if o.cache != "" && o.cache != "disk" && o.cache != "tmpfs" && (cmd == "storage" || o.cache != "memory") {
		return errors.New("无效的 --cache，请查看该命令的帮助")
	}
	if cmd == "runner" && (o.readSlots < 1 || o.readSlots > 16 || o.writeSlots < 1 || o.writeSlots > 2) {
		return errors.New("读取并发应为 1 到 16，取回并发应为 1 到 2")
	}
	if o.jobTimeout < 0 {
		return errors.New("--job-timeout 不能为负数")
	}
	if len(pos) > 0 && slices.Contains([]string{"login", "logout", "jobs", "runner", "runs"}, cmd) {
		return fmt.Errorf("unexpected argument %q", pos[0])
	}
	if cmd == "init" {
		if len(pos) > 0 || o.dryRun && o.confirm != "" {
			return errors.New("请使用 labherd help init 查看用法")
		}
		return initialize(ctx, o, out, stderr)
	}
	cfg, err := readConfig(o.config)
	if err != nil {
		return err
	}
	if o.controller != "" {
		cfg.Controller = o.controller
	}
	c, err := newWorkspaceClient(cfg.Controller, cmd == "login")
	if err != nil {
		return err
	}
	if cfg.WorkspaceID != "" && cmd != "login" && cmd != "logout" && cfg.WorkspaceID != c.User {
		return errors.New("配置属于其他工作区，请切换配置或重新登录")
	}
	var value any
	switch cmd {
	case "login":
		err = c.login(ctx, o.user, cfg.WorkspaceID, stderr)
		value = map[string]string{"user": o.user, "message": "已登录"}
	case "logout":
		err = c.request(ctx, "POST", "logout", struct{}{}, nil)
		if err == nil {
			err = os.Remove(c.path)
		}
		value = map[string]string{"message": "已退出"}
	case "runner":
		return startRunner(ctx, c, cfg, o, stderr)
	case "logs", "files", "stat", "head", "cat", "tail", "pull", "clean", "results", "notifications":
		return c.resultsCommand(ctx, cmd, pos, o, out, stderr)
	case "annotate":
		value, err = c.annotate(ctx, pos, o)
	case "rerun":
		value, err = c.rerun(ctx, cfg, pos, o, stderr)
	case "runs":
		value, err = c.history(ctx, cfg, o)
	case "status", "cancel":
		if o.watch {
			return c.watchRun(ctx, pos, o, out, stderr)
		}
		value, err = c.queryRuns(ctx, cmd, pos)
	case "run":
		value, err = c.submitRun(ctx, cfg, pos, o, stderr)
	case "storage":
		value, err = c.storageRequest(ctx, pos, o)
	case "transfers":
		return c.transfers(ctx, pos, o, out)
	case "jobs":
		var view runner.Overview
		err = c.request(ctx, "GET", "preparations", nil, &view)
		value = view
	default:
		var cat catalog
		if err = c.request(ctx, "GET", "projects", nil, &cat); err != nil {
			return err
		}
		if cmd == "target" || cmd == "prepare" {
			value, err = c.prepareProject(ctx, cfg, cat, cmd, pos, o)
		} else {
			value, err = c.editCatalog(ctx, cat, cmd, pos, o)
		}
	}
	if err != nil {
		return err
	}
	if v, ok := value.(runner.Run); ok && (cmd == "run" || cmd == "rerun") && (v.State == "failed" || v.State == "canceled") {
		if o.json {
			if err = json.NewEncoder(out).Encode(v); err != nil {
				return err
			}
		} else if err = displayRun(out, v); err != nil {
			return err
		}
		return fmt.Errorf("实验 %s 状态为 %s", safe(v.ID), safe(v.State))
	}
	if !o.json {
		switch v := value.(type) {
		case runner.Run:
			return displayRun(out, v)
		case runner.Runs:
			if len(v.Runs) == 0 {
				_, err = fmt.Fprintln(out, "暂无实验")
				return err
			}
			for _, r := range v.Runs {
				message := r.Message
				if r.ExitCode != nil {
					message = fmt.Sprintf("退出码 %d  %s", *r.ExitCode, message)
				}
				if r.Diagnosis != nil {
					message += "  " + r.Diagnosis.Summary
				}
				if _, err = fmt.Fprintf(out, "%s  %-12s  %s  %s  %s\n", safe(r.ID), safe(r.State), safe(runTitle(r)), safe(r.Work.Target.Node), safe(message)); err != nil {
					return err
				}
			}
			if v.More {
				_, err = fmt.Fprintf(stderr, "继续查询请加 --offset %d\n", o.offset+len(v.Runs))
			}
			return err
		}
	}
	enc := json.NewEncoder(out)
	if !o.json {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(value)
}

type (
	record  map[string]any
	catalog map[string][]record
)

func lookup(items []record, name string) (record, error) {
	var found record
	for _, item := range items {
		if item["name"] == name || item["id"] == name {
			if found != nil {
				return nil, errors.New("名称与其他记录 ID 冲突，请按 ID 指定")
			}
			found = item
		}
	}
	if found == nil {
		return nil, fmt.Errorf("找不到记录 %q", name)
	}
	return found, nil
}

func (c *workspaceClient) editCatalog(ctx context.Context, cat catalog, cmd string, pos []string, o privateOptions) (any, error) {
	if cmd == "envs" {
		cmd = "environments"
	}
	if len(pos) == 0 || (len(pos) == 1 && pos[0] == "list") {
		if len(o.values) > 0 || o.inputs != nil {
			return nil, errors.New("修改请指定 create 或 edit")
		}
		return map[string][]record{cmd: cat[cmd]}, nil
	}
	if len(pos) != 2 || !slices.Contains([]string{"show", "create", "edit", "archive", "restore", "delete"}, pos[0]) {
		return nil, errors.New("use list, show NAME, create NAME, edit NAME, archive NAME or restore NAME")
	}
	op, name := pos[0], pos[1]
	if op != "create" && op != "edit" && (len(o.values) > 0 || o.inputs != nil) {
		return nil, errors.New("请单独使用 edit 修改字段")
	}
	body := record{"name": name}
	method, route := "POST", cmd
	if op != "create" {
		item, err := lookup(cat[cmd], name)
		if err != nil {
			return nil, err
		}
		if op == "delete" {
			if cmd == "projects" {
				return nil, errors.New("项目仅支持归档")
			}
			var result record
			err = c.request(ctx, "POST", cmd+"/"+fmt.Sprint(item["id"])+"/delete", record{"confirm": o.confirm}, &result)
			return result, err
		}
		if op == "show" {
			if cmd != "projects" {
				field := "environment_id"
				if cmd == "datasets" {
					field = "dataset_id"
				}
				refs := []record{}
				for _, p := range cat["projects"] {
					if p[field] == item["id"] {
						refs = append(refs, record{"id": p["id"], "name": p["name"], "archived": p["archived"]})
					}
				}
				item["projects"] = refs
			}
			return item, nil
		}
		method, route = "PUT", cmd+"/"+fmt.Sprint(item["id"])
		for _, key := range []string{"name", "revision", "archived", "input_paths", "source_path", "output_path", "environment", "environment_id", "dataset_path", "dataset_id", "command", "path", "description"} {
			if v, ok := item[key]; ok {
				body[key] = v
			}
		}
		if op == "archive" || op == "restore" {
			body["archived"] = op == "archive"
		}
	}
	if o.inputs != nil {
		body["input_paths"] = o.inputs
	}
	for k, v := range o.values {
		switch k {
		case "env", "dataset":
			field, manual, kind := "environment_id", "environment", "environments"
			if k == "dataset" {
				field, manual, kind = "dataset_id", "dataset_path", "datasets"
			}
			if _, both := o.values[strings.ReplaceAll(manual, "_", "-")]; both {
				return nil, errors.New("请选择资源关联或手填一项")
			}
			body[field], body[manual] = "", ""
			if v != "" {
				linked, err := lookup(cat[kind], v)
				if err != nil {
					return nil, err
				}
				body[field] = linked["id"]
			}
		case "source":
			body["source_path"] = v
		case "output":
			body["output_path"] = v
		case "environment":
			body["environment_id"], body["environment"] = "", v
		case "dataset-path":
			body["dataset_id"], body["dataset_path"] = "", v
		default:
			body[k] = v
		}
	}
	for field, manual := range map[string]string{"environment_id": "environment", "dataset_id": "dataset_path"} {
		if body[field] != nil && body[field] != "" {
			body[manual] = ""
		}
	}
	var saved record
	err := c.request(ctx, method, route, body, &saved)
	return saved, err
}

func (c *workspaceClient) storageRequest(ctx context.Context, pos []string, o privateOptions) (any, error) {
	var value record
	if o.cache != "" && (len(pos) != 2 || pos[0] != "copy" && pos[0] != "move") {
		return nil, errors.New("--cache 仅适用于复制或移动")
	}
	if len(pos) == 0 || len(pos) == 1 && pos[0] == "list" {
		err := c.request(ctx, "GET", "storage", nil, &value)
		return value, err
	}
	body := record{"action": pos[0], "confirm": o.confirm}
	switch {
	case len(pos) == 1 && pos[0] == "scan", len(pos) == 2 && pos[0] == "clean":
		if o.node != "" || o.disk != "" {
			return nil, errors.New("盘点和清理无需指定目标")
		}
	case len(pos) == 2 && (pos[0] == "copy" || pos[0] == "move"):
		var view struct {
			Runner    *runner.Registration
			Locations []struct{ ID, Kind string }
		}
		if err := c.request(ctx, "GET", "storage", nil, &view); err != nil {
			return nil, err
		}
		n, err := resolveNode(view.Runner, o.node)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(view.Locations, func(l struct{ ID, Kind string }) bool { return l.ID == pos[1] })
		if i < 0 {
			return nil, errors.New("找不到该位置，请重新盘点")
		}
		use := view.Locations[i].Kind
		if use == "input" {
			use = "dataset"
		}
		path, err := resolveDisk(n, o.disk, use)
		if err != nil || path == "" {
			return nil, errors.New("请用 --disk 明确指定该用途的授权目录")
		}
		body["node_id"], body["root"] = n.ID, path
		if o.cache == "tmpfs" {
			if !view.Runner.Transfers {
				return nil, errors.New("当前 Runner 不支持内存暂存，请先升级 Controller 和个人 Runner")
			}
			body["cache"] = o.cache
		}
	default:
		return nil, errors.New("use storage list, scan, copy ID, move ID or clean ID")
	}
	if len(pos) == 2 {
		body["id"] = pos[1]
	}
	err := c.request(ctx, "POST", "storage", body, &value)
	return value, err
}
