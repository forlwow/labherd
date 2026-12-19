package registry

import (
	"crypto/rand"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

const sampleTTL = 15 * time.Second

// 每条流单独保留确认。即使指标频率很高，64 个槽位也覆盖至少 16 秒。
// 重用标识时不能推进签发时间，否则旧采样会获得更长的有效期。
type sampleRefs struct {
	latest int
	acks   [64]struct {
		ref string
		at  time.Time
	}
}

// SampleRef 在发送确认前记录本机时刻。旧 Agent 不参与此协商。
func (s *Session) SampleRef() string {
	if s.refs == nil {
		return ""
	}
	var ref string
	s.update(func(_ *entry, now time.Time) {
		w := s.refs
		last := w.acks[w.latest]
		if last.ref == "" || now.Sub(last.at) >= 250*time.Millisecond {
			w.latest = (w.latest + 1) % len(w.acks)
			w.acks[w.latest].ref = rand.Text()
			w.acks[w.latest].at = now
		}
		ref = w.acks[w.latest].ref
	})
	return ref
}

// sampleStart 返回采集开始的时间下界。调用方持有注册表锁。
// 协商后缺失、未知或跨会话的标识不能退回使用 Agent 时间。
func (s *Session) sampleStart(ref string, ts *timestamppb.Timestamp) time.Time {
	if s.refs == nil {
		return ts.AsTime()
	}
	if ref != "" {
		for i := range s.refs.acks {
			if s.refs.acks[i].ref == ref {
				return s.refs.acks[i].at
			}
		}
	}
	return time.Time{}
}

// 新版从签发确认起计时，time.Sub 使用 Controller 的单调时钟。
// 仅旧版的采样时间可能超前，保留原有的 5 秒容差。
func fresh(start, now time.Time) bool {
	age := now.Sub(start)
	return !start.IsZero() && age >= -5*time.Second && age <= sampleTTL
}

func sampleStatus(start, connected, now time.Time) string {
	switch {
	case fresh(start, now):
		return "fresh"
	case start.IsZero() && now.Sub(connected) <= sampleTTL:
		return "waiting"
	case start.After(now):
		return "future"
	default:
		return "stale"
	}
}
