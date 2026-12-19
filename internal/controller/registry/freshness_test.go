package registry

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

func liveHello() *agentv1.Hello {
	h := hello("a", "1")
	h.SupportsSampleRef = true
	h.Gpus[0].MemoryTotalBytes = 100
	h.Gpus = append(h.Gpus, &agentv1.GpuInfo{Uuid: "busy", MemoryTotalBytes: 100})
	return h
}

func liveBatch(seq uint64, ref string, at time.Time) *agentv1.MetricsBatch {
	m := sampleAt(at)
	m.SampleRef = ref
	for _, id := range []string{"GPU-a", "busy"} {
		m.Gpus = append(m.Gpus, &agentv1.GpuMetrics{Uuid: id, UtilizationRatio: new(0.0), MemoryUsedBytes: new(uint64(0))})
	}
	return testBatch(seq, m)
}

func liveSnapshot(seq uint64, ref string, at time.Time) *agentv1.ProcessSnapshot {
	return &agentv1.ProcessSnapshot{
		Seq: seq, SampleRef: ref, CollectedAt: timestamppb.New(at),
		Processes: []*agentv1.GpuProcess{{GpuUuid: "busy", Pid: 1}},
	}
}

func TestRegistry_SkewAcrossSnapshotBoundaries(t *testing.T) {
	t.Parallel()
	for _, skew := range []time.Duration{-30 * time.Second, -10 * time.Second, 10 * time.Second, 30 * time.Second} {
		t.Run(skew.String(), func(t *testing.T) {
			r, c := newTestRegistry()
			s, _ := r.Connect(t.Context(), liveHello())
			var since time.Time
			check := func() {
				t.Helper()
				n := r.List()[0]
				free := n.GPUStates["GPU-a"]
				if free.Load != "free" || free.Since != since || n.GPUStates["busy"].Load != "low" {
					t.Fatalf("at %v: %+v", c.t, n)
				}
			}
			// 先取得确认，两秒后交付。检查每轮新指标和进程快照到达前后。
			var pending []*agentv1.MetricsBatch
			for i := uint64(1); i <= 75; i++ {
				// 连续观察 65 秒后模拟一次校时。
				if i == 69 {
					skew = -skew
				}
				pending = append(pending, liveBatch(i, s.SampleRef(), c.t.Add(skew)))
				if len(pending) > 2 {
					b := pending[0]
					pending = pending[1:]
					if i > 3 {
						check()
					}
					s.RecordBatch(b)
					if i > 3 {
						check()
					}
					m := b.GetSamples()[0]
					if (i-3)%5 == 0 {
						s.RecordProcesses(liveSnapshot((i-3)/5+1, m.GetSampleRef(), m.GetCollectedAt().AsTime()))
					}
					if i == 3 {
						since = c.t
					}
					check()
					if n := mustGet(t, r, "a"); n.LastSample != m || n.SampleReceivedAt != c.t {
						t.Fatal(n)
					}
				}
				c.advance(time.Second)
			}
		})
	}
}

func TestRegistry_IndependentExpiryAndRecovery(t *testing.T) {
	t.Parallel()
	for _, stopMetrics := range []bool{true, false} {
		r, c := newTestRegistry()
		s, _ := r.Connect(t.Context(), liveHello())
		old := s.SampleRef()
		at := c.t
		s.RecordBatch(liveBatch(1, old, at))
		s.RecordProcesses(liveSnapshot(1, old, at))
		for i := uint64(2); i <= 16; i++ {
			c.advance(time.Second)
			s.Touch()
			if stopMetrics {
				s.RecordProcesses(liveSnapshot(i, s.SampleRef(), c.t))
			} else {
				s.RecordBatch(liveBatch(i, s.SampleRef(), c.t))
			}
		}
		if n := mustGet(t, r, "a"); n.GPUStates["GPU-a"].Since != at {
			t.Fatal(n)
		}
		c.advance(time.Nanosecond)
		s.Touch()
		for _, ref := range []string{old, "", "unknown"} {
			s.RecordBatch(liveBatch(17, ref, c.t))
			s.RecordProcesses(liveSnapshot(17, ref, c.t))
		}
		n := mustGet(t, r, "a")
		if n.Status != StatusOnline || n.GPUStates != nil || (n.Processes != nil) != stopMetrics ||
			n.SampleReceivedAt.Equal(at) != stopMetrics || n.ProcessesReceivedAt.Equal(at) == stopMetrics {
			t.Fatal(n)
		}
		ref := s.SampleRef()
		s.RecordBatch(liveBatch(18, ref, c.t))
		s.RecordProcesses(liveSnapshot(18, ref, c.t))
		if got := mustGet(t, r, "a").GPUStates["GPU-a"].Since; got != c.t {
			t.Fatal(got)
		}
	}
}

