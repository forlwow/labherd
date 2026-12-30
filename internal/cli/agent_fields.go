package cli

// Fields are paths into the CLI response, not the Controller's wire format.
// List responses describe records under their array, e.g. runs[].state.
func (c *commandHelp) describeOutput(cmd string) {
	c.JSONMode = "object"
	switch cmd {
	case "init":
		c.Fields = map[string]string{
			"path":                             "将创建的个人配置",
			"user_id":                          "登录的工作区 ID",
			"nodes":                            "按节点列出的 SSH、账号和个人目录",
			"confirm":                          "只匹配本次配置的确认摘要",
			"written":                          "是否已写入配置",
			"reports[]":                        "保存后的 doctor 报告",
			"write_test":                       "是否请求临时试写 4 KiB",
			"synced":                           "按节点 ID 标记检查摘要是否已同步到网页",
			"reports[].probe.storage[].status": "pass 为试写通过，unknown 未实测，fail 见 code",
		}
	case "nodes":
		c.Fields = map[string]string{
			"nodes[].node_id":                      "监控节点 ID，alias 来自个人配置",
			"nodes[].gpus[].uuid":                  "GPU 身份，index 仅在本节点有效",
			"nodes[].gpus[].load":                  "仅 free 可以作为空闲候选，空数组表示没有匹配卡",
			"nodes[].gpus[].memory_free_bytes":     "剩余显存字节，null 表示未知",
			"nodes[].gpus[].load_duration_ms":      "当前负载状态持续毫秒数，可能未知",
			"nodes[].host.disks[].available_bytes": "挂载点监控余量，个人可写空间需另查 doctor",
		}
		c.States = map[string]string{
			"free":    "空闲",
			"low":     "低负载，仍有计算进程",
			"partial": "部分占用",
			"busy":    "满载",
			"unknown": "无法判断",
		}
	case "doctor":
		c.Fields = map[string]string{
			"reports[].result.status":                   "每个目标独立判断，详情见 result.message",
			"reports[].free_gpus":                       "空闲卡的节点内序号，允许为空",
			"reports[].probe.storage[].status":          "逐路径检查，探测失败可缺少 probe",
			"reports[].probe.storage[].usable_bytes":    "预留和预算之后的可用字节",
			"reports[].probe.storage[].shortfall_bytes": "相对 --need 的缺口字节",
		}
		c.States = map[string]string{
			"pass":    "通过",
			"unknown": "未完全验证",
			"fail":    "检查失败",
		}
	case "login", "logout":
		c.Fields = map[string]string{"message": "本人会话的操作结果"}
		if cmd == "login" {
			c.Fields["user"] = "登录的工作区用户名"
		}
	case "runner":
		c.JSONMode = "none"
	case "projects", "target":
		c.Fields = map[string]string{
			"id":          "项目编号，projects 列表中取 projects[] 的元素",
			"revision":    "登记版本，修改后旧预览可能失效",
			"source_path": "开发机源码目录，同一目录可有多个项目",
			"command":     "项目默认启动命令",
			"target":      "默认 node_id、gpu_uuid、storage 和分用途 paths",
		}
		if cmd == "projects" {
			c.Fields = prefixedFields("projects[].", c.Fields)
		}
	case "envs", "datasets":
		c.Fields = map[string]string{
			"projects[]": "show 或 delete 返回的关联项目，包含 archived=true 的项目",
			"confirm":    "删除登记的预览令牌，确认后解除所有项目关联",
			"deleted":    "登记删除结果，保留原件和副本",
		}
		if cmd == "envs" {
			c.Fields["environments[].id"] = "可复用的环境编号"
		} else {
			c.Fields["datasets[].id"] = "可复用的数据集编号"
		}
	case "storage":
		c.Fields = map[string]string{
			"assets[].projects[]":    "共享资源的关联项目",
			"locations[].id":         "操作用位置编号，区别于 asset_id 和 copy_id",
			"locations[].node_id":    "位置所属节点，同条记录含 mount、root 和 path",
			"locations[].unverified": "为真时先重新盘点，不据此判断原件已删除",
			"errors":                 "最近盘点的局部错误，结合 scanned_at 检查时效",
			"confirm":                "预览令牌，核对 from、node_id、root 和 projects 后按原参数确认",
			"existing_job_id":        "匹配的未完成任务，先查 transfers，勿创建重复任务",
			"id":                     "盘点或确认后返回任务编号，预览时仍为位置编号",
		}
	case "jobs", "transfers", "prepare":
		c.describeJobs(cmd)
	case "run", "rerun", "status", "cancel", "runs", "annotate":
		c.describeRuns(cmd)
	case "logs", "cat", "head", "tail":
		c.JSONMode = "jsonl"
		c.Fields = map[string]string{
			"path":        "区域内相对路径",
			"text":        "这一块文本，分块边界不保证换行",
			"next_offset": "下一字节位置",
			"reset":       "文件已更换或截短，重置拼接状态",
			"eof":         "本次读取到达边界，跟随模式仍可能有新输出",
		}
	case "files":
		c.JSONMode = "jsonl"
		c.Fields = map[string]string{
			"entries[]":      "本页条目，空目录可缺省",
			"entries[].size": "字节数",
			"cursor":         "非空表示还有下一页，CLI 自动翻页",
		}
	case "stat":
		c.Fields = map[string]string{
			"entry.kind":     "条目类型",
			"entry.size":     "字节数",
			"entry.modified": "修改时间",
		}
	case "pull", "clean", "results":
		c.describeResults(cmd)
	case "notifications":
		c.Fields = map[string]string{
			"unread":                 "未读总数",
			"notifications[].id":     "通知编号，--read 会改变已读状态",
			"notifications[].run_id": "关联实验编号",
		}
	}
}

