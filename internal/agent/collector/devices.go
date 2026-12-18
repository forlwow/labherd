package collector

import (
	"io/fs"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// 独立使用本地单调时钟，定时器积压或系统校时不会扭曲速率。
type deviceState struct {
	at       time.Time
	networks map[string][2]uint64
	blocks   map[string]diskCounters
}

type diskCounters struct {
	reads, readSectors, readMs, writes, writeSectors, writeMs, busyMs uint64
}

func collectDevices(root fs.FS, now time.Time, prev deviceState, m *agentv1.HostMetrics, mounts map[string]string) deviceState {
	next := deviceState{now, make(map[string][2]uint64), make(map[string]diskCounters)}
	elapsed := now.Sub(prev.at).Seconds()
	data, _ := fs.ReadFile(root, "proc/net/dev")
	for line := range strings.SplitSeq(string(data), "\n") {
		name, row, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || !fs.ValidPath(name) || strings.Contains(name, "/") || skipNetwork(name) {
			continue
		}
		fields := strings.Fields(row)
		if len(fields) < 16 {
			continue
		}
		rx, e1 := strconv.ParseUint(fields[0], 10, 64)
		tx, e2 := strconv.ParseUint(fields[8], 10, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		n := &agentv1.NetworkMetrics{Device: name, ReceiveBytesTotal: rx, TransmitBytesTotal: tx}
		if v, err := strconv.ParseUint(sysValue(root, "sys/class/net/"+name+"/speed"), 10, 32); err == nil && v > 0 && v < 1<<31 {
			n.SpeedMbps = &v
		}
		if old, ok := prev.networks[name]; ok && elapsed > 0 && rx >= old[0] && tx >= old[1] {
			n.ReceiveBytesPerSecond = new(float64(rx-old[0]) / elapsed)
			n.TransmitBytesPerSecond = new(float64(tx-old[1]) / elapsed)
		}
		next.networks[name] = [2]uint64{rx, tx}
		m.Networks = append(m.Networks, n)
	}

	// /sys/block 只列出整盘。只选择有底层设备的条目，避免重复统计 dm、md、loop 或分区。
	devices, _ := fs.ReadDir(root, "sys/block")
	for _, device := range devices {
		name := device.Name()
		base := "sys/block/" + name + "/"
		if _, err := fs.Stat(root, base+"device"); err != nil {
			continue
		}
		cur, ok := parseBlock(sysValue(root, base+"stat"))
		if !ok {
			continue
		}
		b := &agentv1.BlockMetrics{Device: name}
		rotational := sysValue(root, base+"queue/rotational")
		switch {
		case strings.HasPrefix(name, "nvme"):
			b.Kind = "NVMe"
		case rotational == "1":
			b.Kind = "HDD"
		case rotational == "0":
			b.Kind = "SSD"
		}
		for _, disk := range m.Disks {
			source := mounts[disk.GetMountPoint()]
			if source == "" {
				continue
			}
			_, err := fs.Stat(root, base+source+"/partition")
			if source == name || err == nil {
				b.MountPoints = append(b.MountPoints, disk.GetMountPoint())
			}
		}
		if old, ok := prev.blocks[name]; ok && elapsed > 0 {
			cur.fillRates(old, elapsed, b)
		}
		next.blocks[name] = cur
		m.BlockDevices = append(m.BlockDevices, b)
	}
	return next
}

func skipNetwork(name string) bool {
	return name == "lo" || name == "loopback0" || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "docker") ||
		strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "virbr") || strings.HasPrefix(name, "cni")
}

func sysValue(root fs.FS, path string) string {
	data, err := fs.ReadFile(root, path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func parseBlock(row string) (diskCounters, bool) {
	fields := strings.Fields(row)
	var c diskCounters
	if len(fields) < 11 {
		return c, false
	}
	for i, dst := range []*uint64{&c.reads, nil, &c.readSectors, &c.readMs, &c.writes, nil, &c.writeSectors, &c.writeMs, nil, &c.busyMs} {
		if dst == nil {
			continue
		}
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			return c, false
		}
		*dst = v
	}
	return c, true
}

func (c diskCounters) fillRates(p diskCounters, seconds float64, b *agentv1.BlockMetrics) {
	if c.reads < p.reads || c.writes < p.writes || c.readSectors < p.readSectors || c.writeSectors < p.writeSectors || c.readMs < p.readMs || c.writeMs < p.writeMs || c.busyMs < p.busyMs {
		return
	}
	// Linux 块统计以 512 字节为一个扇区，与硬件逻辑块大小无关。
	b.ReadBytesPerSecond = new(float64(c.readSectors-p.readSectors) * 512 / seconds)
	b.WriteBytesPerSecond = new(float64(c.writeSectors-p.writeSectors) * 512 / seconds)
	b.BusyRatio = new(min(1.0, float64(c.busyMs-p.busyMs)/1000/seconds))
	if count := (c.reads - p.reads) + (c.writes - p.writes); count > 0 {
		b.AwaitMs = new(float64((c.readMs-p.readMs)+(c.writeMs-p.writeMs)) / float64(count))
	}
}
