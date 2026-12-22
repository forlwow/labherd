# 系统架构

Agent 通过 gRPC 主动上报。Controller 在内存中维护最新状态，匿名网页和 CLI 查询同一份监控。监控路径独立于可选的 PostgreSQL 和个人 Runner。

登录后的网页和 CLI 通过工作区 API 共享项目、资源、目标偏好和准备记录。Controller 在 PostgreSQL 校验归属并记录任务。开发机的个人 Runner 主动领取同一账号的请求，按本机授权复核源码、目标节点和磁盘。代码从开发机直接同步到目标。环境和数据等文件由个人 Runner 在授权位置间流式转发。跨机连接使用个人 SSH。Controller 只接收有限的清单摘要与结果，既不转发文件也不执行训练命令。

工作区将资源登记与实际位置分开保存。盘点和存储变更复用个人任务队列。登记通过 ID 关联项目，清理单个副本不会删除项目引用。详见[存储设计](adr/0013-personal-storage.md)。

参见 [个人工作区](components/workspace.md)、[个人 CLI](components/cli.md)、[Runner 设计](adr/0012-personal-runner.md)。
