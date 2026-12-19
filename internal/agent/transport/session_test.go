package transport

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// fakeController 是测试用的 Controller：回复 HelloAck，确认每个批次，
// 并把收到的 Hello 与批次交给测试。
// agent 不能导入 controller 的实现，所以这里单独写一个。
type fakeController struct {
	agentv1.UnimplementedAgentServiceServer

	hellos  chan *agentv1.Hello
	batches chan *agentv1.MetricsBatch
	// ended 收到会话结束时 Recv 返回的错误：Agent 正常结束时为 io.EOF。
	ended chan error
	// closeAfter > 0 时，收到这么多个批次后主动结束会话。
	closeAfter int
	// rejectNext 模拟 Controller 收到批次后因磁盘写满拒收并关闭流。
	rejectNext atomic.Bool
	withRefs   bool
}

func (f *fakeController) OpenSession(stream agentv1.AgentService_OpenSessionServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	f.hellos <- first.GetHello()

	var ref string
	if f.withRefs {
		ref = "hello"
	}
	err = stream.Send(&agentv1.OpenSessionResponse{
		SampleRef: ref,
		Payload: &agentv1.OpenSessionResponse_HelloAck{HelloAck: &agentv1.HelloAck{
			ServerTime: timestamppb.Now(),
		}},
	})
	if err != nil {
		return err
	}

	for received := 0; ; {
		req, err := stream.Recv()
		if err != nil {
			f.ended <- err
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		batch := req.GetMetrics()
		if batch == nil {
			continue
		}
		f.batches <- batch
		if f.rejectNext.Swap(false) {
			return status.Error(codes.ResourceExhausted, "storage full")
		}
		if f.withRefs {
			ref = "metrics"
		}
		err = stream.Send(&agentv1.OpenSessionResponse{
			SampleRef: ref,
			Payload: &agentv1.OpenSessionResponse_MetricsAck{MetricsAck: &agentv1.MetricsAck{
				AckedSeq: batch.GetSeq(),
			}},
		})
		if err != nil {
			return err
		}
		received++
		if f.closeAfter > 0 && received >= f.closeAfter {
			return nil
		}
	}
}

// startFake 在本机随机端口启动 fakeController，返回其地址。
func startFake(t *testing.T, f *fakeController) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

func newFake(closeAfter int) *fakeController {
	return &fakeController{
		hellos:     make(chan *agentv1.Hello, 1),
		batches:    make(chan *agentv1.MetricsBatch, 100),
		ended:      make(chan error, 1),
		closeAfter: closeAfter,
	}
}

// fakeSampler 返回只含采样时刻与固定负载的采样。
type fakeSampler struct{}

func (fakeSampler) Sample(_ context.Context, now time.Time) *agentv1.MetricsSample {
	return &agentv1.MetricsSample{
		CollectedAt: timestamppb.New(now),
		Host:        &agentv1.HostMetrics{Load1: 1.5},
	}
}

func testConfig(addr string) Config {
	return Config{
		ControllerAddr: addr,
		NodeID:         "node-1",
		InstanceID:     "instance-1",
		Hostname:       "host-1",
		AgentVersion:   "test",
		Host:           &agentv1.HostInfo{CpuModel: "Test CPU"},
		GPUs:           []*agentv1.GpuInfo{{Uuid: "GPU-test"}},
		Sampler:        fakeSampler{},
		Interval:       10 * time.Millisecond,
	}
}

// runAsync 在后台运行 Run，返回接收其结果的通道。
func runAsync(ctx context.Context, cfg Config) <-chan error {
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, slog.New(slog.DiscardHandler)) }()
	return done
}

func waitResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return in time")
		return nil
	}
}

func TestRun_SendsHelloThenSequentialBatches(t *testing.T) {
	t.Parallel()
	fake := newFake(0)
	addr := startFake(t, fake)

	ctx, cancel := context.WithCancel(t.Context())
	done := runAsync(ctx, testConfig(addr))

	hello := <-fake.hellos
	if hello.GetNodeId() != "node-1" || hello.GetInstanceId() != "instance-1" ||
		hello.GetHost().GetCpuModel() != "Test CPU" ||
		len(hello.GetGpus()) != 1 || hello.GetGpus()[0].GetUuid() != "GPU-test" {
		t.Errorf("hello = %v, want node-1/instance-1 with host and gpu info", hello)
	}
	for want := uint64(1); want <= 3; want++ {
		batch := <-fake.batches
		if got := batch.GetSeq(); got != want {
			t.Fatalf("seq = %d, want %d", got, want)
		}
		samples := batch.GetSamples()
		if len(samples) != 1 || samples[0].CollectionMs == nil || samples[0].GetHost().GetLoad1() != 1.5 || samples[0].GetSampleRef() != "" {
			t.Fatalf("samples = %v, want one sample from the sampler", samples)
		}
	}

	cancel()
	if err := waitResult(t, done); err != nil {
		t.Errorf("Run after cancel = %v, want nil", err)
	}
}

