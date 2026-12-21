package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
)

type node struct {
	ID        string `json:"node_id"`
	Alias     string `json:"alias,omitempty"`
	Status    string `json:"status"`
	Sample    string `json:"sample_status"`
	Processes string `json:"processes_status"`
	Host      struct {
		Disks []disk `json:"disks"`
	} `json:"host"`
	GPUs []gpu `json:"gpus"`
}

type disk struct {
	Mount     string `json:"mount_point"`
	Available uint64 `json:"available_bytes"`
}

type gpu struct {
	Index    int      `json:"index"`
	UUID     string   `json:"uuid"`
	Model    string   `json:"model"`
	Load     string   `json:"load"`
	Total    uint64   `json:"memory_total_bytes"`
	Used     *uint64  `json:"memory_used_bytes"`
	Free     *uint64  `json:"memory_free_bytes"`
	Util     *float64 `json:"utilization_ratio"`
	Duration *int64   `json:"load_duration_ms"`
}

func fetchNodes(ctx context.Context, cfg config) ([]node, error) {
	u, err := url.Parse(cfg.Controller)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid controller URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.JoinPath("api/v1/nodes").String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query controller: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("controller returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Nodes []node `json:"nodes"`
	}
	const limit = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > limit || json.Unmarshal(body, &result) != nil || result.Nodes == nil {
		return nil, errors.New("invalid or oversized controller response")
	}
	seen := map[string]bool{}
	for i := range result.Nodes {
		n := &result.Nodes[i]
		if n.ID == "" || seen[n.ID] {
			return nil, errors.New("missing or duplicate controller node id")
		}
		seen[n.ID] = true
		n.Alias = ""
		for alias, t := range cfg.Nodes {
			if n.ID == t.ID {
				n.Alias = alias
			}
		}
		n.normalize()
	}
	slices.SortFunc(result.Nodes, func(a, b node) int { return strings.Compare(a.name(), b.name()) })
	return result.Nodes, nil
}

func (n *node) normalize() {
	live := n.Status == "online" && n.Sample == "fresh"
	if !live {
		n.Host.Disks = nil
	}
	for i := range n.GPUs {
		g := &n.GPUs[i]
		g.Free = nil
		if !live || g.Used == nil || g.Total == 0 || *g.Used > g.Total || g.Util == nil || *g.Util < 0 || *g.Util > 1 {
			g.Load, g.Used, g.Util = "unknown", nil, nil
		} else {
			g.Free = new(g.Total - *g.Used)
		}
		if n.Processes != "fresh" || g.UUID == "" || !slices.Contains([]string{"free", "low", "busy", "partial"}, g.Load) {
			g.Load = "unknown"
		}
		if g.Load == "unknown" || (g.Duration != nil && *g.Duration < 0) {
			g.Duration = nil
		}
	}
}

func (n node) name() string {
	if n.Alias != "" {
		return n.Alias
	}
	return n.ID
}

func list(w io.Writer, nodes []node, o options) error {
	out := make([]node, 0, len(nodes))
	found := false
	for _, n := range nodes {
		if o.node != "" && n.ID != o.node && n.Alias != o.node {
			continue
		}
		found = true
		n.GPUs = slices.DeleteFunc(slices.Clone(n.GPUs), func(g gpu) bool {
			return (o.free && g.Load != "free") || !strings.Contains(strings.ToLower(g.Model), strings.ToLower(o.model)) ||
				(o.minVRAM > 0 && (g.Load == "unknown" || g.Free == nil || *g.Free < o.minVRAM))
		})
		if len(n.GPUs) > 0 || (!o.free && o.model == "" && o.minVRAM == 0) {
			out = append(out, n)
		}
	}
	if !found && o.node != "" {
		return fmt.Errorf("node %q not found", o.node)
	}
	if o.json {
		return json.NewEncoder(w).Encode(map[string][]node{"nodes": out})
	}
	if len(out) == 0 {
		_, err := fmt.Fprintln(w, "没有匹配的节点或 GPU")
		return err
	}
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(t, "NODE\tSTATUS\tGPU\tMODEL\tVRAM FREE\tUTIL\tIDLE\tLOAD"); err != nil {
		return err
	}
	for _, n := range out {
		if len(n.GPUs) == 0 {
			if _, err := fmt.Fprintf(t, "%s\t%s\t-\t-\t-\t-\t-\t无 GPU\n", safe(n.name()), safe(n.Status)); err != nil {
				return err
			}
		}
		for _, g := range n.GPUs {
			free, util, idle := "-", "-", "-"
			if g.Free != nil {
				free = capacity(*g.Free)
			}
			if g.Util != nil {
				util = fmt.Sprintf("%.0f%%", *g.Util*100)
			}
			if g.Load == "free" && g.Duration != nil {
				sec := *g.Duration / 1000
				idle = fmt.Sprintf("%dh%02dm%02ds", sec/3600, sec/60%60, sec%60)
			}
			model := strings.TrimPrefix(g.Model, "NVIDIA GeForce ")
			if _, err := fmt.Fprintf(t, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", safe(n.name()), safe(n.Status), g.Index, safe(model), free, util, idle, loadLabel[g.Load]); err != nil {
				return err
			}
		}
	}
	if err := t.Flush(); err != nil {
		return err
	}
	var disks strings.Builder
	disks.WriteString("\n挂载点剩余空间（监控值，尚未核验个人权限）\n")
	for _, n := range out {
		parts := []string{}
		for _, d := range n.Host.Disks {
			parts = append(parts, safe(d.Mount)+" "+capacity(d.Available))
		}
		if len(parts) == 0 {
			parts = append(parts, "-")
		}
		fmt.Fprintf(&disks, "%s  %s\n", safe(n.name()), strings.Join(parts, "  |  "))
	}
	_, err := io.WriteString(w, disks.String())
	return err
}

var loadLabel = map[string]string{"free": "空闲", "low": "低负载（有计算进程）", "partial": "部分占用", "busy": "满载", "unknown": "未知"}

func capacity(bytes uint64) string {
	if bytes >= 1<<40 {
		return fmt.Sprintf("%.2f TiB", float64(bytes)/(1<<40))
	}
	if bytes < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
	}
	return fmt.Sprintf("%.1f GiB", float64(bytes)/(1<<30))
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '�'
		}
		return r
	}, s)
}
