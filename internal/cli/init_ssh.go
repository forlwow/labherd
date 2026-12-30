package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Keep the identity scoped to this personal workspace and this exact login.
// OpenSSH's normal configuration remains untouched for all other destinations.
func keyPath(home, owner string, t target) string {
	id := sha256.Sum256([]byte(owner + "\x00" + t.ID + "\x00" + t.SSH))
	return filepath.Join(home, ".ssh", "labherd", fmt.Sprintf("%x", id[:16]), "id_ed25519")
}

func sshArgs(t target, command string) []string {
	args := []string{"-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oForwardAgent=no", "-oClearAllForwardings=yes", "-oConnectTimeout=6", "-oServerAliveInterval=10", "-oServerAliveCountMax=3"}
	if t.keyFile != "" {
		args = append(args, "-oIdentitiesOnly=yes", "-i", t.keyFile)
	}
	return append(args, "--", t.SSH, command)
}

func ensureKey(ctx context.Context, path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("专用密钥目录须为本人私有目录")
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if _, err = os.Lstat(path + ".pub"); !errors.Is(err, os.ErrNotExist) {
			return errors.New("已有同名公钥，拒绝覆盖")
		}
		// Generate in a private temporary directory. Hard links never replace a
		// key created by a concurrent init or follow a destination symlink.
		tmp, err := os.MkdirTemp(dir, ".new-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		base := filepath.Join(tmp, "id_ed25519")
		// #nosec G204 -- generated private path, no shell interpretation.
		if err = exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "LabHerd", "-f", base).Run(); err != nil {
			return fmt.Errorf("生成专用密钥失败，请检查 ssh-keygen 和磁盘容量。%w", err)
		}
		if err = os.Link(base, path); err != nil {
			return err
		}
		if err = os.Link(base+".pub", path+".pub"); err != nil {
			return err
		}
	}
	for _, file := range []string{path, path + ".pub"} {
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 || info.Mode().Perm()&0o022 != 0 || file == path && info.Mode().Perm()&0o077 != 0 {
			return errors.New("专用密钥文件缺失或权限异常，请核对后重试")
		}
	}
	// Do not feed a replaced or multi-key .pub file to ssh-copy-id.
	// #nosec G204 -- fixed local identity path.
	pub, err := exec.CommandContext(ctx, "ssh-keygen", "-y", "-P", "", "-f", path).Output()
	if err != nil {
		return errors.New("无法核实专用密钥")
	}
	actual, err := os.ReadFile(filepath.Clean(path + ".pub"))
	fields := strings.Fields(string(pub))
	if err != nil || len(fields) < 2 || string(actual) != fields[0]+" "+fields[1]+" LabHerd\n" {
		return errors.New("专用公钥与私钥不匹配")
	}
	return nil
}

// Probe a fresh connection. A changed fingerprint, DNS failure, or any error
// other than authentication failure must not trigger key installation.
func probeLogin(ctx context.Context, t target, trustPrompt bool, stderr io.Writer) (bool, error) {
	args := append([]string{"-oControlPath=none", "-oPreferredAuthentications=publickey"}, sshArgs(t, "id -un")...)
	if trustPrompt {
		args = append([]string{"-oStrictHostKeyChecking=ask", "-oBatchMode=no", "-oNumberOfPasswordPrompts=0"}, args...)
	}
	// #nosec G204 -- validated destination follows -- and the command is fixed.
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SSH_ASKPASS_REQUIRE=never")
	var diag strings.Builder
	cmd.Stderr = &diag
	if trustPrompt {
		cmd.Stderr = io.MultiWriter(stderr, &diag)
	}
	out, err := cmd.Output()
	if err == nil {
		if strings.TrimSpace(string(out)) != t.Account {
			return false, errors.New("有效 Linux 用户名与登记不符")
		}
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != 255 {
		return false, fmt.Errorf("无法核对 SSH 登录。%w", err)
	}
	msg := diag.String()
	if strings.Contains(msg, "REMOTE HOST IDENTIFICATION HAS CHANGED") {
		return false, errors.New("主机指纹已变化，请另行核实")
	}
	if !trustPrompt && strings.Contains(msg, "is known") && strings.Contains(msg, "Host key verification failed") {
		_, _ = fmt.Fprintln(stderr, "请与服务器管理员核对 OpenSSH 显示的主机指纹，确认后才会保存到 known_hosts。")
		return probeLogin(ctx, t, true, stderr)
	}
	if strings.Contains(msg, ": Permission denied (") {
		return false, nil
	}
	return false, errors.New("主机指纹或连接未核实，跳过安装")
}

func setupSSH(ctx context.Context, owner string, t *target, input *bufio.Scanner, stderr io.Writer) error {
	ok, err := probeLogin(ctx, *t, false, stderr)
	if err != nil || ok {
		return err
	}
	if !ask(input, stderr, "为 "+t.SSH+" 创建或复用本机专用无口令密钥，并将公钥追加到该账号的 authorized_keys？") {
		return errors.New("未授权安装公钥")
	}
	if _, err = exec.LookPath("ssh-copy-id"); err != nil {
		return errors.New("缺少 ssh-copy-id，请安装 OpenSSH 客户端")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := keyPath(home, owner, *t)
	if err = ensureKey(ctx, path); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stderr, "请按 OpenSSH 提示在终端输入目标机密码。LabHerd 不接收该密码。")
	// Use a fixed relative filename: some ssh-copy-id versions interpret -i via eval.
	// #nosec G204 -- validated account@host, no option or shell fragments.
	cmd := exec.CommandContext(ctx, "ssh-copy-id", "-i", "./id_ed25519.pub", "-o", "StrictHostKeyChecking=yes", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=6", "--", t.SSH)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stderr, stderr
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("公钥安装未确认，请检查目标账号和权限。%w", err)
	}
	t.keyFile = path
	ok, err = probeLogin(ctx, *t, false, stderr)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("公钥安装后免密验证未通过")
	}
	return nil
}
