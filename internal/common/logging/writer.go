// Package logging 将服务日志与可能阻塞的输出端隔离。
package logging

import (
	"bytes"
	"io"
	"sync"
	"time"
)

// Writer 交给 slog.TextHandler 使用。出口写满时丢弃失败的记录，
// 管道阻塞时只保留有限条日志，不阻塞采样、会话或请求处理。
type Writer struct {
	mu     sync.Mutex
	queue  chan []byte
	done   chan struct{}
	closed bool
}

// New 启动唯一的写入协程。调用者在进程退出前调用 Stop。
func New(dst io.Writer) *Writer {
	w := &Writer{queue: make(chan []byte, 64), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		for line := range w.queue {
			// 不重试或把错误写回同一出口。空间恢复后继续写后续记录。
			_, _ = dst.Write(line)
		}
	}()
	return w
}

// Write 复制一条日志后立即返回。队列已满时丢弃新日志。
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	// 生产端在锁内串行，只有后台读协程能在此处并发缩短队列。
	if len(w.queue) == cap(w.queue) {
		return 0, io.ErrShortWrite
	}
	w.queue <- bytes.Clone(p)
	return len(p), nil
}

// Stop 尝试排空队列，即使日志接收端停止读取也不无限等待。
func (w *Writer) Stop() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.queue)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
	case <-time.After(250 * time.Millisecond):
	}
}
