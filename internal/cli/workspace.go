package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"
)

type credential struct {
	Controller string `json:"controller"`
	User       string `json:"user_id"`
	Token      string `json:"token"`
}

type workspaceClient struct {
	credential
	path   string
	secret string
}

type responseError struct {
	Code    int
	Message string `json:"error"`
}

func (e *responseError) Error() string {
	return fmt.Sprintf("workspace HTTP %d %s", e.Code, safe(e.Message))
}

func newWorkspaceClient(addr string, login bool) (*workspaceClient, error) {
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid controller URL")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	c := &workspaceClient{path: filepath.Join(dir, "labherd", "session.json")}
	c.Controller = u.JoinPath("/").String()
	if login {
		return c, nil
	}
	saved, err := readCredential(c.path)
	if err != nil {
		return nil, err
	}
	if saved.Controller != c.Controller {
		return nil, errors.New("工作区地址已变化，请重新登录")
	}
	c.credential = saved
	return c, nil
}

func readCredential(path string) (credential, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 8192 {
		return credential{}, errors.New("请先运行 labherd login，确认 session.json 仅本人可读")
	}
	data, err := os.ReadFile(filepath.Clean(path))
	var saved credential
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.User == "" || len(saved.Token) != 43 {
		return credential{}, errors.New("会话无效，请重新登录")
	}
	return saved, nil
}

func (c *workspaceClient) request(ctx context.Context, method, path string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	var rd io.Reader
	if input != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Controller, "/")+"/api/v1/workspace/"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LabHerd-Request", "workspace")
	req.Header.Set("Cache-Control", "no-store")
	if c.Token != "" {
		req.Header.Set("X-LabHerd-User", c.User)
		// #nosec G124 -- This is an outbound Cookie header, scoped to the saved URL. Redirects are disabled.
		req.AddCookie(&http.Cookie{Name: "labherd_session", Value: c.Token})
	}
	if path == "runner/register" {
		req.Header.Set("X-LabHerd-Results", "1")
		req.Header.Set("X-LabHerd-Transfers", "1")
	}
	if c.secret != "" {
		req.Header.Set("X-LabHerd-Runner", c.secret)
	}
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := responseError{Code: resp.StatusCode}
		_ = dec.Decode(&e)
		e.Code = resp.StatusCode
		return &e
	}
	if path == "login" {
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "labherd_session" {
				c.Token = cookie.Value
			}
		}
	}
	if output != nil {
		return dec.Decode(output)
	}
	return nil
}

func (c *workspaceClient) persist() error {
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(c.credential)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), c.path)
}

func (c *workspaceClient) login(ctx context.Context, name, expected string, stderr io.Writer) error {
	if name == "" {
		return errors.New("请指定网页用户名，例如 labherd login --user researcher")
	}
	var password []byte
	var err error
	if term.IsTerminal(0) {
		_, _ = fmt.Fprint(stderr, "工作区密码（输入隐藏） ")
		password, err = term.ReadPassword(0)
		_, _ = fmt.Fprintln(stderr)
	} else {
		password, err = io.ReadAll(io.LimitReader(os.Stdin, 75))
		password = bytes.TrimSuffix(bytes.TrimSuffix(password, []byte("\n")), []byte("\r"))
	}
	if err != nil || len(password) == 0 || len(password) > 72 || bytes.ContainsAny(password, "\r\n\x00") {
		return errors.New("请从标准输入提供一行工作区密码")
	}
	var reply struct{ User struct{ ID, Role string } }
	if err = c.request(ctx, "POST", "login", map[string]string{"username": name, "password": string(password)}, &reply); err != nil {
		return err
	}
	if len(c.Token) != 43 || reply.User.ID == "" {
		return errors.New("invalid login response")
	}
	c.User = reply.User.ID
	if expected != "" && c.User != expected {
		err = errors.New("账号与已绑定的个人配置不符，保留原会话")
	} else if reply.User.Role != "user" {
		err = errors.New("当前账号仅可查看监控")
	} else {
		err = c.persist()
	}
	if err != nil {
		_ = c.request(ctx, "POST", "logout", struct{}{}, nil)
	}
	return err
}
