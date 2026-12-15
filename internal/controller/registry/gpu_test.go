package registry

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

func TestRegistry_GPUStates(t *testing.T) {
	t.Parallel()
	r, clock := newTestRegistry()
	h := hello("a", "1")
	h.Gpus[0].MemoryTotalBytes = 100
	s, _ := r.Connect(t.Context(), h)
	const id = "GPU-a"
	check := func(want string) time.Time {
		t.Helper()
		state := mustGet(t, r, "a").GPUStates[id]
		if state.Load != want {
			t.Fatalf("load=%q want %q", state.Load, want)
		}
		return state.Since
	}
	sample := func(util float64, mem uint64) {
		clock.advance(time.Second)
		m := sampleAt(clock.t)
		m.Gpus = []*agentv1.GpuMetrics{{Uuid: id, UtilizationRatio: proto.Float64(util), MemoryUsedBytes: proto.Uint64(mem)}}
		s.RecordSample(m)
	}
	processes := func(ps ...*agentv1.GpuProcess) {
		clock.advance(time.Second)
		s.RecordProcesses(&agentv1.ProcessSnapshot{CollectedAt: timestamppb.New(clock.t), Processes: ps})
	}
	sample(0, 0)
	check("")
	processes()
	start := check("free")
	processes(&agentv1.GpuProcess{GpuUuid: id, Pid: 1, GraphicsOnly: true})
	if check("free") != start {
		t.Fatal("graphics process reset free duration")
	}
	processes(&agentv1.GpuProcess{GpuUuid: id, Pid: 2})
	check("low")
	s.RecordProcesses(&agentv1.ProcessSnapshot{CollectedAt: timestamppb.New(start)})
	check("low")
	sample(0.1, 0)
	check("partial")
	sample(0.8, 0)
	check("busy")
	processes()
	sample(0, 80)
	check("busy")
	sample(0, 10)
	check("partial")
	sample(0, 9)
	if !check("free").After(start) {
		t.Fatal("did not reset duration")
	}
	s.RecordProcesses(&agentv1.ProcessSnapshot{CollectedAt: timestamppb.New(clock.t), Unavailable: true})
	check("")
	if mustGet(t, r, "a").Processes != nil {
		t.Fatal("failed query looks empty")
	}
	processes()
	check("free")
	clock.advance(16 * time.Second)
	s.Touch()
	check("")
	processes()
	check("")
	sample(0, 0)
	if check("free") != clock.t {
		t.Fatal("stale interval counted as idle")
	}
	other, _ := r.Connect(t.Context(), h)
	processes()
	check("")
	other.RecordProcesses(&agentv1.ProcessSnapshot{CollectedAt: timestamppb.New(clock.t)})
	check("free")
	other.Close(nil)
	check("")
	if mustGet(t, r, "a").Processes != nil {
		t.Fatal("offline processes visible")
	}
}
