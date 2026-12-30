package cli

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

var errAlreadyPublished = errors.New("已发布的副本不可取消，请重新盘点")

//go:embed replica.py
var replicaSource string

//go:embed transfer.py
var transferSource string

func replicaProgram(transfers bool) string {
	program := probeSource + "\n" + receiverSource + "\n" + replicaSource
	if transfers {
		program += "\n" + transferSource
	}
	return program
}

//go:embed locations.py
var locationSource string

type endpoint struct {
	KeyFile  string           `json:"key_file,omitempty"`
	ID       string           `json:"id"`
	SSH      string           `json:"ssh"`
	Account  string           `json:"account"`
	Expected map[int]string   `json:"expected"`
	Origins  []origin         `json:"origins"`
	Roots    []authorizedRoot `json:"roots"`
}

type authorizedRoot struct {
	root
	MountID  string   `json:"mount_id,omitempty"`
	Purposes []string `json:"uses"`
}

func storageEndpoints(cfg config, work runner.Work, policy authorizer) ([]endpoint, error) {
	user := cfg.identity()
	var from *runner.Location
	if work.StorageWork != nil {
		from = work.StorageWork.From
	}
	var endpoints []endpoint
	for _, alias := range slices.Sorted(maps.Keys(cfg.Nodes)) {
		t := cfg.Nodes[alias]
		if err := authorizeProbe(policy, user, target{ID: t.ID}, options{}); err != nil {
			return nil, err
		}
		ep := endpoint{ID: t.ID, SSH: t.SSH, KeyFile: t.keyFile, Account: t.Account, Origins: t.Origins}
		for _, d := range t.Storage {
			if d.OwnerID != user.ID {
				continue
			}
			if err := policy.authorize(user, checkStorage, d.resource(t.ID)); err != nil {
				return nil, err
			}
			writes := (work.Action == "move" || work.Action == "copy") && work.Target.Node == t.ID && work.Target.Storage == d.Path
			removes := (work.Action == "move" || work.Action == "clean") && from != nil && from.Node == t.ID && from.Root == d.Path
			if writes || removes {
				if err := policy.authorize(user, manageReplica, d.resource(t.ID)); err != nil {
					return nil, err
				}
			}
			ep.Roots = append(ep.Roots, authorizedRoot{root: d, Purposes: d.Uses})
		}
		endpoints = append(endpoints, ep)
	}
	return endpoints, nil
}

func runStorage(ctx context.Context, cfg config, allowed map[string]os.FileInfo, j runner.Job) (runner.Result, error) {
	if !j.Resumable {
		if j.Control != "" || j.Request.Target.Cache != "" {
			return runner.Result{}, errors.New("该操作不支持断点传输，请重新核实 Runner 版本和任务")
		}
		return storageTask(ctx, cfg, allowed, j, false)
	}
	if !cfg.transfers || j.Request.Action != "copy" && j.Request.Action != "move" || j.Request.StorageWork == nil ||
		j.Request.StorageWork.From == nil || !runID.MatchString(j.ID) {
		return runner.Result{}, errors.New("无效的可恢复传输")
	}
	if j.Control != "cancel" {
		if j.Control != "" {
			return runner.Result{}, errors.New("未知的传输操作")
		}
		task, finish, handedOff := transferContext(ctx, &j)
		result, err := storageTask(task, cfg, allowed, j, false)
		finish()
		// A successful publication or move is final even if a late control
		// request raced the scan. Never repeat the destructive part of a move.
		if err == nil || handedOff.Load() {
			return result, err
		}
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, runner.ErrPause):
			return result, runner.ErrPause
		case errors.Is(cause, runner.ErrCancel):
			// The sender has stopped. Use a fresh context for the explicit
			// cleanup only, never for a lease loss or a Runner shutdown.
			if j.CleanupContext == nil {
				return result, fmt.Errorf("%w，缺少有效的清理任务，请重新取消传输", runner.ErrCleanup)
			}
			ctx = j.CleanupContext
		default:
			return result, err
		}
	}
	result, err := storageTask(ctx, cfg, allowed, j, true)
	if errors.Is(err, errAlreadyPublished) {
		return result, err
	}
	if err != nil {
		return result, fmt.Errorf("%w，%w", runner.ErrCleanup, err)
	}
	return result, runner.ErrCancel
}

