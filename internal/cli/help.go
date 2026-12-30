package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

const overview = `LabHerd · 个人 CLI

用法  labherd <命令> [选项]

  init          登录、配置 SSH 免密、检查磁盘并按需启动个人 Runner
  nodes         查看节点、GPU 和磁盘余量，只访问 Controller
  doctor        用个人 SSH 或本机配置检查执行条件，默认只读
  login/logout  登录或退出个人工作区，密码从终端或标准输入读取
  projects      查看、创建、编辑、归档或恢复网页项目
  envs/datasets 管理复用的环境和数据集
  runner        在开发机启动个人 Runner，添加 --execute 才能运行实验
  target        保存项目默认节点、磁盘和 GPU
  prepare       检查、预览或确认同步代码，不启动训练
  storage       盘点原件和副本，查看关联项目，手动复制、移动或清理副本
  jobs          查看个人 Runner 和最近准备记录
  transfers     跟踪文件传输，暂停、恢复或取消副本任务
  run           预览、确认并启动一次单卡实验
  runs          查看个人实验，--history 可筛选已确认记录
  annotate      修改实验名称和备注
  rerun         用原参数和目标重新预览当前项目
  logs          查看合并输出或标准输出、错误，-f 跟随
  files/stat    浏览输出目录和文件信息
  cat/head/tail 只读查看实验文件，tail -f 跟随
  pull          预览取回文件，确认后写到开发机
  clean         预览清理已结束实验的临时文件和退出容器
  results       查询取回及清理任务
  notifications 查看站内通知或标记已读
  status        按实验编号查看状态和输出路径
  cancel        请求取消本人的实验，保留文件
  help [命令]   查看用法和示例，也可用 <命令> --help
  help-agent [命令] [--json]   AI Agent 指南，可按命令查询参数、字段和状态
  help-agent guide             查看跨机训练、故障恢复和结果取回教程
  help-agent template          输出可合入项目 AGENTS.md 的通用片段
  --version     显示 CLI 版本

快速开始
  labherd nodes --free
  labherd init --controller URL          先在网页登记服务器账号，再在终端核对
  labherd nodes --model 4090 --min-vram 20G --json
  labherd doctor --node NAME --purpose output --need 50G
  labherd help doctor

单卡实验
  labherd runs                           查看 Runner 和最近的实验
  labherd run PROJECT --dry-run          按项目默认目标和命令预览
  labherd help run                       查看选卡、传参、确认和取消示例
  labherd logs ID -f                     运行中查看输出，Ctrl+C 退出查看
  labherd files ID                       查看本次实验的输出目录
  labherd tail ID metrics.csv -n 5       查看指标文件末尾
  labherd pull ID checkpoints/best.pth  先预览，再按任务编号确认

将 NAME 换成个人配置中的别名或节点 ID，PROJECT 换成项目名或 ID。
选项放在命令之后。个人工作区需先登录。
`

const runSteps = `
在开发机保持一个前台 Runner，另开终端操作。已有执行授权时无需再启动。
  labherd runner --execute --source /work/demo
  labherd runs --json

核对预览中的命令、目标卡、磁盘、输入和复制量。用完整实验编号替换 ID。
  labherd run --confirm ID --json        按原预览准备文件并提交训练
  labherd status ID --json               查看状态和目标机上的输出路径
  labherd cancel ID                      撤销预览或请求停止，随后再查状态

--hold 默认关闭。启用后仅在确认后的准备阶段尝试临时占用显存，验证前释放。
训练程序应将结果写入 LABHERD_OUTPUT。目标机的 output/ 保存结果，logs/ 保存日志。
`

func isHelp(s string) bool { return s == "-h" || s == "--help" || s == "-help" }

