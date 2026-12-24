package cli

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

//go:embed run_assets.py
var runAssetsSource string

//go:embed run_bridge.py
var runBridgeSource string

//go:embed run_host.py
var runHostSource string

type runReply struct {
	Digests    map[string]assetDigest `json:"digests"`
	FileResult *runner.FileResult     `json:"file_result,omitempty"`
	runner.RunUpdate
	LibrariesDigest string            `json:"libraries_digest"`
	ImageID         string            `json:"image_id"`
	Error           string            `json:"error"`
	Argv            []string          `json:"argv"`
	Inputs          []runner.RunInput `json:"inputs"`
	Mounts          []json.RawMessage `json:"mounts"`
	Locations       []runner.Location `json:"locations"`
}

// No user command, path, or environment variable is expanded by an SSH shell.
// Transfer the program over stdin, including the potentially large input list.
func runHelper(ctx context.Context, ssh, program, fn string, req map[string]any, report func(runner.Progress)) (runReply, error) {
	var result runReply
	payload, err := json.Marshal(req)
	if err != nil {
		return result, err
	}
	code := program + "\nimport base64\ntry:\n    reply=" + fn + "(json.loads(base64.b64decode('" + base64.StdEncoding.EncodeToString(payload) + "')))\nexcept Exception as exc:\n    reply={'error': str(exc)[:500] or type(exc).__name__}\nprint(json.dumps(reply))\n"
	var cmd *exec.Cmd
	if ssh != "" {
		// #nosec G204 -- SSH target is from the validated personal config and follows --.
		cmd = exec.CommandContext(ctx, "ssh", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oForwardAgent=no", "-oClearAllForwardings=yes", "-oConnectTimeout=6", "-oServerAliveInterval=10", "-oServerAliveCountMax=3", "--", ssh, "python3 -I -B -")
	} else {
		cmd = exec.CommandContext(ctx, "python3", "-I", "-B", "-")
	}
	cmd.Stdin = strings.NewReader(code)
	cmd.Stderr = &progressWriter{report: report}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil || len(out) > 3<<20 || json.Unmarshal(out, &result) != nil {
		return result, errors.New("执行助手未返回有效结果，请检查 SSH、Python 和磁盘")
	}
	if result.Error != "" {
		return result, errors.New(result.Error)
	}
	return result, nil
}

func (s *runSession) host(ctx context.Context, op string, extra map[string]any) (runReply, error) {
	r := s.run
	req := map[string]any{
		"id": r.ID, "owner": r.Owner, "op": op, "account": s.target.Account,
		"gpu": r.Work.Target.GPU, "root": s.dirs["code"], "container": r.Container,
	}
	if op == "status" || op == "cancel" {
		// Recovering a container remains possible after a policy change. Read
		// log evidence only when both the source and output are still authorized.
		if info, err := os.Lstat(r.Work.Source); err == nil && s.allowed[r.Work.Source] != nil && os.SameFile(info, s.allowed[r.Work.Source]) {
			path := r.Work.Target.Paths["output"]
			if path == "" {
				path = r.Work.Target.Storage
			}
			for _, d := range s.target.Storage {
				if d.Path == path && d.OwnerID == s.cfg.identity().ID && (len(d.Uses) == 0 || slices.Contains(d.Uses, "output")) {
					req["output_root"] = d
				}
			}
		}
	}
	maps.Copy(req, extra)
	withTransfers := s.cfg.transfers && (r.Work.Target.Cache == "memory" || r.Work.Target.Cache == "tmpfs") && r.Plan != nil &&
		slices.Contains([]string{"status", "launch", "cancel", "unpin"}, op)
	if withTransfers {
		inputs := s.transferInputs()
		req["transfer_inputs"] = inputs
		for _, item := range r.Plan.Inputs {
			if item.Copy && !slices.ContainsFunc(inputs, func(v map[string]any) bool { return v["copy_id"] == item.CopyID }) {
				req["transfer_unavailable"] = true
				break
			}
		}
		req["node"] = s.target.ID
	}
	var report func(runner.Progress)
	if op == "launch" {
		report = s.progress
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	return runHelper(ctx, s.target.SSH, replicaProgram(withTransfers)+"\n"+runHostSource, "run_host", req, report)
}

func (s *runSession) bridge(ctx context.Context, op string, copyInputs bool) (runReply, error) {
	r := s.run
	paths := map[string]string{}
	for role, d := range s.dirs {
		paths[role] = d.Path
	}
	paths["input"] = paths["dataset"]
	args := map[string]any{
		"endpoints": s.endpoints, "target": s.target.ID, "owner": r.Owner, "roots": paths, "op": op,
		"assets": r.Assets, "command": r.Command, "argv": r.Argv, "copy": copyInputs,
		"run_id": r.ID, "cache": r.Work.Target.Cache, "transfers": s.cfg.transfers, "known": s.cfg.digests.snapshot(),
	}
	if r.Plan != nil {
		args["inputs"] = r.Plan.Inputs
	}
	receiver := replicaProgram(s.cfg.transfers)
	verify := replicaProgram(false) + "\n" + runAssetsSource + "\nendpoint=checked_asset\n"
	code := receiver + "\n" + senderSource + "\n" + locationSource + "\n" + runBridgeSource +
		"\nreceiver_source='" + base64.StdEncoding.EncodeToString([]byte(receiver)) +
		"'\nverify_program='" + base64.StdEncoding.EncodeToString([]byte(verify)) + "'\n"
	reply, err := runHelper(ctx, "", code, "run_bridge", args, s.progress)
	if err == nil {
		s.cfg.digests.remember(reply.Digests)
	}
	return reply, err
}

// Recovery can outlive the initial authorization. Use only storage roots
// still available to this account for the original purpose, never a path
// supplied by the Controller alone. Status and cancellation still work
// independently if an old input root is no longer authorized.
func (s *runSession) transferInputs() []map[string]any {
	var inputs []map[string]any
	for _, item := range s.run.Plan.Inputs {
		if !item.Copy || !runID.MatchString(item.CopyID) {
			continue
		}
		use := item.From.Kind
		if use == "input" {
			use = "dataset"
		}
		if use != "dataset" && use != "environment" {
			continue
		}
		for _, d := range s.target.Storage {
			if d.Path != item.Root || d.OwnerID != s.cfg.identity().ID || len(d.Uses) > 0 && !slices.Contains(d.Uses, use) {
				continue
			}
			inputs = append(inputs, map[string]any{
				"root": d, "copy_id": item.CopyID, "content": item.Content, "asset_id": item.From.ID,
				"kind": item.From.Kind, "source": item.From.Source,
			})
			break
		}
	}
	return inputs
}
