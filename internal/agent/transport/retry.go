package transport

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RunWithRetry 在 Controller 临时拒收或不可用时退避重连。
// 序号属于 Agent 实例，不能随会话重新计数。目前只恢复实时采样，不补发。
func RunWithRetry(ctx context.Context, cfg Config, log *slog.Logger) error {
	var seq uint64
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := runSession(ctx, cfg, log, &seq)
		if ctx.Err() != nil {
			return nil
		}
		code := status.Code(err)
		if code != codes.ResourceExhausted && code != codes.Unavailable && !errors.Is(err, ErrSessionClosed) {
			return err
		}
		// 仅握手成功不足以重置退避，满盘时可能每次都在第一批被拒绝。
		if time.Since(start) >= time.Minute {
			backoff = time.Second
		}
		delay := backoff - rand.N(backoff/5) //nolint:gosec // 仅用于错开各节点的重连时间
		log.Warn("controller temporarily unavailable", "err", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		backoff = min(2*backoff, time.Minute)
	}
	return nil
}
