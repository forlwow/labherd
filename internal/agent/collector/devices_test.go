package collector

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

func TestHost_DeviceRates(t *testing.T) {
	t.Parallel()
	root := fakeRoot()
	write := func(path, data string) { root[path] = &fstest.MapFile{Data: []byte(data)} }
	write("proc/mounts", "/dev/sda1 / ext4 rw 0 0\n/dev/sda2 /data2 ext4 rw 0 0\n/dev/mapper/vg-lv /other ext4 rw 0 0\n")
	write("proc/uptime", "86401.54 20000.00")
	write("proc/meminfo", "MemTotal: 100 kB\nMemAvailable: 42 kB\nSwapTotal: 20 kB\nSwapFree: 13 kB\n")
	write("sys/class/net/eth0/speed", "1000\n")
	write("sys/block/sda/device/model", "model")
	write("sys/block/sda/queue/rotational", "1")
	write("sys/block/sda/sda1/partition", "1")
	write("sys/block/sda/sda2/partition", "2")
	const initial = "1 0 2 10 2 0 3 30 1 100 40"
	write("sys/block/dm-0/stat", initial)
	write("sys/block/sda/stat", initial)
	const row = ": 1000 0 0 0 0 0 0 0 100 0 0 0 0 0 0 0\n"
	write("proc/net/dev", "lo"+row+"loopback0"+row+"veth0"+row+"docker0"+row+"eth0"+row+"bad: x\n")
	h, err := newHost(root, fakeStatfs, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100, 0)
	h.now = func() time.Time { return now }
	sample := func() *agentv1.HostMetrics {
		t.Helper()
		now = now.Add(2 * time.Second)
		m := new(agentv1.MetricsSample)
		if err := h.Collect(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		return m.Host
	}
	m := sample()
	if len(m.Networks) != 1 || len(m.BlockDevices) != 1 || m.Networks[0].ReceiveBytesPerSecond != nil || m.BlockDevices[0].BusyRatio != nil {
		t.Fatalf("first: %v", m)
	}
	if m.GetUptimeSeconds() != 86401 || m.GetSwapUsedBytes() != 7168 || m.GetSwapTotalBytes() != 20480 || m.GetLoad5() != 0.4 || m.GetLoad15() != 0.3 {
		t.Fatal(m)
	}
	write("proc/stat", "cpu 150 0 125 205 20 0 0 0\n")
	write("proc/net/dev", "eth0: 1800 0 0 0 0 0 0 0 300 0 0 0 0 0 0 0\n")
	write("sys/block/sda/stat", "2 0 6 16 4 0 11 39 0 1100 60")
	m = sample()
	n, b := m.Networks[0], m.BlockDevices[0]
	if m.GetIoWaitRatio() != 0.2 || n.GetReceiveBytesPerSecond() != 400 || n.GetTransmitBytesPerSecond() != 100 || n.GetSpeedMbps() != 1000 {
		t.Fatal(m)
	}
	if b.GetKind() != "HDD" || strings.Join(b.MountPoints, ",") != "/,/data2" || b.GetReadBytesPerSecond() != 1024 || b.GetWriteBytesPerSecond() != 2048 || b.GetBusyRatio() != 0.5 || b.GetAwaitMs() != 5 {
		t.Fatal(b)
	}
	m = sample()
	if m.BlockDevices[0].AwaitMs != nil || m.BlockDevices[0].BusyRatio == nil || m.GetIoWaitRatio() != 0 || m.IoWaitRatio != nil || m.Networks[0].GetReceiveBytesPerSecond() != 0 || m.Networks[0].ReceiveBytesPerSecond == nil {
		t.Fatal(m)
	}
	write("proc/net/dev", "eth0"+row)
	write("sys/class/net/eth0/speed", "-1")
	write("proc/stat", "cpu 160 0 135 215 10 0 0 0\n")
	write("sys/block/sda/stat", initial)
	m = sample()
	if m.Networks[0].ReceiveBytesPerSecond != nil || m.Networks[0].SpeedMbps != nil || m.BlockDevices[0].ReadBytesPerSecond != nil || m.IoWaitRatio != nil {
		t.Fatal(m)
	}
	delete(root, "proc/net/dev")
	write("sys/block/sda/stat", "broken")
	m = sample()
	if len(m.BlockDevices)+len(m.Networks) != 0 || m.MemoryAvailableBytes != 42*1024 {
		t.Fatal(m)
	}
	write("proc/net/dev", "eth0"+row)
	if sample().Networks[0].ReceiveBytesPerSecond != nil {
		t.Fatal("reappearing interface reused an old sample")
	}
}
