// Package cli 提供个人资源查询与执行条件诊断，监控接口只用于读取快照。
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/forlwow/labherd/internal/common/version"
)

const help = `labherd nodes   [--node NAME] [--free] [--model 4090] [--min-vram 20G]
labherd doctor  (--node NAME | --all) [--storage PATH] [--purpose output] [--need 50G] [--write-test] [--gpu-test IMAGE] [--gpu N]

通用参数放在子命令之后。--config 指定个人配置，--controller 指定 HTTP 地址，--json 输出 JSON。
nodes 只读取监控。doctor 默认只读，仅访问个人配置中的目标。用子命令 --help 查看选项。
`

type options struct {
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
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, help)
		return err
	}
	cmd := args[0]
	switch cmd {
	case "-version", "--version", "version":
		_, err := fmt.Fprintln(out, "labherd", version.Version)
		return err
	case "nodes", "doctor":
	default:
		return fmt.Errorf("unknown command %q (see labherd --help)", cmd)
	}
	fs := flag.NewFlagSet("labherd "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", os.Getenv("LABHERD_CONFIG"), "个人配置路径，默认 ~/.config/labherd/config.yaml")
	addr := fs.String("controller", os.Getenv("LABHERD_CONTROLLER_URL"), "Controller HTTP 地址")
	o := options{gpu: -1}
	fs.BoolVar(&o.json, "json", false, "输出 JSON")
	fs.StringVar(&o.node, "node", "", "配置中的别名或节点 ID")
	if cmd == "nodes" {
		fs.BoolVar(&o.free, "free", false, "只显示空闲卡")
		fs.StringVar(&o.model, "model", "", "型号包含的文字")
		fs.Func("min-vram", "最少剩余显存，如 20G", sizeFlag(&o.minVRAM))
	} else {
		fs.BoolVar(&o.all, "all", false, "检查个人配置中的全部节点")
		fs.StringVar(&o.storage, "storage", "", "仅核验所选节点配置中的一个工作目录，配合 --node 使用")
		fs.StringVar(&o.purpose, "purpose", "", "筛选目录用途 code、dataset、environment、cache 或 output")
		fs.Func("need", "扣除预留后单个目录至少需要的空间，如 50G", sizeFlag(&o.need))
		fs.BoolVar(&o.write, "write-test", false, "在合格目录实测临时写入、同步、改名和清理")
		fs.StringVar(&o.image, "gpu-test", "", "用目标机已有的可信镜像逐卡验证 GPU UUID")
		fs.IntVar(&o.gpu, "gpu", -1, "只验证指定宿主机 GPU 序号")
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
	if cmd == "doctor" {
		return doctor(ctx, out, cfg, o, nodes, err, policy)
	}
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
