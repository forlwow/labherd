# labherd

LabHerd：实验室服务器资源监控与调度系统。

## 功能

网页默认免登录查看节点、GPU 和各盘余量。启用[个人工作区](docs/components/workspace.md)后，可登录管理自己的项目。[个人 CLI](docs/components/cli.md) 还可以用个人账号核对目标机的执行条件。

## 架构

## 快速开始

本地试运行：

```bash
make release                      # 构建带前端页面的程序
./bin/labherd-controller          # 网页：http://localhost:8080
./bin/labherd-agent               # 默认连接 localhost:9090
./bin/labherd nodes               # 在另一个终端查看节点与 GPU
```

部署到实验室服务器（Controller 用 Docker Compose，Agent 用 Ansible 批量安装）见 [部署手册](docs/operations/deploy.md)。

## 文档

见 [docs/](docs/README.md)。