func showHelp(out io.Writer, args []string) error {
	switch len(args) {
	case 0, 1:
		_, err := io.WriteString(out, overview)
		return err
	case 2:
		if slices.Contains(workspaceCommands, args[1]) {
			return printCommandHelp(out, args[1])
		}
		switch args[1] {
		case "nodes", "doctor":
			return printCommandHelp(out, args[1])
		case "help-agent", "agent":
			return showAgentHelp(out, nil)
		case "version", "--version":
			_, err := io.WriteString(out, "labherd --version    显示 CLI 版本\n")
			return err
		case "help", "--help", "-h":
			_, err := io.WriteString(out, overview)
			return err
		}
	}
	return errors.New("use labherd help [command]")
}

type flagHelp struct {
	Name        string `json:"name"`
	Value       string `json:"value,omitempty"`
	Description string `json:"description"`
	Effect      string `json:"effect,omitempty"`
}

type commandHelp struct {
	Usage       string            `json:"usage"`
	Description string            `json:"description"`
	Flags       []flagHelp        `json:"flags"`
	Example     []string          `json:"example_argv"`
	Output      string            `json:"output"`
	JSONMode    string            `json:"json_mode"`
	Fields      map[string]string `json:"fields,omitempty"`
	States      map[string]string `json:"states,omitempty"`
}

// Use the parser's own option names and descriptions, without runtime defaults.
func describe(cmd string) commandHelp {
	var c commandHelp
	switch cmd {
	case "nodes":
		c.Usage = "labherd nodes [选项]"
		c.Description = "只读监控，无需 SSH。--free 只保留 load=free 的 GPU，空结果也可成功。"
		c.Example = []string{"labherd", "nodes", "--free", "--min-vram", "20G", "--json"}
		c.Output = "nodes[] 含 node_id、可选 alias、gpus[] 和 host.disks[]。GPU 看 index、uuid、load、memory_free_bytes、load_duration_ms。"
	case "doctor":
		c.Usage = "labherd doctor (--node NAME | --all) [选项]"
		c.Description = "仅检查个人配置中登记的目标，默认通过 SSH 或本机运行只读探测。环境检查与 GPU 空闲状态分别判定。"
		c.Example = []string{"labherd", "doctor", "--node", "NAME", "--purpose", "output", "--need", "50G", "--json"}
		c.Output = "reports[] 看 result.status (pass/fail/unknown)、result.message、free_gpus、可选 recommended_path 和 probe.storage[] (status/code/usable_bytes/shortfall_bytes)。"
	}
	var flags *flag.FlagSet
	if slices.Contains(workspaceCommands, cmd) {
		c = privateDescription(cmd)
		flags = privateFlags(cmd, &privateOptions{})
	} else {
		flags = commandFlags(cmd, &options{})
	}
	flags.VisitAll(func(f *flag.Flag) {
		value, _ := flag.UnquoteUsage(f)
		description := strings.Replace(f.Usage, " `"+value+"`", "", 1)
		option := flagHelp{Name: "--" + f.Name, Value: value, Description: description}
		switch f.Name {
		case "confirm":
			switch cmd {
			case "init":
				option.Effect = "write_config_and_probe"
			case "run":
				option.Effect = "launch_experiment"
			case "pull":
				option.Effect = "retrieve_results"
			case "clean":
				option.Effect = "clean_experiment"
			case "storage":
				option.Effect = "manage_replica"
			default:
				option.Effect = "delete_registration"
			}
		case "overwrite":
			option.Effect = "allow_replace_on_confirmation"
		case "read":
			option.Effect = "mark_read"
		case "execute":
			option.Effect = "authorize_execution"
		case "hold":
			option.Effect = "hold_gpu_memory"
		case "sync":
			option.Effect = "publish_snapshot"
		case "write-test":
			option.Effect = "temporary_write"
		case "gpu-test":
			option.Effect = "run_container"
		}
		c.Flags = append(c.Flags, option)
	})
	c.describeOutput(cmd)
	return c
}

func printCommandHelp(out io.Writer, cmd string) error {
	var b strings.Builder
	writeCommandHelp(&b, cmd, describe(cmd))
	_, err := io.WriteString(out, b.String())
	return err
}

