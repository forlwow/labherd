# 在指定 GPU 上预览并运行一次训练

下面用已登记的 demo 项目举例。将 demo、train、GPU 序号、磁盘和训练参数换成实际值。只查资源时做到第一步即可。

## 1. 找到项目和授权目标

```bash
labherd projects show demo --json
labherd runs --json
labherd nodes --free --min-vram 20G --json
labherd doctor --node train --purpose output --need 50G --json
```

核对项目的 source_path、command 和 target。runner 必须在线，执行需要 runner.execution=true。用 runner.nodes[].node_id 对齐监控节点，从其 storage[] 选用途匹配的授权目录。不要把监控挂载点直接当成可写目录。只有 load=free 才算空闲，记住 UUID。doctor 的退出码 2 表示尚有条件未验证，查看 reports[].result 和逐盘 probe.storage，不自行加试写或容器测试。

## 2. 创建一份预览

沿用项目命令时省略分隔符及其后全部参数。改学习率时保留原命令的其他参数，传完整参数数组。以下命令会创建实验记录，不启动训练或占卡。

```bash
labherd run demo --node train --gpu 0 --disk /data/work --dry-run --json -- python train.py --lr 0.0001
```

在 -- 前可加 --environment-disk、--dataset-disk 或 --output-disk 分盘。默认输入落盘。runner.transfers=true 时，--cache tmpfs 暂存后落盘，--cache memory 可从已校验的内存输入启动并后台落盘。内存条件不足回退指定盘。--cache-disk 指算子编译缓存。--hold 默认关闭。

读取 id 作为 RUN_ID。若仍在 inspecting，用 status 查询。向用户展示 work.target 的节点、GPU UUID、storage 和 paths，plan.argv、plan.digest、plan.inputs 中的复制或复用、plan.transfer_bytes 总量、plan.output_path 和 hold。总量已含 plan.code_transfer_bytes。空间不足或参数变化时重新预览。

## 3. 等用户确认这一份预览

仅在 state=ready、计划匹配且用户确认后，复查 GPU，提交一次。确认时沿用原预览，无需再传项目和参数。

```bash
labherd run --confirm RUN_ID --json
labherd status RUN_ID --json
labherd logs RUN_ID -n 50 --json
```

训练脚本写入 LABHERD_OUTPUT。status --watch 或 logs -f 加 --json 时逐行解析，Ctrl+C 只停止查看。state=succeeded 且 exit_code=0 才表示训练成功。断线、失败或疑似显存溢出见 `labherd help-agent guide recover`。取回检查点见 `labherd help-agent guide pull`。
