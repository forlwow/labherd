package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/forlwow/labherd/internal/runner"
)

func retryView(ctx context.Context, err error, stderr io.Writer) bool {
	var resp *responseError
	var network net.Error
	retry := errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, errTransientRead)
	if errors.As(err, &resp) {
		retry = retry || resp.Code >= 500 || resp.Code == 429 || resp.Code == 409 &&
			(strings.Contains(resp.Message, "Runner 离线") || strings.Contains(resp.Message, "请稍后重试"))
	}
	if ctx.Err() != nil || !retry {
		return false
	}
	_, _ = fmt.Fprintln(stderr, "连接暂不可用，正在从上次位置重试。Ctrl+C 可退出查看。")
	return waitFor(ctx, time.Second) == nil
}

var errTransientRead = errors.New("读取任务已中断")

func transientRead(t runner.ResultTask, err error) bool {
	var resp *responseError
	if t.ID != "" && errors.As(err, &resp) && resp.Code == 404 {
		// A Controller restart discards the interactive cache. The run
		// itself is checked again when we submit the same read cursor.
		return true
	}
	return t.State == "failed" && (strings.Contains(t.Error, "Runner 已更换") ||
		strings.Contains(t.Error, "文件正在更新") || strings.Contains(t.Error, "读取期间文件已截短") ||
		strings.Contains(t.Error, "执行助手未返回有效结果"))
}

// textView keeps the partial UTF-8 rune between reads. Terminal output may
// contain arbitrary bytes; permit text, newlines, progress returns and SGR only.
type textView struct {
	pending []byte
	escape  string
}

func (v *textView) filter(data []byte, final bool) string {
	b := append(v.pending, data...)
	v.pending = nil
	var out strings.Builder
	for len(b) > 0 {
		if !final && !utf8.FullRune(b) {
			v.pending = append(v.pending, b...)
			break
		}
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		if v.escape != "" {
			switch {
			case v.escape == "\x1b" && r == '[':
				v.escape += "["
				continue
			case len(v.escape) >= 2 && len(v.escape) < 48 && (r == ';' || r >= '0' && r <= '9'):
				v.escape += string(r)
				continue
			case len(v.escape) >= 2 && r == 'm':
				out.WriteString(v.escape + "m")
				v.escape = ""
				continue
			}
			v.escape = ""
			// Strip the unsupported control introducer and its command.
			if r != '\n' && r != '\r' && r != 27 {
				continue
			}
		}
		if r == 27 {
			v.escape = "\x1b"
		} else if r == '\n' || r == '\r' || r == '\t' || unicode.IsPrint(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func firstLines(data []byte, lines *int) []byte {
	for i, b := range data {
		if b == '\n' {
			*lines = *lines - 1
			if *lines == 0 {
				return data[:i+1]
			}
		}
	}
	return data
}

func (c *workspaceClient) readText(ctx context.Context, id, cmd string, req runner.FileRequest, o privateOptions, out, stderr io.Writer) error {
	if cmd != "cat" && (o.lines < 1 || o.lines > 10000) {
		return errors.New("-n 范围为 1 到 10000")
	}
	req.Action, req.Limit = "read", 262144
	if cmd == "logs" {
		if o.stdout && o.stderr {
			return errors.New("--stdout 与 --stderr 只能选一项")
		}
		req.Area, req.Path = "logs", "combined.log"
		if o.stdout {
			req.Path = "stdout.log"
		} else if o.stderr {
			req.Path = "stderr.log"
		}
	}
	if cmd == "tail" || cmd == "logs" {
		req.Tail = o.lines
	}
	lines := o.lines
	var view textView
	var finalPoll bool
	var end int64 = -1
	for {
		t, err := c.fileOperation(ctx, id, req)
		if err != nil {
			if ctx.Err() != nil && o.follow {
				return nil
			}
			if o.follow && transientRead(t, err) {
				err = fmt.Errorf("%w: %w", errTransientRead, err)
			}
			if o.follow && retryView(ctx, err, stderr) {
				continue
			}
			missing := t.State == "failed" && (strings.Contains(t.Error, "No such file or directory") || strings.Contains(t.Error, "[Errno 2]"))
			if cmd == "logs" && req.Path == "combined.log" && missing && req.Cursor == "" {
				_, _ = fmt.Fprintln(stderr, "无法读取合并日志，改读标准输出。另用 --stderr 查看错误。")
				req.Path = "stdout.log"
				continue
			}
			rotating := req.Cursor != "" && missing
			if o.follow && t.State == "failed" && (rotating || cmd == "logs" && req.Cursor == "") {
				r, check := c.runAction(ctx, id, "status")
				if check != nil && retryView(ctx, check, stderr) {
					continue
				}
				if check == nil && r.Finished == nil && (rotating || r.State == "starting" || r.State == "preparing" || r.State == "building" || r.State == "waiting") {
					if !rotating && !o.stdout && !o.stderr {
						req.Path = "combined.log"
					}
					if waitFor(ctx, time.Second) != nil {
						return nil
					}
					continue
				}
			}
			return err
		}
		res := t.Result
		if res.Reset {
			if !o.follow {
				return errors.New("读取期间文件已变化，请重新读取")
			}
			_, _ = fmt.Fprintln(stderr, "文件已替换或截断，从新文件开头继续。")
			view = textView{}
		}
		if end < 0 && !o.follow && res.Entry != nil {
			end = res.Entry.Size
		}
		data := res.Data
		if bytes.IndexByte(data, 0) >= 0 {
			return errors.New("检测到二进制文件，请使用 pull 取回")
		}
		if res.NextOffset < 0 || (!res.Reset && res.NextOffset < req.Offset) || (!res.EOF && (len(data) == 0 || res.NextOffset == req.Offset && !res.Reset)) {
			return errors.New("文件读取位置未推进")
		}
		if cmd == "head" {
			data = firstLines(data, &lines)
			res.NextOffset -= int64(len(res.Data) - len(data))
		}
		eof := res.EOF || end >= 0 && res.NextOffset >= end || cmd == "head" && lines == 0
		chunk := view.filter(data, eof && (!o.follow || finalPoll))
		if o.json {
			if chunk != "" || !o.follow || res.Reset {
				err = json.NewEncoder(out).Encode(record{"text": chunk, "reset": res.Reset, "eof": eof, "next_offset": res.NextOffset, "path": req.Path})
			}
		} else {
			_, err = io.WriteString(out, chunk)
		}
		if err != nil {
			return err
		}
		if eof && (!o.follow || finalPoll) {
			return nil
		}
		req.Offset, req.Cursor, req.Tail = res.NextOffset, res.Cursor, 0
		if !o.follow && end >= 0 {
			req.Limit = int(min(int64(req.Limit), end-req.Offset))
		}
		if !eof {
			continue
		}
		r, err := c.runAction(ctx, id, "status")
		if err != nil {
			if retryView(ctx, err, stderr) {
				continue
			}
			return err
		}
		if r.Finished != nil {
			// Flush bytes produced between the previous read and observed exit.
			finalPoll = true
		} else if waitFor(ctx, time.Second) != nil {
			return nil
		}
	}
}