func writeCommandHelp(b *strings.Builder, cmd string, c commandHelp) {
	fmt.Fprintf(b, "用法  %s\n%s\n\n选项\n", c.Usage, c.Description)
	for _, f := range c.Flags {
		fmt.Fprintf(b, "  %-21s %s\n", strings.TrimSpace(f.Name+" "+f.Value), f.Description)
	}
	fmt.Fprintf(b, "\n示例  %s\n返回  %s\n", strings.Join(c.Example, " "), c.Output)
	if cmd == "run" || cmd == "runner" {
		b.WriteString(runSteps)
	}
	if cmd == "doctor" {
		b.WriteString("将 NAME 换成目标别名或节点 ID。退出码 2 表示仍有条件未验证，默认只读检查常见此结果。\n")
	}
}

func privateDescription(cmd string) commandHelp {
	var c commandHelp
	c.Usage = "labherd " + cmd + " [选项]"
	c.Example = []string{"labherd", cmd}
	switch cmd {
	case "init":
		c.Description = "先在网页登记服务器账号。本人在终端运行 labherd init --controller URL，按需登录、确认节点与目录。先试已有免密，再按需安装专用公钥。服务器密码只在 OpenSSH 中输入。检查 GPU 身份、Docker、rsync 和磁盘权限，可选临时试写 4 KiB。检查摘要同步到账号设置。可选择启动前台 Runner，源码与实验执行另行授权，Ctrl+C 停止。再次运行可复查已绑定配置，不覆盖原文件。"
		c.Example = append(c.Example, "--dry-run", "--storage", "gpu-01=/data:/data/alice/labherd", "--json")
		c.Output = "非交互需先登录，默认只预览，不安装公钥或启动 Runner。核对 nodes、path、user_id 和 write_test 后，用相同选项将 --dry-run 换成 --confirm TOKEN。written 表示配置已创建，reports 是检查报告，synced 按节点标明网页同步结果。"
	case "login":
		c.Description = "登录与网页相同的个人工作区，请本人从终端输入密码。"
		c.Example = append(c.Example, "--user", "NAME")
		c.Output = "返回用户名和登录状态。"
	case "logout":
		c.Description = "撤销本次 CLI 会话及关联 Runner。"
		c.Output = "返回退出状态。"
	case "projects", "envs", "datasets":
		c.Usage = "labherd " + cmd + " [list | show NAME | create NAME | edit NAME | archive NAME | restore NAME] [选项]"
		c.Description = "list 和 show 只读，按名称或 ID 查询。create、edit、archive 和 restore 直接改动登记。"
		key := cmd
		if cmd != "projects" {
			c.Usage = strings.Replace(c.Usage, "restore NAME", "restore NAME | delete NAME", 1)
			if cmd == "envs" {
				key = "environments"
			}
		}
		c.Output = "列表包含 " + key + "[]。show 和保存返回单条记录，含 id、revision。"
		c.Example = append(c.Example, "--json")
		switch cmd {
		case "projects":
			c.Description += " 例如 labherd projects create demo --source /work/demo --env vision --dataset images"
		case "envs":
			c.Description += " delete NAME 预览解绑，核对后追加 --confirm TOKEN 删除登记。 例如 labherd envs create vision --description PyTorch"
		case "datasets":
			c.Description += " delete NAME 预览解绑，核对后追加 --confirm TOKEN 删除登记。 例如 labherd datasets create images --path /data/images"
		}
	case "run":
		c.Usage = "labherd run PROJECT [选项] [-- PROGRAM ARG...] 或 labherd run --confirm ID"
		c.Description = "默认使用项目命令。-- 后的完整命令仅对本次生效。首次提交用 --dry-run、--json 或非交互模式只生成预览。交互终端可输入 y 确认。--confirm ID 即使带 --json 也会提交训练。"
		c.Example = append(c.Example, "PROJECT", "--node", "NAME", "--disk", "/data/work", "--gpu", "0", "--dry-run", "--json", "--", "python", "train.py", "--lr", "0.0001")
		c.Output = "实验 id、state、work.target、plan.argv、plan.inputs、plan.transfer_bytes。ready 表示等待确认。"
	case "runs":
		c.Description = "列出本人的活动实验与最近记录。--history 排除未确认预览并支持项目、状态、时间、名称、节点和分页筛选。"
		c.Example = append(c.Example, "--json")
		c.Output = "runs[] 包含实验记录，runner.execution 表示已授权执行，runner.results 表示可操作实验文件，more 表示有下一页。"
	case "status", "cancel":
		c.Usage = "labherd " + cmd + " ID [选项]"
		c.Description = "查看一个实验的进度、执行状态和输出位置。"
		if cmd == "cancel" {
			c.Description = "请求停止本人指定的实验，保留已有输出。离线时等待 Runner 确认。"
		}
		c.Example = append(c.Example, "ID", "--json")
		c.Output = "查看 state、cancel_requested、progress、updated_at、last_output_at、diagnosis、output_path 和 exit_code。unknown 需重新核实，不能推断已停止。用 labherd status ID 复查，勿重复提交。"
	case "runner":
		c.Description = "开发机前台运行，--source 只授权指定源码。存储任务仅使用个人配置中的 origins 和 storage。仅显式添加 --execute 才允许执行实验、读取日志和处理已确认的取回与清理任务。"
		c.Example = append(c.Example, "--source", "/work/demo")
		c.Output = "状态写入 stderr，保持运行。Ctrl+C 结束 Runner，已启动的训练容器会继续运行。"
	case "storage":
		c.Usage = "labherd storage [list | scan | copy ID | move ID | clean ID] [选项]"
		c.Description = "scan 盘点。复制或移动用 --node NAME --disk PATH 选择目标。先预览，核对关联项目后在原命令上追加 --confirm TOKEN，保留 --cache 等选项。原件只读，源码通过 prepare 同步。"
		c.Output = "list 返回 assets[].projects 和 locations[]。预览返回 confirm。若有 existing_job_id，直接查看或恢复该任务。提交返回任务 id，用 transfers 跟踪复制或移动。"
		c.Example = append(c.Example, "list", "--json")
	case "transfers":
		c.Usage = "labherd transfers [list [--watch] | pause ID | resume ID | cancel ID] [选项]"
		c.Description = "查看代码同步和副本传输。副本暂停保留进度，恢复沿用原任务编号重新核实来源与已接收内容。取消仅清理该任务的未发布暂存。目标接管后不能暂停或取消。Ctrl+C 只停止查看。实验准备进度用 status ID。"
		c.Example = append(c.Example, "--json")
		c.Output = "列表返回 runner、jobs[]。操作返回单个任务。resumable 表示支持控制，control 非空表示等待确认。progress 包含 stage、bytes、total_bytes 和可选的 bytes_per_second、reused_bytes。"
	case "jobs":
		c.Description = "查询当前账号的 Runner、授权目标和最近 30 条准备记录。"
		c.Example = append(c.Example, "--json")
		c.Output = "runner 为 null 表示离线。jobs[] 包含 id、state、request。执行中可读取 progress 的阶段、字节和文件数，结束后查看 result。"
	case "target", "prepare":
		c.Usage = "labherd " + cmd + " PROJECT [选项]"
		c.Example = append(c.Example, "PROJECT", "--node", "NAME", "--disk", "auto", "--gpu", "0", "--json")
		c.Description = "保存默认目标。换节点清除原磁盘和 GPU 偏好，设备序号会转换为 UUID。"
		c.Output = "返回保存后的项目，含 target。"
		if cmd == "prepare" {
			c.Description = "默认预览代码。--check 只读诊断。labherd prepare PROJECT --sync PREVIEW_ID 确认并写入独立快照，沿用预览目标。"
			c.Output = "返回已排队的 id。用 jobs 跟踪状态，done 后查看 result 中的 changes、transfer_bytes 和 snapshot。"
		}
	default:
		return resultDescription(cmd)
	}
	return c
}

