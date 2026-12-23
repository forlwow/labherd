package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

type resultOptions struct {
	pullRate                                                     uint64
	watch, follow, logs, stdout, stderr, all, overwrite, history bool
	readSlots, writeSlots, lines, limit, offset                  int
	project, state, q, before, since, read                       string
	original                                                     *runner.Run
}

func resultFlags(fs *flag.FlagSet, cmd string, o *privateOptions) {
	switch cmd {
	case "runner":
		fs.Uint64Var(&o.pullRate, "pull-rate", 0, "每个取回任务的限速 `BYTES_PER_SECOND`，默认 0 不限速")
		fs.IntVar(&o.readSlots, "read-workers", 12, "并发读取数 `N`，1～16，默认 12")
		fs.IntVar(&o.writeSlots, "transfer-workers", 1, "取回和清理共用并发数 `N`，1～2，默认 1")
	case "run", "rerun":
		fs.StringVar(&o.name, "name", "", "本次实验名称 `NAME`")
	case "status":
		fs.BoolVar(&o.watch, "watch", false, "持续显示，实验结束或 Ctrl+C 时退出查看")
	case "runs":
		fs.BoolVar(&o.history, "history", false, "只看已确认的实验，筛选时自动启用")
		fs.StringVar(&o.project, "project", "", "项目名称或 ID `PROJECT`")
		fs.StringVar(&o.state, "state", "", "实验状态 `STATE`")
		fs.StringVar(&o.q, "search", "", "搜索实验名称 `TEXT`")
		fs.StringVar(&o.node, "node", "", "节点 ID 或本地别名 `NAME`")
		fs.StringVar(&o.before, "before", "", "截至时间 `RFC3339`")
		fs.StringVar(&o.since, "since", "", "起始时间 `RFC3339`")
		fs.IntVar(&o.offset, "offset", 0, "跳过记录数 `N`")
		fs.IntVar(&o.limit, "limit", 0, "每页记录数 `N`，默认 30")
	case "annotate":
		o.values = map[string]string{}
		for _, name := range []string{"name", "note"} {
			fs.Func(name, "设置名称或备注 `TEXT`，空值清除该项", func(v string) error { o.values[name] = v; return nil })
		}
	case "notifications":
		fs.StringVar(&o.read, "read", "", "标记已读，指定通知 `ID` 或 all")
	case "logs", "tail", "head", "files", "stat", "cat", "pull", "clean":
		if cmd == "pull" || cmd == "clean" {
			fs.StringVar(&o.confirm, "confirm", "", "确认上述操作的预览 `TASK_ID`，勿传实验编号")
		}
		if cmd == "pull" {
			fs.BoolVar(&o.all, "all", false, "取回所选区域的全部文件")
			fs.BoolVar(&o.overwrite, "overwrite", false, "预览并允许确认后替换冲突的目标文件")
		}
		if cmd == "logs" {
			fs.BoolVar(&o.stdout, "stdout", false, "仅标准输出")
			fs.BoolVar(&o.stderr, "stderr", false, "仅标准错误")
		} else if cmd != "clean" {
			fs.BoolVar(&o.logs, "logs", false, "路径相对 logs/，默认相对 output/")
		}
		if cmd == "logs" || cmd == "tail" || cmd == "head" {
			n := 10
			if cmd == "logs" {
				n = 100
			}
			fs.IntVar(&o.lines, "n", n, "最多显示 `N` 行，1～10000")
			if cmd != "head" {
				fs.BoolVar(&o.follow, "f", false, "继续跟随，Ctrl+C 只结束查看")
			}
		}
	}
}

func (c *workspaceClient) history(ctx context.Context, cfg config, o privateOptions) (runner.Runs, error) {
	var v runner.Runs
	path := "runs"
	if o.history || o.project+o.state+o.node+o.q+o.before+o.since != "" || o.offset != 0 || o.limit != 0 {
		q := url.Values{"history": {"1"}}
		if o.limit < 0 || o.offset < 0 {
			return v, errors.New("分页参数不能为负数")
		}
		if o.limit > 0 {
			q.Set("limit", strconv.Itoa(o.limit))
		}
		if o.offset > 0 {
			q.Set("offset", strconv.Itoa(o.offset))
		}
		if n, ok := cfg.Nodes[o.node]; ok {
			o.node = n.ID
		}
		if o.project != "" && !runID.MatchString(o.project) {
			var cat catalog
			if err := c.request(ctx, "GET", "projects", nil, &cat); err != nil {
				return v, err
			}
			item, err := lookup(cat["projects"], o.project)
			if err != nil {
				return v, err
			}
			o.project = fmt.Sprint(item["id"])
		}
		for k, value := range map[string]string{"project_id": o.project, "state": o.state, "node_id": o.node, "q": o.q, "before": o.before, "since": o.since} {
			if value != "" {
				q.Set(k, value)
			}
		}
		path += "?" + q.Encode()
	}
	if err := c.request(ctx, "GET", path, nil, &v); err != nil {
		return v, err
	}
	if path != "runs" && !v.Results {
		return v, errors.New("当前 Controller 不支持筛选实验历史")
	}
	return v, nil
}

func (c *workspaceClient) annotate(ctx context.Context, pos []string, o privateOptions) (runner.Run, error) {
	var r runner.Run
	if len(pos) != 1 || len(o.values) == 0 {
		return r, errors.New("use labherd annotate ID --name NAME [--note TEXT]")
	}
	if !runID.MatchString(pos[0]) {
		return r, errors.New("请指定完整的实验编号")
	}
	var saved runner.Run
	err := c.request(ctx, "POST", "runs/"+pos[0]+"/edit", o.values, &saved)
	return saved, err
}

func (c *workspaceClient) rerun(ctx context.Context, cfg config, pos []string, o privateOptions, stderr io.Writer) (runner.Run, error) {
	var r runner.Run
	if len(pos) != 1 {
		return r, errors.New("use labherd rerun ID [options] [-- PROGRAM ARG...]")
	}
	prev, err := c.runAction(ctx, pos[0], "status")
	if err != nil {
		return r, err
	}
	if prev.Plan == nil || !prev.Confirmed || !runner.ValidArgv(prev.Plan.Argv) {
		return r, errors.New("需要已确认且包含原始参数的实验")
	}
	o.original = &prev
	if len(o.argv) == 0 {
		o.argv = prev.Plan.Argv
	}
	if o.name == "" {
		o.name = prev.Name
	}
	o.dryRun = true
	return c.submitRun(ctx, cfg, []string{prev.Work.ProjectID}, o, stderr)
}

func (c *workspaceClient) watchRun(ctx context.Context, pos []string, o privateOptions, out, stderr io.Writer) error {
	if len(pos) != 1 || !runID.MatchString(pos[0]) {
		return errors.New("use labherd status ID --watch")
	}
	for {
		r, err := c.runAction(ctx, pos[0], "status")
		if err != nil {
			if !retryView(ctx, err, stderr) {
				return err
			}
			continue
		}
		if o.json {
			err = json.NewEncoder(out).Encode(r)
		} else {
			err = displayRun(out, r)
		}
		if err != nil || r.Finished != nil {
			return err
		}
		if waitFor(ctx, 2*time.Second) != nil {
			return nil
		}
	}
}

func runTitle(r runner.Run) string {
	if r.Name == "" {
		return r.Work.ProjectName
	}
	return r.Work.ProjectName + " · " + r.Name
}
