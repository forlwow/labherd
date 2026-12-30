# 在训练中查看输出并取回检查点

RUN_ID 是实验编号。先查 `labherd runs --json`，确认是本人的已提交实验，访问文件需要 runner.results=true。

## 先只读查看

```bash
labherd files RUN_ID --json
labherd tail RUN_ID metrics.csv -n 5 --json
labherd stat RUN_ID checkpoints/best.pt --json
```

使用实际存在的相对路径，默认相对 output/，--logs 切换到 logs/。files 每页一行 JSON，文本每块一行，reset=true 时丢弃旧文件的拼接上下文。只看曲线数据可用 cat、head 或 tail，无需取回。检查点是二进制文件，等训练程序完成写入或原子改名后再取。

## 预览并核实范围

```bash
labherd pull RUN_ID checkpoints/best.pt --json
```

记录返回的 id 为 TASK_ID，核对 run_id、request.action=pull、request.area、request.path、result.destination、result.files、result.bytes 和 result.conflicts。--all 会扩大到整个区域。冲突时默认停止，只有用户授权替换才用 --overwrite 重新预览，再确认新任务。单个追加写的 .log 或 .jsonl 只取预览时的前缀。

## 确认和验收

仅在 state=ready、范围与目的地无误且用户同意后提交。确认用任务编号，查询用实验编号。

```bash
labherd pull --confirm TASK_ID --json
labherd results RUN_ID --json
```

在 tasks[] 中按 id 匹配 TASK_ID。queued 或 running 时继续查原任务。done 才报告取回完成，给出开发机上的实际路径。默认在源码目录的 .labherd/results/RUN_ID/ 下，目标机原件保留。失败看 error 和实际落盘文件，再重新预览。训练结果与取回状态分别报告。
