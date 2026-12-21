# 总体架构

## 架构图
## 组件职责

Agent 主动向 Controller 上报节点状态。Controller 从内存提供只读监控，网页与 HTTP API 使用同一入口。个人 CLI 从开发机直接查询监控，并按个人配置检查目标机。

可选的[个人工作区](../components/workspace.md)将账号、会话、项目及可复用的环境和数据集信息保存在 PostgreSQL。Controller 校验身份和资源归属。只读监控和 Agent 上报均不依赖数据库。网页登记项目不会向节点发送命令。见 [ADR 0011](../adr/0011-personal-workspace.md)。

## 通信方式
## 断网与恢复
## 风险
