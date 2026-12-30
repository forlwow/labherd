package cli

import (
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/forlwow/labherd/internal/runner"
)

//go:embed result_host.py
var resultHostSource string

//go:embed result_host_pull.py
var resultPullSource string

// Reauthorize both volumes without the launch probes. A full output disk, a
// missing GPU or an unavailable daemon must not block recovery of written data.
func executeResult(ctx context.Context, cfg config, allowed map[string]os.FileInfo, task runner.ResultTask, report func(runner.Progress)) (runner.FileResult, error) {
	var result runner.FileResult
	r := task.Run
	if r == nil || !r.Confirmed || task.RunID != r.ID || r.Plan == nil {
		return result, errors.New("缺少已确认的实验记录")
	}
	s := runSession{cfg: cfg, run: *r}
	if err := s.authorize(ctx, true); err != nil {
		return result, err
	}
	source := r.Work.Source
	info, err := os.Lstat(source)
	if err != nil || !info.IsDir() || allowed[source] == nil || !os.SameFile(info, allowed[source]) {
		return result, errors.New("请核对实验源码目录和 --source 授权")
	}
	t := r.Work.Target
	out := t.Paths["output"]
	if out == "" {
		out = t.Storage
	}
	policy := policies{authorizer: personalPolicy{}}
	selected, err := policy.prepare(ctx, cfg.identity(), s.target, options{storage: out, purpose: "output"})
	if err != nil {
		return result, err
	}
	expected := filepath.Join(out, ".labherd", "runs", r.ID, "output")
	if expected != r.Plan.OutputPath || (r.OutputPath != "" && expected != r.OutputPath) {
		return result, errors.New("实验输出位置与原计划不符")
	}
	if task.Request.Action == "clean" && (r.Finished == nil || (r.State != "succeeded" && r.State != "failed" && r.State != "canceled")) {
		return result, errors.New("仅能清理已结束实验的临时文件")
	}
	args := map[string]any{
		"id": r.ID, "owner": r.Owner, "root": s.dirs["code"], "output_root": selected.Storage[0], "account": s.target.Account,
		"container": r.Container, "gpu": t.GPU, "request": task.Request,
	}
	program := strings.Join([]string{probeSource, receiverSource, replicaSource, runHostSource, resultHostSource}, "\n")
	host, fn := s.target, "result_host"
	if task.Request.Action == "pull" {
		for _, n := range cfg.Nodes {
			if !n.Local {
				continue
			}
			for _, o := range n.Origins {
				if strings.HasPrefix(source+"/", o.Path+"/") {
					return result, errors.New("取回目录不能位于只读原件内")
				}
			}
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return result, errors.New("无法验证取回目录身份")
		}
		args = map[string]any{"ssh": host.SSH, "key_file": host.keyFile, "source": source, "identity": []uint64{st.Dev, st.Ino}, "target": args, "rate": cfg.pullRate}
		// The local receiver streams from a single, fixed remote helper.
		// No directory manifest or file bytes pass through the Controller.
		receiver := "result_program=base64.b64decode('" + base64.StdEncoding.EncodeToString([]byte(program)) + "')"
		host, fn = target{}, "pull_result"
		program = strings.Join([]string{probeSource, receiverSource, replicaSource, runHostSource, senderSource, resultHostSource, receiver, resultPullSource}, "\n")
	}
	reply, err := runHelper(ctx, host, program, fn, args, report)
	if err != nil {
		return result, err
	}
	if reply.FileResult == nil {
		return result, errors.New("未收到实验文件操作结果")
	}
	return *reply.FileResult, nil
}
