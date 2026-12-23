package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

// Read requests are transient, and durable operations always require a separate
// confirmation by task ID. Never retry a mutating request on a lost response.
func (c *workspaceClient) resultsCommand(ctx context.Context, cmd string, pos []string, o privateOptions, out, stderr io.Writer) error {
	if cmd == "notifications" {
		if len(pos) > 0 {
			return errors.New("use labherd notifications [--read ID|all]")
		}
		return c.notifications(ctx, o, out)
	}
	if cmd == "results" {
		if len(pos) > 1 || len(pos) == 1 && !runID.MatchString(pos[0]) {
			return errors.New("use labherd results [RUN_ID]")
		}
		endpoint := "results"
		if len(pos) == 1 {
			endpoint += "?run_id=" + pos[0]
		}
		var view runner.ResultTasks
		if err := c.request(ctx, "GET", endpoint, nil, &view); err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(out).Encode(view)
		}
		for _, t := range view.Tasks {
			if err := displayTask(out, t, false); err != nil {
				return err
			}
		}
		return nil
	}
	if o.confirm != "" {
		if len(pos) > 0 || !runID.MatchString(o.confirm) || o.logs || o.overwrite || o.all {
			return errors.New("确认时仅提供 --confirm TASK_ID，沿用已核对的范围")
		}
		var preview runner.ResultTask
		endpoint := "results/" + o.confirm
		if err := c.request(ctx, "GET", endpoint, nil, &preview); err != nil {
			return err
		}
		if preview.ID != o.confirm || preview.Request.Action != cmd || preview.State != "ready" {
			return errors.New("预览用途或状态不符，请先用 labherd results 核对")
		}
		var started runner.ResultTask
		if err := c.request(ctx, "POST", endpoint+"/confirm", struct{}{}, &started); err != nil {
			return err
		}
		return displayTask(out, started, o.json)
	}
	if len(pos) < 1 || len(pos) > 2 || !runID.MatchString(pos[0]) {
		return fmt.Errorf("use labherd help %s", cmd)
	}
	id := pos[0]
	req := runner.FileRequest{Action: cmd, Overwrite: o.overwrite}
	if o.logs {
		req.Area = "logs"
	}
	if len(pos) == 2 {
		req.Path = strings.TrimSuffix(pos[1], "/")
		if req.Path == "" || path.IsAbs(req.Path) || path.Clean(req.Path) != req.Path || req.Path == "." || req.Path == ".." || strings.HasPrefix(req.Path, "../") || safe(req.Path) != req.Path {
			return errors.New("请使用实验内的相对路径")
		}
	}
	switch cmd {
	case "pull":
		if o.all == (req.Path != "") {
			return errors.New("请指定取回的相对路径或 --all，二选一")
		}
	case "clean", "logs":
		if len(pos) != 1 {
			return fmt.Errorf("use labherd %s ID", cmd)
		}
	case "files", "stat":
	default:
		if len(pos) != 2 {
			return fmt.Errorf("use labherd %s ID PATH", cmd)
		}
	}
	if cmd == "logs" || cmd == "tail" || cmd == "head" || cmd == "cat" {
		return c.readText(ctx, id, cmd, req, o, out, stderr)
	}
	for {
		t, err := c.fileOperation(ctx, id, req)
		if err != nil {
			if o.json && t.ID != "" && req.Durable() {
				_ = displayTask(out, t, true)
			}
			return err
		}
		if req.Durable() {
			return displayTask(out, t, o.json)
		}
		result := t.Result
		if o.json {
			if err = json.NewEncoder(out).Encode(result); err != nil {
				return err
			}
		} else {
			entries := result.Entries
			if result.Entry != nil {
				entries = append([]runner.FileEntry{*result.Entry}, entries...)
			}
			for _, e := range entries {
				if _, err = fmt.Fprintf(out, "%-10s %12d  %s  %s\n", safe(e.Kind), e.Size, e.Modified.Local().Format(time.DateTime), safe(e.Name)); err != nil {
					return err
				}
			}
		}
		if cmd != "files" || result.Cursor == "" {
			return nil
		}
		if result.Cursor == req.Cursor {
			return errors.New("文件列表未推进，请重新查看")
		}
		req.Cursor = result.Cursor
	}
}