func storageTask(ctx context.Context, cfg config, allowed map[string]os.FileInfo, j runner.Job, discard bool) (runner.Result, error) {
	var res runner.Result
	eps, err := storageEndpoints(cfg, j.Request, personalPolicy{})
	if err != nil {
		return res, err
	}
	// The controller supplies identities, never a host name or login command.
	nodes, fetchErr := fetchNodes(ctx, cfg)
	if fetchErr != nil && j.Request.Action != "scan" {
		return res, errors.New("无法核实存储节点身份，请恢复监控后重试")
	}
	for i, ep := range eps {
		for _, n := range nodes {
			if n.ID != ep.ID || n.Status != "online" || n.Sample != "fresh" {
				continue
			}
			expected := map[int]string{}
			for _, g := range n.GPUs {
				expected[g.Index] = g.UUID
			}
			if len(expected) == len(n.GPUs) {
				eps[i].Expected = expected
			}
		}
	}
	sources := map[string][]uint64{}
	for k, v := range allowed {
		if st, ok := v.Sys().(*syscall.Stat_t); ok {
			sources[k] = []uint64{st.Dev, st.Ino}
		}
	}
	args := map[string]any{"endpoints": eps, "job": j.ID, "work": j.Request, "sources": sources, "discard": discard, "attempt": j.Attempt}
	data, err := json.Marshal(args)
	if err != nil {
		return res, err
	}
	code := replicaProgram(cfg.transfers && j.Resumable)
	input := code + "\n" + senderSource + "\n" + locationSource + "\nmanage(json.loads(base64.b64decode('" + base64.StdEncoding.EncodeToString(data) + "')), '" + base64.StdEncoding.EncodeToString([]byte(code)) + "')\n"
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "-")
	cmd.Stderr = &progressWriter{report: j.Report}
	cmd.Stdin = strings.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if err != nil || len(out) > 3<<20 {
		return res, errors.New("存储任务中断或清单过大，请重新盘点核实位置")
	}
	var result struct {
		AlreadyPublished bool           `json:"already_published"`
		Report           *runner.Report `json:"report"`
		Message          string         `json:"message"`
		Error            string         `json:"error"`
	}
	if json.Unmarshal(out, &result) != nil || result.Report == nil {
		return res, errors.New("无法核实操作结果，请重新盘点")
	}
	res.Inventory, res.Message = result.Report, result.Message
	if discard && result.AlreadyPublished {
		return res, errAlreadyPublished
	}
	if result.Error != "" {
		return res, errors.New(result.Error)
	}
	return res, nil
}

// After the target takes over, a normal control request must not interrupt
// verification, publication, source cleanup or the inventory scan. Losing the Runner
// lease (or the user's job timeout) must still interrupt the whole operation.
func transferContext(ctx context.Context, j *runner.Job) (context.Context, func(), *atomic.Bool) {
	handedOff := &atomic.Bool{}
	if j.CleanupContext == nil {
		return ctx, func() {}, handedOff
	}
	report := j.Report
	j.Report = func(p runner.Progress) {
		if slices.Contains([]string{"received", "verify", "persist", "memory", "publish", "clean", "scan"}, p.Stage) {
			handedOff.Store(true)
		}
		if report != nil {
			report(p)
		}
	}
	task, cancel := context.WithCancel(j.CleanupContext)
	stop := context.AfterFunc(ctx, func() {
		cause := context.Cause(ctx)
		if !handedOff.Load() || (!errors.Is(cause, runner.ErrPause) && !errors.Is(cause, runner.ErrCancel)) {
			cancel()
		}
	})
	return task, func() { stop(); cancel() }, handedOff
}
