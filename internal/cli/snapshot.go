package cli

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/forlwow/labherd/internal/runner"
)

//go:embed snapshot.py
var receiverSource string

//go:embed sender.py
var senderSource string

func transfer(ctx context.Context, t target, d root, j runner.Job, res runner.Result, identity os.FileInfo, disk *storage, account string) (runner.Result, error) {
	st, ok := identity.Sys().(*syscall.Stat_t)
	if !ok {
		return res, errors.New("无法验证授权目录身份")
	}
	req := map[string]any{"project": j.Request.ProjectID, "job": j.ID, "device": disk.Device, "mount_id": disk.MountID, "root": d, "account": account}
	if pin := j.Pin; pin != nil {
		if pin.Account != account || disk.Device == nil || *disk.Device != pin.Device || disk.MountID != pin.MountID {
			return res, errors.New("代码盘或登录账号已改变，请重新预览")
		}
		req["run_digest"] = pin.Digest
	}
	args := map[string]any{"identity": []uint64{st.Dev, st.Ino}, "ssh": t.SSH, "key_file": t.keyFile, "work": j.Request, "request": req, "usable": res.Usable}
	data, err := json.Marshal(args)
	if err != nil {
		return res, err
	}
	receiver := probeSource + "\n" + receiverSource + "\n" + replicaSource
	input := receiver + "\n" + senderSource + "\nreceiver_source='" + base64.StdEncoding.EncodeToString([]byte(receiver)) + "'\nmain(json.loads(base64.b64decode('" + base64.StdEncoding.EncodeToString(data) + "')))\n"
	cmd := exec.CommandContext(ctx, "python3", "-I", "-B", "-")
	cmd.Stderr = &progressWriter{report: j.Report}
	cmd.Stdin = strings.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return res, errors.New("代码准备中断，请检查本地 Python、磁盘与网络")
	}
	reply := struct {
		*runner.Result
		Error string `json:"error"`
	}{Result: &res}
	if json.Unmarshal(out, &reply) != nil {
		return res, errors.New("无法读取代码准备结果")
	}
	if reply.Error != "" {
		return res, errors.New(reply.Error)
	}
	res.Message = "预览已完成，尚未传输代码"
	if j.Request.Action == "sync" {
		if res.Snapshot == "" {
			return res, errors.New("没有收到快照确认")
		}
		res.Message = "代码快照已校验"
		if res.Added+res.Changed+res.Deleted == 0 {
			res.Message = "代码没有变化，已复用原快照"
		}
	}
	return res, nil
}
