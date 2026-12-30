package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

// A watch only repeats GETs. Never replay a control request on an ambiguous response.
func (c *workspaceClient) transfers(ctx context.Context, pos []string, o privateOptions, out io.Writer) error {
	if len(pos) == 2 && !o.watch && slices.Contains([]string{"pause", "resume", "cancel"}, pos[0]) && runID.MatchString(pos[1]) {
		var job runner.Job
		if err := c.request(ctx, "POST", "jobs/"+pos[1]+"/"+pos[0], struct{}{}, &job); err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(out).Encode(job)
		}
		return displayTransfer(out, job)
	}
	if len(pos) > 1 || len(pos) == 1 && pos[0] != "list" {
		return errors.New("use labherd transfers [list [--watch] | pause ID | resume ID | cancel ID]")
	}
	for {
		var view runner.Overview
		if err := c.request(ctx, "GET", "jobs?transfers=1", nil, &view); err != nil {
			return err
		}
		if err := displayTransfers(out, view, o.json); err != nil || !o.watch {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func displayTransfers(out io.Writer, v runner.Overview, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(v)
	}
	status := "支持暂停和续传"
	if v.Runner == nil {
		status = "离线，操作待重新连接后核实"
	} else if !v.Runner.Transfers {
		status = "当前版本不支持暂停和续传"
	}
	if _, err := fmt.Fprintf(out, "Runner %s  共 %d 条传输记录\n", status, len(v.Jobs)); err != nil {
		return err
	}
	for _, j := range v.Jobs {
		if err := displayTransfer(out, j); err != nil {
			return err
		}
	}
	return nil
}

func displayTransfer(out io.Writer, j runner.Job) error {
	var b strings.Builder
	t := j.Request.Target
	fmt.Fprintf(&b, "%s  %s  %s", safe(j.ID), safe(j.State), safe(j.Request.Action))
	if j.Cleanup && j.Control == "" {
		b.WriteString("（清理未完成，可再次取消）")
	}
	if j.Control != "" {
		fmt.Fprintf(&b, "（等待确认 %s）", safe(j.Control))
	}
	if sw := j.Request.StorageWork; sw != nil && sw.From != nil {
		fmt.Fprintf(&b, "  %s  %s %s", safe(sw.From.Name), safe(sw.From.Node), safe(sw.From.Path))
	} else {
		fmt.Fprintf(&b, "  %s", safe(j.Request.ProjectName))
	}
	fmt.Fprintf(&b, " → %s %s", safe(t.Node), safe(t.Storage))
	if t.Cache != "" {
		fmt.Fprintf(&b, "  缓存 %s", safe(t.Cache))
	}
	p := j.Progress
	if p == nil && j.Result != nil {
		p = j.Result.Progress
	}
	if p != nil {
		b.WriteString("\n  ")
		writeTransferProgress(&b, p)
	}
	if j.Result != nil && j.Result.Message != "" {
		fmt.Fprintf(&b, "\n  %s", safe(j.Result.Message))
	}
	_, err := fmt.Fprintln(out, b.String())
	return err
}

func writeTransferProgress(b *strings.Builder, p *runner.Progress) {
	fmt.Fprintf(b, "阶段 %s", safe(p.Stage))
	if p.Total > 0 {
		fmt.Fprintf(b, "  %d/%d 字节", p.Bytes, p.Total)
	}
	if p.Count > 0 {
		fmt.Fprintf(b, "  %d/%d 个文件", p.Files, p.Count)
	}
	if p.Reused > 0 {
		fmt.Fprintf(b, "  复用 %d 字节", p.Reused)
	}
	if p.Speed > 0 {
		fmt.Fprintf(b, "  %.2f MiB/s", float64(p.Speed)/(1<<20))
		if p.Total > p.Bytes {
			fmt.Fprintf(b, "  本阶段预计还需 %d 秒", (p.Total-p.Bytes-1)/p.Speed+1)
		}
	}
}