func prefixedFields(prefix string, fields map[string]string) map[string]string {
	out := make(map[string]string, len(fields))
	for key, value := range fields {
		out[prefix+key] = value
	}
	return out
}

func (c *commandHelp) describeRuns(cmd string) {
	c.States = map[string]string{
		"inspecting": "检查项目和目标",
		"ready":      "预览待确认，未启动",
		"preparing":  "已确认，准备快照和输入",
		"waiting":    "等待指定 GPU",
		"building":   "检查环境或构建算子",
		"starting":   "启动中",
		"running":    "运行中",
		"unknown":    "执行状态待核实，不能重新提交",
		"succeeded":  "训练完成，核对退出码 0",
		"failed":     "预览、准备或训练失败，查 message 和日志",
		"canceled":   "已取消",
	}
	c.Fields = map[string]string{
		"id":                       "实验编号 RUN_ID，确认、查询和取消用同一编号",
		"state":                    "实验状态，允许跨过中间阶段",
		"confirmed":                "已确认的实验，预览未确认时可缺省",
		"cancel_requested":         "取消请求待核实",
		"work.target.node_id":      "目标节点",
		"work.target.gpu_uuid":     "确认的设备身份",
		"work.target.storage":      "代码盘授权目录，paths 按用途覆盖",
		"work.target.cache":        "输入缓存策略，缺省为 disk",
		"plan.argv":                "实际启动参数数组，预览完成后可用",
		"plan.inputs[].copy":       "true 复制，false 复用。from 为来源，root 为目标盘，dest 为挂载路径",
		"plan.transfer_bytes":      "预计总传输字节，已含 plan.code_transfer_bytes",
		"plan.output_path":         "预览的独立输出目录",
		"progress.stage":           "当前准备阶段，字节进度不代表训练步数",
		"last_output_at":           "最近输出时间",
		"diagnosis.kind":           "诊断提示，结合 summary、evidence 与最终状态",
		"exit_code":                "程序退出码，未启动或尚未退出时可能缺失",
		"finished_at":              "终态时间，缺少时继续核实",
		"plan.code_transfer_bytes": "总传输中的代码增量字节",
		"plan.shortfall_bytes":     "预览报告的磁盘或预算缺口字节",
		"hold":                     "确认后准备阶段是否尝试临时占用显存，缺省为 false",
		"output_path":              "目标机上的实际输出目录，未准备好时可能缺失",
	}
	if cmd == "runs" {
		c.Fields = prefixedFields("runs[].", c.Fields)
		c.Fields["runner"] = "个人 Runner 离线时为 null，未声明的能力按不可用处理"
		c.Fields["runner.execution"] = "是否授权执行实验"
		c.Fields["runner.results"] = "是否支持文件查看、取回和清理"
		c.Fields["runner.transfers"] = "是否支持传输控制和内存缓存"
		c.Fields["runner.nodes[].storage[]"] = "Runner 已授权的候选目录，按 path、mount 和 uses 匹配"
		c.Fields["more"] = "历史分页仍有后续记录"
	}
	if cmd == "status" {
		c.JSONMode = "jsonl_on_watch"
	}
}

