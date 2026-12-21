# 系统架构

Agent 通过 gRPC 主动上报。Controller 在内存中维护最新状态，匿名网页和 CLI 查询同一份监控。监控路径独立于可选的 PostgreSQL 和个人 Runner。

登录后的网页和 CLI 通过工作区 API 共享项目、资源、目标偏好和准备记录。Controller 在 PostgreSQL 校验归属并记录任务。开发机的个人 Runner 主动领取同一账号的请求，按本机授权复核源码、目标节点和磁盘。实际文件由开发机直接传给目标机。Controller 只接收有限的清单摘要与结果，既不转发文件也不执行训练命令。

参见 [个人工作区](components/workspace.md)、[个人 CLI](components/cli.md)、[Runner 设计](adr/0012-personal-runner.md)。
