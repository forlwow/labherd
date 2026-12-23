# 系统架构

Agent 通过 gRPC 主动上报。Controller 在内存中维护最新状态，匿名网页和 CLI 查询同一份监控。监控路径独立于可选的 PostgreSQL 和个人 Runner。

登录后的网页和 CLI 通过工作区 API 共享项目、资源、目标偏好、准备记录和实验。Controller 在 PostgreSQL 校验归属并记录任务。开发机的个人 Runner 主动领取同一账号的请求，按本机授权复核源码、目标节点和磁盘。代码从开发机直接同步到目标。环境和数据等文件由个人 Runner 在授权位置间流式转发。跨机连接使用个人 SSH。Controller 保存个人实验的命令、版本、目标和状态，文件传输及训练执行均由个人 Runner 发起。

工作区将资源登记与实际位置分开保存。盘点和存储变更复用个人任务队列。登记通过 ID 关联项目，清理单个副本不会删除项目引用。详见[存储设计](adr/0013-personal-storage.md)。

单卡实验通过独立轮询交给明确授权执行的 Runner。确认后，Controller 在 PostgreSQL 中保护指定 GPU 和所用副本。Runner 经个人 SSH 启动目标机上的独立 Docker 容器，日志与结果留在所选磁盘。连接中断后，按实验编号和容器身份核实，避免重复启动。详见[单卡实验设计](adr/0014-personal-experiments.md)。

参见 [个人工作区](components/workspace.md)、[个人 CLI](components/cli.md)、[Runner 设计](adr/0012-personal-runner.md)。
