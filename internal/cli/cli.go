// Package cli 提供个人资源查询，监控接口只用于读取快照。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/forlwow/labherd/internal/common/version"
)

const help = `labherd nodes   [--node NAME] [--free] [--model 4090] [--min-vram 20G]
通用参数放在子命令之后。--config 指定个人配置，--controller 指定 HTTP 地址，--json 输出 JSON。
nodes 只读取监控。用子命令 --help 查看选项。
`

type options struct {
	node, model, image, storage, purpose string
	free, write, json                    bool
	minVRAM                              uint64
}

// Run 执行一次命令。
func Run(ctx context.Context, args []string, out, stderr io.Writer) error {
	return run(ctx, args, out, stderr, policies{authorizer: personalPolicy{}})
}

func run(ctx context.Context, args []string, out, stderr io.Writer, policy policies) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, help)
		return err
	}
	cmd := args[0]
	switch cmd {
	case "-version", "--version", "version":
		_, err := fmt.Fprintln(out, "labherd", version.Version)
		return err
	case "nodes":
	default:
		return fmt.Errorf("unknown command %q (see labherd --help)", cmd)
	}
	fs := flag.NewFlagSet("labherd "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", os.Getenv("LABHERD_CONFIG"), "个人配置路径，默认 ~/.config/labherd/config.yaml")
	addr := fs.String("controller", os.Getenv("LABHERD_CONTROLLER_URL"), "Controller HTTP 地址")
	o := options{}
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	fs.StringVar(&o.node, "node", "", "配置中的别名或节点 ID")
	if cmd == "nodes" {
		fs.BoolVar(&o.free, "free", false, "只显示空闲卡")
		fs.StringVar(&o.model, "model", "", "型号包含的文字")
		fs.Func("min-vram", "最少剩余显存，如 20G", sizeFlag(&o.minVRAM))

	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	cfg, err := readConfig(*path)
	if err != nil {
		return err
	}
	if *addr != "" {
		cfg.Controller = *addr
	}
	if err := policy.authorize(cfg.identity(), listNodes, resource{}); err != nil {
		return err
	}
	nodes, err := fetchNodes(ctx, cfg)
	if err != nil {
		return err
	}
	return list(out, nodes, o)
}

func sizeFlag(dst *uint64) func(string) error {
	return func(s string) error {
		n, err := parseSize(s)
		*dst = n
		return err
	}
}