func (c *workspaceClient) fileOperation(ctx context.Context, id string, req runner.FileRequest) (runner.ResultTask, error) {
	var t runner.ResultTask
	if err := c.request(ctx, "POST", "runs/"+id+"/results", req, &t); err != nil {
		return t, err
	}
	key := t.ID
	for {
		if t.ID != key || !runID.MatchString(key) || t.RunID != id || t.Request.Action != req.Action {
			return t, errors.New("文件任务与请求不匹配")
		}
		switch t.State {
		case "done", "ready":
			if t.Result == nil {
				return t, errors.New("缺少实验文件响应")
			}
			return t, nil
		case "failed":
			return t, fmt.Errorf("文件操作失败 %s", safe(t.Error))
		case "running", "queued":
		default:
			return t, errors.New("未知文件任务状态")
		}
		delay := 200 * time.Millisecond
		if req.Durable() {
			delay = 650 * time.Millisecond
		}
		if err := waitFor(ctx, delay); err != nil {
			return t, err
		}
		var updated runner.ResultTask
		if err := c.request(ctx, "GET", "results/"+key, nil, &updated); err != nil {
			return t, err
		}
		t = updated
	}
}

func displayTask(out io.Writer, t runner.ResultTask, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(t)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s  实验 %s\n", safe(t.ID), safe(t.Request.Action), safe(t.State), safe(t.RunID))
	if t.Request.Action == "pull" {
		area := t.Request.Area
		if area == "" {
			area = "output"
		}
		fmt.Fprintf(&b, "来源 %s/%s  覆盖冲突 %t  保留远端文件\n", safe(area), safe(t.Request.Path), t.Request.Overwrite)
	}
	if t.Request.Action == "clean" {
		b.WriteString("仅清理已结束实验的临时目录、独立工作副本和已退出容器，保留日志、输出、代码快照与原件。\n")
	}
	if r := t.Result; r != nil {
		fmt.Fprintf(&b, "%d 个文件  %d 字节  冲突 %d  %s\n", r.Files, r.Bytes, r.Conflicts, safe(r.Message))
		if r.Destination != "" {
			fmt.Fprintf(&b, "目标 %s\n", safe(r.Destination))
		}
	}
	if p := t.Progress; p != nil {
		fmt.Fprintf(&b, "%s %d/%d 字节  %d/%d 个文件\n", safe(p.Stage), p.Bytes, p.Total, p.Files, p.Count)
	}
	if t.Error != "" {
		fmt.Fprintln(&b, safe(t.Error))
	}
	switch t.State {
	case "ready":
		if t.Result != nil && t.Result.Conflicts > 0 && !t.Request.Overwrite {
			b.WriteString("目标存在冲突。如需覆盖，请加 --overwrite 重新预览。\n")
		} else {
			fmt.Fprintf(&b, "核对后确认  labherd %s --confirm %s\n", safe(t.Request.Action), safe(t.ID))
		}
	case "queued", "running":
		fmt.Fprintf(&b, "查看进度  labherd results %s\n", safe(t.RunID))
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func (c *workspaceClient) notifications(ctx context.Context, o privateOptions, out io.Writer) error {
	var n runner.Notifications
	var err error
	if o.read != "" {
		body := map[string]string{}
		if o.read != "all" {
			if !runID.MatchString(o.read) {
				return errors.New("请指定通知 ID 或 all")
			}
			body["id"] = o.read
		}
		err = c.request(ctx, "POST", "notifications/read", body, &n)
	} else {
		err = c.request(ctx, "GET", "notifications", nil, &n)
	}
	if err != nil {
		return err
	}
	if o.json {
		return json.NewEncoder(out).Encode(n)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "未读 %d\n", n.Unread)
	for _, m := range n.Notifications {
		mark := "*"
		if m.Read {
			mark = " "
		}
		fmt.Fprintf(&b, "%s %s  %s  实验 %s  %s\n", mark, safe(m.ID), m.Created.Local().Format(time.DateTime), safe(m.RunID), safe(m.Message))
	}
	_, err = io.WriteString(out, b.String())
	return err
}
