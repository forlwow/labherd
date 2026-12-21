// Package cli 提供个人资源查询与执行条件诊断，监控接口只用于读取快照。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/forlwow/labherd/internal/common/version"
)

type options struct {
	configPath, controller               string
	node, model, image, storage, purpose string
	free, all, write, json               bool
	gpu                                  int
	minVRAM, need                        uint64
}

// Run 执行一次命令。doctor 会先输出所有目标的结果，再报告失败。
func Run(ctx context.Context, args []string, out, stderr io.Writer) error {
	return run(ctx, args, out, stderr, policies{authorizer: personalPolicy{}})
}

func run(ctx context.Context, args []string, out, stderr io.Writer, policy policies) error {
	if len(args) == 0 || args[0] == "help" || isHelp(args[0]) {
		return showHelp(out, args)
	}
	cmd := args[0]
	if slices.Contains(workspaceCommands, cmd) {
		return privateRun(ctx, cmd, args[1:], out, stderr)
	}
	switch cmd {
	case "-version", "--version", "version":
		_, err := fmt.Fprintln(out, "labherd", version.Version)
		return err
	case "help-agent":
		return showAgentHelp(out, args[1:])
	case "nodes", "doctor":
	default:
		return fmt.Errorf("unknown command %q (see labherd --help)", cmd)
	}
	var o options
	fs := commandFlags(cmd, &o)
	// Keep private environment values out of help and usage messages.
	o.configPath = os.Getenv("LABHERD_CONFIG")
	o.controller = os.Getenv("LABHERD_CONTROLLER_URL")
	// The caller reports parse errors. Do not print them twice or dump flag values.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp(out, cmd)
		}
		_, _ = fmt.Fprintf(stderr, "查看选项请运行 labherd help %s\n", cmd)
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if cmd == "doctor" {
		var invalid bool
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "purpose" && !validPurpose(o.purpose) {
				invalid = true
			}
			if f.Name == "gpu" && o.gpu < 0 || (f.Name == "storage" || f.Name == "gpu-test" || f.Name == "node") && f.Value.String() == "" {
				invalid = true
			}
		})
		if invalid || o.all == (o.node != "") || (o.all && o.storage != "") || (o.gpu >= 0 && o.image == "") ||
			strings.HasPrefix(o.image, "-") || strings.ContainsAny(o.image, " \t\r\n") {
			return errors.New("use doctor (--node NAME [--storage PATH] | --all), optionally --gpu-test IMAGE [--gpu N]")
		}
	}
	cfg, err := readConfig(o.configPath)
	if err != nil {
		return err
	}
	if o.controller != "" {
		cfg.Controller = o.controller
	}
	if err := policy.authorize(cfg.identity(), listNodes, resource{}); err != nil {
		return err
	}
	nodes, err := fetchNodes(ctx, cfg)
	if cmd == "doctor" {
		return doctor(ctx, out, cfg, o, nodes, err, policy)
	}
	if err != nil {
		return err
	}
	return list(out, nodes, o)
}

func commandFlags(cmd string, o *options) *flag.FlagSet {
	fs := flag.NewFlagSet("labherd "+cmd, flag.ContinueOnError)
	fs.StringVar(&o.configPath, "config", "", "个人配置 `PATH`，默认 ~/.config/labherd/config.yaml")
	fs.StringVar(&o.controller, "controller", "", "Controller 地址 `URL`，默认 http://127.0.0.1:8080")
	fs.BoolVar(&o.json, "json", false, "向标准输出写入 JSON")
	fs.StringVar(&o.node, "node", "", "节点别名或节点 ID `NAME`")
	if cmd == "nodes" {
		fs.BoolVar(&o.free, "free", false, "只显示空闲卡，排除低负载和状态未知的卡")
		fs.StringVar(&o.model, "model", "", "型号包含的文字 `TEXT`，例如 4090")
		fs.Func("min-vram", "最少剩余显存 `SIZE`，例如 20G", sizeFlag(&o.minVRAM))
	} else {
		fs.BoolVar(&o.all, "all", false, "检查个人配置中的全部节点，与 --node 二选一")
		fs.StringVar(&o.storage, "storage", "", "仅核验已登记的绝对路径 `PATH`，须配合 --node")
		fs.StringVar(&o.purpose, "purpose", "", "筛选目录用途 `USE`，可选 code、dataset、environment、cache 或 output")
		fs.Func("need", "扣除预留后单个目录至少需要的空间 `SIZE`，例如 50G", sizeFlag(&o.need))
		fs.BoolVar(&o.write, "write-test", false, "在合格目录临时写入 4 KiB，改名、读回并清理")
		fs.StringVar(&o.image, "gpu-test", "", "用目标机已有的可信镜像 `IMAGE`启动临时容器，逐卡验证 GPU UUID")
		fs.IntVar(&o.gpu, "gpu", -1, "只验证指定宿主机 GPU 序号 `N`，须配合 --gpu-test")
	}
	return fs
}

func sizeFlag(dst *uint64) func(string) error {
	return func(s string) error {
		n, err := parseSize(s)
		*dst = n
		return err
	}
}