func resultDescription(cmd string) commandHelp {
	c := commandHelp{Usage: "labherd " + cmd + " ID [选项]", Example: []string{"labherd", cmd, "ID"}}
	switch cmd {
	case "logs":
		c.Description = "按采集顺序读取合并输出，默认最近 100 行。旧实验可分别用 --stdout 和 --stderr。-f 断线续读，Ctrl+C 只停止查看。"
		c.Example = append(c.Example, "-f")
	case "files", "stat":
		c.Usage = "labherd " + cmd + " ID [PATH] [--logs] [--json]"
		c.Description = "只读查看实验目录或文件信息。默认从 output/ 开始，--logs 可查检查日志和训练输出。"
		c.Output = "entries[] 或 entry 含 name、kind、size（字节）和 modified。files 自动翻页，每页一行 JSON。"
		c.Example = append(c.Example, "--json")
	case "cat", "head", "tail":
		c.Usage = "labherd " + cmd + " ID PATH [选项]"
		c.Description = "按相对路径分块查看输出文本，不写入开发机。--logs 切换到日志目录。"
		c.Example = append(c.Example, "metrics.csv")
		if cmd == "tail" || cmd == "head" {
			c.Description += " 默认 10 行。"
			c.Example = append(c.Example, "-n", "5")
			if cmd == "tail" {
				c.Description += " -f 跟随追加内容，文件替换或截断时提示并重新读取。"
			}
		}
	case "pull", "clean":
		c.Usage = "labherd " + cmd + " ID [选项] 或 labherd " + cmd + " --confirm TASK_ID"
		c.Description = "仅预览已结束实验的临时目录、工作副本与已退出容器清理。确认后保留日志、结果、快照和输入。"
		if cmd == "pull" {
			c.Usage = "labherd pull ID (PATH | --all) [选项] 或 labherd pull --confirm TASK_ID"
			c.Description = "预览把远端输出取回开发机的 .labherd/results/ID/，保留远端文件。--logs 切换到日志。冲突时加 --overwrite 重新预览。"
			c.Example = append(c.Example, "checkpoints/best.pth")
		}
		c.Example = append(c.Example, "--json")
		c.Output = "检查 state=ready、run_id、result.destination、result.bytes 和 result.files。"
		if cmd == "pull" {
			c.Output += "检查 result.conflicts，默认拒绝覆盖。"
		}
		c.Output += "核对后用 " + cmd + " --confirm TASK_ID 提交，使用 results RUN_ID 查看状态。"
	case "results":
		c.Usage = "labherd results [RUN_ID] [--json]"
		c.Description = "列出本人取回及清理任务。可用实验编号筛选，断线后先核对，失败时重新预览。"
		c.Example = append(c.Example, "--json")
		c.Output = "tasks[] 含 id、run_id、request、state、progress、result、error。取回任务和训练状态各自独立。"
	case "notifications":
		c.Usage = "labherd notifications [--read ID|all] [--json]"
		c.Example = []string{"labherd", cmd, "--json"}
		c.Description = "查看站内事件，未读优先，每次最多 50 条。--read 使用通知编号或 all 标为已读。"
		c.Output = "notifications[] 含 id、run_id、kind、message、read、created_at，unread 为未读总数。"
	case "annotate":
		c.Description = "编辑本人实验的名称和备注。只更改指定项，空值清除，保留原始参数。"
		c.Example = append(c.Example, "--name", "baseline", "--note", "第一轮")
		c.Output = "返回更新后的实验，含 name 和 note。"
	case "rerun":
		c.Usage = "labherd rerun ID [选项] [-- PROGRAM ARG...]"
		c.Description = "以原参数和原目标重新预览当前项目，可改目标和完整命令。生成新编号，默认不占位，不自动启动。"
		c.Example = append(c.Example, "--name", "lr-5e-5", "--json", "--", "python", "train.py", "--lr", "0.00005")
		c.Output = "核对新的代码和输入版本、plan.argv、设备与目录后，用 labherd run --confirm NEW_ID 确认。"
	}
	if cmd == "logs" || cmd == "cat" || cmd == "head" || cmd == "tail" {
		c.Output = "文本。--json 按块输出，每行一个对象，含 text、path、reset、next_offset 和 eof。末尾查询至多 256 KiB。"
	}
	return c
}
