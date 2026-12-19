// Package integration exercises the real gRPC and HTTP handlers together.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
	"github.com/forlwow/labherd/internal/agent/transport"
	"github.com/forlwow/labherd/internal/controller/api"
	"github.com/forlwow/labherd/internal/controller/registry"
	"github.com/forlwow/labherd/internal/controller/session"
)

type sampler struct{}

func (sampler) Sample(_ context.Context, now time.Time) *agentv1.MetricsSample {
	s := &agentv1.MetricsSample{CollectedAt: timestamppb.New(now.Add(-30 * time.Second))}
	for _, id := range []string{"a", "b"} {
		s.Gpus = append(s.Gpus, &agentv1.GpuMetrics{Uuid: id, UtilizationRatio: proto.Float64(0), MemoryUsedBytes: proto.Uint64(1)})
	}
	return s
}

func TestGPU_Processes(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "snapshot", true: "failure"}[fail], func(t *testing.T) {
			t.Parallel()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			reg := registry.New(10 * time.Second)
			log := slog.New(slog.DiscardHandler)
			srv := grpc.NewServer()
			agentv1.RegisterAgentServiceServer(srv, session.NewServer(reg, log))
			go func() { _ = srv.Serve(l) }()
			defer srv.Stop()
			handler := api.NewHandler(reg, log)
			cfg := transport.Config{
				ControllerAddr: l.Addr().String(), NodeID: "node", InstanceID: "1", Sampler: sampler{}, Interval: 10 * time.Millisecond,
				GPUs: []*agentv1.GpuInfo{{Uuid: "b", MemoryTotalBytes: 100}, {Uuid: "a", MemoryTotalBytes: 100}},
				Processes: func(context.Context, []*agentv1.GpuInfo) ([]*agentv1.GpuProcess, error) {
					if fail {
						return nil, errors.New("driver error")
					}
					return []*agentv1.GpuProcess{{GpuUuid: "a", Pid: 7, User: "root", LoginUser: "alice", Command: "python", StartedAt: timestamppb.Now(), GpuMemoryUsedBytes: proto.Uint64(1), SmUtilizationRatio: proto.Float64(0.03), Container: &agentv1.Container{Id: "abcdef0011223344"}}}, nil
				},
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- transport.Run(ctx, cfg, log) }()
			for {
				select {
				case err := <-done:
					t.Fatalf("premature exit: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/nodes/node", nil))
				if w.Code == 404 {
					continue
				}
				var n struct {
					SampledAt           *time.Time `json:"sampled_at"`
					ProcessesReceivedAt *time.Time `json:"processes_received_at"`
					ProcessesStatus     string     `json:"processes_status"`
					SampleStatus        string     `json:"sample_status"`
					FreshnessSource     string     `json:"freshness_source"`
					GPUs                []struct {
						Load      string
						Processes []map[string]any
					}
				}
				if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
					t.Fatal(err)
				}
				if n.SampledAt == nil || n.ProcessesReceivedAt == nil || len(n.GPUs) != 2 {
					continue
				}
				if n.SampleStatus != "fresh" || n.FreshnessSource != "session" {
					t.Fatalf("missing session timing: %s", w.Body)
				}
				b, a := n.GPUs[0], n.GPUs[1]
				if fail {
					if a.Processes != nil || a.Load != "unknown" || n.ProcessesStatus != "failed" {
						t.Fatalf("query failure: %s", w.Body)
					}
				} else {
					if a.Processes == nil {
						continue
					}
					if n.ProcessesStatus != "fresh" || b.Load != "free" || b.Processes == nil || len(b.Processes) != 0 || a.Load != "low" || len(a.Processes) != 1 {
						t.Fatalf("gpu mapping: %s", w.Body)
					}
					p := a.Processes[0]
					if p["pid"] != float64(7) || p["login_user"] != "alice" || p["user"] != "root" || p["container_id"] != "abcdef001122" || p["started_at"] == nil || p["command"] != "python" || p["memory_used_bytes"] != float64(1) || p["sm_utilization_ratio"] != 0.03 {
						t.Fatalf("process: %v", p)
					}
				}
				break
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