func (c *commandHelp) describeJobs(cmd string) {
	c.States = map[string]string{
		"queued":  "已排队",
		"running": "执行中",
		"done":    "任务完成，核对 result",
		"failed":  "失败，检查 result.message",
	}
	c.Fields = map[string]string{
		"id":                   "准备或传输任务编号 JOB_ID",
		"state":                "任务状态",
		"request.action":       "区分预览、同步和存储操作",
		"result.message":       "结果摘要或错误",
		"progress.stage":       "当前阶段，结束时可缺失",
		"progress.bytes":       "本阶段已处理字节，不能据此判断已发布",
		"progress.total_bytes": "本阶段总字节，0 时不估算百分比",
	}
	if cmd == "prepare" {
		return
	}
	if cmd == "transfers" {
		c.JSONMode = "jsonl_on_watch"
	} else {
		c.Fields["confirmable"] = "仅 true 可确认对应的源码预览"
		c.Fields["result.transfer_bytes"] = "预计增量字节"
	}
	c.States["paused"], c.States["canceled"] = "暂停并保留已接收内容", "已取消，不撤销已发布副本"
	c.Fields["resumable"] = "是否支持控制，仍需检查状态、接管阶段和授权"
	c.Fields["control"] = "非空表示等待 Runner 回应，勿重复控制"
	c.Fields["cleanup"] = "取消清理待完成，不能恢复"
	c.Fields["attempt"] = "同一任务的尝试序号"
	c.Fields["progress.reused_bytes"] = "复用的字节数"
	c.Fields["progress.bytes_per_second"] = "本阶段速度，可能缺省"
	c.Fields = prefixedFields("jobs[].", c.Fields)
	c.Fields["runner.transfers"] = "个人 Runner 传输能力，离线时 runner 为 null"
}

func (c *commandHelp) describeResults(cmd string) {
	c.States = map[string]string{
		"queued":  "已排队",
		"running": "正在预览或执行",
		"ready":   "预览待确认，未执行",
		"done":    "本次取回或清理已完成",
		"failed":  "查看 error，核对已落盘部分后重新预览",
	}
	c.Fields = map[string]string{
		"id":             "结果任务编号 TASK_ID，用于 --confirm",
		"run_id":         "关联实验编号 RUN_ID，用于 results 筛选",
		"state":          "结果任务状态，独立于训练",
		"request.action": "pull 或 clean，确认必须匹配原操作",
		"result.files":   "文件数",
		"result.bytes":   "字节数",
		"error":          "失败原因",
	}
	c.Fields["result.destination"] = "取回时为开发机目标，清理时为目标机实验目录"
	if cmd != "clean" {
		c.Fields["request.path"] = "相对于 output/ 或 logs/ 的路径"
		c.Fields["result.conflicts"] = "目标冲突数，默认拒绝替换"
	}
	if cmd == "results" {
		c.Fields = prefixedFields("tasks[].", c.Fields)
	}
}