func TestRegistry_ReplayAndFailedCollection(t *testing.T) {
	t.Parallel()
	r, c := newTestRegistry()
	h := liveHello()
	s, _ := r.Connect(t.Context(), h)
	old := s.SampleRef()
	s.RecordBatch(liveBatch(1, old, c.t))
	s.RecordProcesses(liveSnapshot(1, old, c.t))
	c.advance(time.Second)
	ref := s.SampleRef()
	failed := liveSnapshot(2, ref, c.t)
	failed.Unavailable = true
	s.RecordProcesses(failed)
	s.RecordProcesses(liveSnapshot(2, ref, c.t))
	s.RecordBatch(liveBatch(1, ref, c.t))
	n := mustGet(t, r, "a")
	if n.GPUStates != nil || n.Processes != nil || n.SampleReceivedAt.Equal(c.t) {
		t.Fatal(n)
	}
	next, _ := r.Connect(t.Context(), h)
	s.RecordBatch(liveBatch(2, ref, c.t))
	next.RecordProcesses(liveSnapshot(1, next.SampleRef(), c.t))
	next.RecordBatch(liveBatch(2, old, c.t))
	if n := mustGet(t, r, "a"); n.GPUStates != nil || n.SampleReceivedAt.Equal(c.t) {
		t.Fatal(n)
	}
	next.RecordBatch(liveBatch(3, next.SampleRef(), c.t))
	if n := mustGet(t, r, "a"); n.GPUStates["GPU-a"].Since != c.t {
		t.Fatal(n)
	}
	bad := liveBatch(4, next.SampleRef(), c.t)
	bad.Samples[0].CollectedAt = nil
	next.RecordBatch(bad)
	if n := mustGet(t, r, "a"); n.GPUStates != nil {
		t.Fatal(n)
	}
}

func TestRegistry_InvalidGPUData(t *testing.T) {
	t.Parallel()
	r, c := newTestRegistry()
	s, _ := r.Connect(t.Context(), liveHello())
	ref := s.SampleRef()
	s.RecordProcesses(liveSnapshot(1, ref, c.t))
	s.RecordBatch(liveBatch(1, ref, c.t))
	b := liveBatch(2, ref, c.t)
	b.Samples[0].Gpus[0].UtilizationRatio = new(-0.5)
	b.Samples[0].Gpus[1].MemoryUsedBytes = nil
	s.RecordBatch(b)
	if n := mustGet(t, r, "a"); len(n.GPUStates) > 0 {
		t.Fatal(n)
	}
}

func TestRegistry_SampleDiagnostics(t *testing.T) {
	t.Parallel()
	r, c := newTestRegistry()
	s, _ := r.Connect(t.Context(), hello("a", "1"))
	check := func(sample, processes string) {
		t.Helper()
		n := mustGet(t, r, "a")
		if n.FreshnessSource != "timestamp" || n.SampleStatus != sample || n.ProcessesStatus != processes {
			t.Fatal(n)
		}
	}
	check("waiting", "waiting")
	s.RecordBatch(testBatch(1, sampleAt(c.t.Add(10*time.Second))))
	s.RecordProcesses(&agentv1.ProcessSnapshot{CollectedAt: timestamppb.New(c.t), Unavailable: true})
	check("future", "failed")
	c.advance(6 * time.Second)
	check("fresh", "failed")
	s.Touch()
	c.advance(10 * time.Second)
	check("fresh", "stale")
	s.Close(nil)
	check("disconnected", "disconnected")
}
