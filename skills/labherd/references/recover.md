# 断线、磁盘写满或训练报错后如何核实

按操作选择下面一条路径。响应丢失时先查询，避免重复提交。没有编号时，按用户、项目、时间、来源和目标匹配最近记录。匹配不唯一时先让用户辨认。

## 实验与日志

```bash
labherd runs --json
labherd status RUN_ID --json
labherd logs RUN_ID --stderr -n 80 --json
```

用 runs[].id 查实验。--history 只含已确认实验，找预览时用默认列表。inspecting 正在检查，ready 等待确认，confirmed=true 表示已接受提交。waiting 在等指定卡。unknown 或 cancel_requested=true 时恢复原 Runner 连接和挂载后继续核实，不能据此判定已停止。需要取消且已获授权时才用 `labherd cancel RUN_ID --json`，再查 status。

检查 message、diagnosis、last_output_at、finished_at 和 exit_code。日志出现 CUDA OOM 可能已被训练程序捕获。程序未启动时可能没有退出码，可用 `labherd files RUN_ID --logs --json` 查准备日志。已确认实验要重跑时，先用 `labherd rerun RUN_ID --json` 预览当前源码和原始参数，重新核对并确认新编号。

## 副本与代码同步

```bash
labherd jobs --json
labherd transfers --json
labherd storage list --json
```

手动复制或移动用 jobs[].id 作为 JOB_ID。storage 预览已有 existing_job_id 时查该任务。核对 request.action、来源、目标、result.message 和 progress.stage。若 control 非空，等 Runner 响应。received、verify、memory、persist、publish、clean、scan 阶段的运行中任务已经由目标接管，等待核实。字节收齐后仍要检查发布结果。

只有暂停或失败的 copy / move 在 resumable=true、cleanup 未置位、没有待处理控制且 runner.transfers=true 时才考虑恢复。先排除网络、容量、配额或挂载故障。来源和目标仍匹配且用户授权恢复后，沿用同一编号执行一次。

```bash
labherd transfers resume JOB_ID --json
labherd transfers --json
```

检查 attempt、progress.reused_bytes 和最终 state。cleanup=true 时只可经授权再次 cancel 重试清理，保留已发布文件。移动结果不确定时先核对 storage list，必要时经授权用 storage scan 重新盘点，勿手删暂存或原件。

代码同步用 jobs 查预览和快照，不能用 transfers resume。实验准备看 status，取回失败用 `labherd results RUN_ID --json` 查原任务。确认已失败后核对已落盘文件，再按原范围重新预览。