func TestRun_ReferencesSessionAcks(t *testing.T) {
	t.Parallel()
	f := newFake(0)
	f.withRefs = true
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := runAsync(ctx, testConfig(startFake(t, f)))
	select {
	case h := <-f.hellos:
		if !h.GetSupportsSampleRef() {
			t.Fatal("missing sample ref support")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for {
		select {
		case b := <-f.batches:
			ref := b.GetSamples()[0].GetSampleRef()
			if b.GetSeq() == 1 && ref != "hello" {
				t.Fatalf("first ref = %q", ref)
			}
			if ref == "metrics" {
				cancel()
				if err := waitResult(t, done); err != nil {
					t.Fatal(err)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("metrics ack never echoed")
		}
	}
}

func TestRun_ReturnsErrSessionClosedWhenControllerEnds(t *testing.T) {
	t.Parallel()
	addr := startFake(t, newFake(1))

	err := waitResult(t, runAsync(t.Context(), testConfig(addr)))
	if !errors.Is(err, ErrSessionClosed) {
		t.Errorf("err = %v, want ErrSessionClosed", err)
	}
}

func TestRunWithRetry_StorageRecovers(t *testing.T) {
	t.Parallel()
	f := newFake(0)
	f.rejectNext.Store(true)
	cfg := testConfig(startFake(t, f))
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- RunWithRetry(ctx, cfg, slog.New(slog.DiscardHandler)) }()
	var lastSeq uint64
	for range 2 {
		select {
		case hello := <-f.hellos:
			if hello.GetInstanceId() != cfg.InstanceID {
				t.Fatalf("instance changed: %v", hello)
			}
		case err := <-done:
			t.Fatalf("agent stopped before registration: %v", err)
		}
		select {
		case batch := <-f.batches:
			if batch.GetSeq() <= lastSeq {
				t.Fatalf("seq %d after %d", batch.GetSeq(), lastSeq)
			}
			lastSeq = batch.GetSeq()
		case err := <-done:
			t.Fatalf("agent stopped before sending: %v", err)
		}
	}
	cancel()
	if err := waitResult(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestRun_ReturnsUnavailableWithoutController(t *testing.T) {
	t.Parallel()

	// 取得一个空闲端口后立即关闭，保证上面没有服务。
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := lis.Addr().String()
	_ = lis.Close()

	err = waitResult(t, runAsync(t.Context(), testConfig(addr)))
	// status.Code 能识别经过 %w 包装的 gRPC 错误。
	if code := status.Code(err); code != codes.Unavailable {
		t.Errorf("err = %v, want Unavailable", err)
	}
}

func TestRun_CancelClosesSessionGracefully(t *testing.T) {
	t.Parallel()
	fake := newFake(0)
	addr := startFake(t, fake)

	ctx, cancel := context.WithCancel(t.Context())
	done := runAsync(ctx, testConfig(addr))
	<-fake.batches

	cancel()
	if err := waitResult(t, done); err != nil {
		t.Errorf("Run after cancel = %v, want nil", err)
	}
	// Controller 应看到正常结束（EOF），而不是连接被取消。
	select {
	case err := <-fake.ended:
		if !errors.Is(err, io.EOF) {
			t.Errorf("controller saw %v, want io.EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("controller did not see the session end")
	}
}

func TestWatchProcesses_FailureAndEmpty(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		cfg := testConfig("unused")
		var ack atomic.Pointer[agentv1.OpenSessionResponse]
		ack.Store(&agentv1.OpenSessionResponse{SampleRef: "before"})
		cfg.Processes = func(context.Context, []*agentv1.GpuInfo) ([]*agentv1.GpuProcess, error) {
			ack.Store(&agentv1.OpenSessionResponse{SampleRef: "during"})
			if fail {
				return nil, errors.New("failed")
			}
			return nil, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		snapshots := watchProcesses(ctx, cfg, slog.New(slog.DiscardHandler), &ack)
		select {
		case s := <-snapshots:
			cancel()
			if s.GetUnavailable() != fail || s.GetCollectedAt() == nil || len(s.GetProcesses()) != 0 || s.GetSeq() != 1 || s.GetSampleRef() != "before" {
				t.Fatalf("snapshot: %v", s)
			}
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatal("no initial process snapshot")
		}
	}
}
