# 个人工作区

监控默认免登录。个人工作区按需使用 PostgreSQL 保存资料。

## 本机开发

直接运行二进制时，给维护命令和服务进程提供同一个 `LABHERD_DATABASE_URL`，指向独立开发库，数据库角色须能在目标 schema 中建表。使用 `./bin/labherd-controller -workspace migrate` ，通过 `-workspace create-user -username researcher -role user` 从标准输入读取独立密码并创建账号，再正常启动 Controller。未提供连接串时只启用监控。设计依据见 [ADR 0011](../adr/0011-personal-workspace.md)。
