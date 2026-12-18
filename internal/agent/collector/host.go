package collector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	agentv1 "github.com/forlwow/labherd/gen/labherd/agent/v1"
)

// diskSpace 是一个挂载点的容量，单位为字节。
type diskSpace struct {
	totalBytes     uint64
	availableBytes uint64
}

// statfsFunc 查询挂载点的容量。测试中替换为假实现。
type statfsFunc func(path string) (diskSpace, error)

// Host 采集主机级指标：CPU、负载、内存、运行时间、磁盘和网络。
//
// CPU 利用率是两次 Collect 之间的平均值，所以 Host 会保存上一次的读数，
// 不能被多个协程同时使用。
type Host struct {
	root     fs.FS // 文件系统根目录，文件路径形如 "proc/stat"
	statfs   statfsFunc
	prev     cpuTimes
	ioState  deviceState
	now      func() time.Time
	excluded []string // 不上报的挂载点前缀
}

// NewHost 返回读取本机 /proc 的 Host。excludedMounts 下的挂载点不上报。
// 创建时先读一次 CPU 时间，第一次 Collect 得到的是创建以来的平均利用率。
func NewHost(excludedMounts []string) (*Host, error) {
	return newHost(os.DirFS("/"), statfs, excludedMounts)
}

func newHost(root fs.FS, statfs statfsFunc, excluded []string) (*Host, error) {
	h := &Host{now: time.Now, root: root, statfs: statfs, excluded: excluded}
	t, err := h.readCPUTimes()
	if err != nil {
		return nil, err
	}
	h.prev = t
	return h, nil
}

// Collect 填入 sample.Host。某一项读取失败时，其余项照常填入，最后返回合并的错误。
func (h *Host) Collect(_ context.Context, sample *agentv1.MetricsSample) error {
	m := &agentv1.HostMetrics{}
	var errs []error

	if cur, err := h.readCPUTimes(); err != nil {
		errs = append(errs, err)
	} else {
		m.CpuUtilizationRatio = cpuUtilization(h.prev, cur)
		if cur.hasWait && h.prev.hasWait && cur.total > h.prev.total && cur.wait >= h.prev.wait {
			ratio := min(1.0, float64(cur.wait-h.prev.wait)/float64(cur.total-h.prev.total))
			m.IoWaitRatio = &ratio
		}
		h.prev = cur
	}

	if loads, err := readWith(h.root, "proc/loadavg", parseLoads); err != nil {
		errs = append(errs, err)
	} else {
		m.Load1, m.Load5, m.Load15 = *loads[0], loads[1], loads[2]
	}

	if mem, err := readWith(h.root, "proc/meminfo", parseMeminfo); err != nil {
		errs = append(errs, err)
	} else {
		m.MemoryAvailableBytes = mem.availableBytes
		m.SwapTotalBytes = mem.swapTotal
		if mem.swapTotal != nil && mem.swapFree != nil && *mem.swapTotal >= *mem.swapFree {
			used := *mem.swapTotal - *mem.swapFree
			m.SwapUsedBytes = &used
		}
	}

	if data, err := fs.ReadFile(h.root, "proc/uptime"); err == nil {
		seconds, _, ok := strings.Cut(string(data), ".")
		if value, err := strconv.ParseUint(seconds, 10, 64); ok && err == nil {
			m.UptimeSeconds = &value
		}
	}
	disks, mounts, err := h.collectDisks()
	if err != nil {
		errs = append(errs, err)
	}
	m.Disks = disks
	h.ioState = collectDevices(h.root, h.now(), h.ioState, m, mounts)

	sample.Host = m
	return errors.Join(errs...)
}

func (h *Host) readCPUTimes() (cpuTimes, error) {
	return readWith(h.root, "proc/stat", parseCPUTimes)
}

// collectDisks 查询每个本地磁盘挂载点的容量。单个挂载点失败时跳过它，继续其余的。
func (h *Host) collectDisks() ([]*agentv1.DiskUsage, map[string]string, error) {
	mounts, err := readWith(h.root, "proc/mounts", parseMounts)
	if err != nil {
		return nil, nil, err
	}
	devices := make(map[string]string)
	var disks []*agentv1.DiskUsage
	var errs []error
	for _, m := range localDisks(mounts, h.excluded) {
		space, err := h.statfs(m.point)
		if err != nil {
			errs = append(errs, fmt.Errorf("statfs %s: %w", m.point, err))
			continue
		}
		if dev, ok := strings.CutPrefix(m.device, "/dev/"); ok && fs.ValidPath(dev) && !strings.Contains(dev, "/") {
			devices[m.point] = dev
		}
		disks = append(disks, &agentv1.DiskUsage{
			MountPoint:     m.point,
			TotalBytes:     space.totalBytes,
			AvailableBytes: space.availableBytes,
		})
	}
	return disks, devices, errors.Join(errs...)
}

// statfs 是 statfsFunc 的真实实现。
// 块数以 f_frsize 为单位；旧内核没有该字段时为 0，退回 f_bsize。
func statfs(path string) (diskSpace, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return diskSpace{}, err
	}
	size := st.Frsize
	if size <= 0 {
		size = st.Bsize
	}
	if size <= 0 {
		return diskSpace{}, fmt.Errorf("invalid block size %d", size)
	}
	bs := uint64(size)
	return diskSpace{
		totalBytes:     st.Blocks * bs,
		availableBytes: st.Bavail * bs,
	}, nil
}

// readWith 打开 root 下的 name，并用 parse 解析其内容。
func readWith[T any](root fs.FS, name string, parse func(io.Reader) (T, error)) (T, error) {
	f, err := root.Open(name)
	if err != nil {
		var zero T
		return zero, err
	}
	defer func() { _ = f.Close() }()

	v, err := parse(f)
	if err != nil {
		return v, fmt.Errorf("parse %s: %w", name, err)
	}
	return v, nil
}
