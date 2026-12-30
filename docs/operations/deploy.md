# 部署手册

## 1. 总览

| 组件 | 部署位置 | 方式 | 来源 |
|---|---|---|---|
| Controller（含网页） | 一台所有 GPU 服务器都能访问的机器 | Docker Compose | `ghcr.io/forlwow/labherd-controller:<版本>` |
| PostgreSQL（个人工作区可选） | Controller 同机 | Docker Compose | `postgres:17-alpine` |
| Agent | 每台 GPU 服务器 | systemd，由 Ansible 批量安装 | GitHub Releases 中的 `labherd-agent-linux-amd64` |
| 个人 CLI（可选） | 发起检查的开发机 | 个人账号直接运行 | GitHub Releases 中的 `labherd-linux-amd64`，见 [CLI 手册](../components/cli.md) |

Agent 不放进容器：它要读取宿主机的 `/proc`、磁盘挂载和 `nvidia-smi`，容器化反而需要大量特权配置。选型理由见 [ADR 0006](../adr/0006-release-and-deploy.md)。

端口：

| 端口 | 方向 | 用途 |
|---|---|---|
| 9090/tcp | Agent → Controller | gRPC 双向流 |
| 8080/tcp | 浏览器 → Controller | 网页与 HTTP 接口 |

> 监控默认免登录。网页通过 HTTP 传输，只向可信内网开放。启用工作区后，网页密码、会话和项目内容在传输中仍未加密。请使用独立密码。

## 2. 发版

版本号规则见 [开发约定](../../convention.md) 7.11。在 main 的最新提交上打 tag：

```bash
git switch main && git pull
git tag v0.1.0
git push origin v0.1.0
```

`release` 工作流会自动：

1. 构建静态链接的 CLI、Agent 与 Controller（前端已嵌入），核对版本号与 tag 一致；
2. 创建 GitHub Release，上传二进制和 `sha256sums.txt`；
3. 推送镜像 `ghcr.io/forlwow/labherd-controller:v0.1.0`，正式版本同时更新 `latest`（带 `-` 的预发布版本如 `v0.2.0-rc.1` 不更新）。

在 Actions 页面确认 `release` 运行成功即可。

> **首次发版后**：ghcr 新建的镜像包默认是私有的。到 GitHub 个人主页 → Packages → `labherd-controller` → Package settings，把可见性改为 Public，否则服务器拉取镜像需要登录。

## 3. 部署 Controller

前提：机器上已安装 Docker（含 compose 插件）。

```bash
# 以下是只运行镜像的最小部署。使用第 5 节脚本时请保留完整仓库，改在 deploy/compose 下操作。
mkdir -p ~/labherd/web && cd ~/labherd
cp <仓库>/deploy/compose/compose.yaml .
cp <仓库>/deploy/compose/.env.example .env
vim .env                 # 把 LABHERD_VERSION 改为要部署的版本
docker compose up -d
docker compose logs -f   # 看到 listening 日志即启动成功
```

浏览器打开 `http://<Controller IP>:8080`。

Controller 使用宿主机网络，以便看到 Agent 的真实源 IP。防火墙只需向 Agent 放行 9090，向可信终端放行 8080。

需要网页登录和项目管理时，使用完整仓库，按[个人工作区手册](../components/workspace.md)配置数据库、迁移和建号。数据库只映射本机回环端口。保持默认监控模式无需数据库。

**拉不到镜像时**（校园网访问 ghcr 慢或中断）：在能访问的机器上中转。

```bash
docker pull ghcr.io/forlwow/labherd-controller:v0.1.0
docker save ghcr.io/forlwow/labherd-controller:v0.1.0 | gzip > controller.tar.gz
# 拷到 Controller 机器后
docker load < controller.tar.gz
docker compose up -d
```

## 4. 部署 Agent

在任意一台能 SSH 到所有 GPU 服务器的机器（如开发机）上运行 Ansible。发布包只在这台机器上下载一次，服务器本身不需要访问 GitHub。

前提：

- 控制机：`pipx install ansible-core`（或 `pip install --user ansible-core`）；
- GPU 服务器：可以 SSH 登录、有 sudo 权限、使用 systemd；不需要安装任何其他东西。

```bash
cd deploy/ansible
cp inventory.example.ini inventory.ini
vim inventory.ini        # 填写服务器 IP、SSH 账号和 Controller 地址
ansible gpu_nodes -m ping                                   # 先确认都能连上
ansible-playbook agent.yml -e labherd_version=v0.1.0 -K     # -K 询问 sudo 密码，免密 sudo 可省略
```

Playbook 做的事情：创建系统用户 `labherd`，安装 `/usr/local/bin/labherd-agent`，生成 `/etc/labherd/agent.env`，安装并启动 `labherd-agent.service`。重复运行是安全的，只有内容变化时才会重启 Agent。

### 变量

| 变量 | 必填 | 说明 |
|---|---|---|
| `labherd_version` | 是* | 要部署的 Release 版本，如 `v0.1.0` |
| `labherd_controller_addr` | 是 | Controller 的 gRPC 地址，如 `10.0.0.10:9090` |
| `labherd_agent_args` | 否 | 其余命令行参数，如 `-advertise-ip=10.0.0.11 -log-level=debug`，可按主机覆盖 |
| `labherd_agent_binary` | 否 | 本地二进制的绝对路径；设置后不下载 Release，用于测试未发布的构建或控制机无法访问 GitHub 的情况 |
| `labherd_release_base` | 否 | 发布包下载地址前缀，默认 `https://github.com/forlwow/labherd/releases/download`；可改为内网镜像，目录结构需相同（`<前缀>/<版本>/<文件名>`） |

\* 设置了 `labherd_agent_binary` 时可以不填。

### 控制机访问 GitHub 慢或不通

下载超时 120 秒，最多尝试 3 次。仍然失败时，任选一种：

```bash
# 1. 走代理
https_proxy=http://<代理地址>:<端口> ansible-playbook agent.yml -e labherd_version=v0.1.0 -K

# 2. 在能访问 GitHub 的机器上下载并传到控制机，校验后用本地文件部署
gh release download v0.1.0 -R forlwow/labherd -p labherd-agent-linux-amd64 -p sha256sums.txt -D /tmp/labherd
scp /tmp/labherd/* <控制机>:~/labherd-release/
# 在控制机上
cd ~/labherd-release && sha256sum -c --ignore-missing sha256sums.txt
ansible-playbook agent.yml -e labherd_agent_binary=$HOME/labherd-release/labherd-agent-linux-amd64 -K
```

### 只部署部分服务器

```bash
ansible-playbook agent.yml -e labherd_version=v0.1.0 --limit 10.0.0.11   # 单台
ansible-playbook agent.yml -e labherd_version=v0.1.0 --check --diff      # 只预览改动
```

### 测试未发布的构建

```bash
CGO_ENABLED=0 make release
ansible-playbook agent.yml -e labherd_agent_binary=$PWD/../../bin/labherd-agent --limit 10.0.0.11
```

### 手动安装单台（无 Ansible）

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin labherd
sudo install -m 0755 labherd-agent-linux-amd64 /usr/local/bin/labherd-agent
sudo install -d /etc/labherd
sudo install -m 0644 deploy/systemd/agent.env.example /etc/labherd/agent.env
sudo vim /etc/labherd/agent.env       # 填写 LABHERD_CONTROLLER_ADDR
sudo install -m 0644 deploy/systemd/labherd-agent.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now labherd-agent
```

## 5. 升级

仓库根目录的 [update.sh](../../update.sh) 按组件更新。先确认变更范围。兼容当前 API 的页面修复只更新网页，后端变更更新 Controller，采集逻辑变更再更新 Agent。网页更新不重启服务，Controller 升级会短暂中断监控。Agent 遇到服务暂不可用或资源耗尽会在进程内退避重连，旧版 Agent（至 rc.6）由 systemd 重新拉起。

### 首次启用和 Controller 升级

部署机需要 Linux、Bash、Python 3.8+、Docker Compose v2 或更高版本，以及已有的运行中 Controller。使用完整仓库，保留 `deploy/compose/.env`，其中 `LABHERD_VERSION` 填正在运行的具体版本，不使用 `latest`。以下版本号为示例，目标镜像须已发布。

```bash
cd ~/labherd
git pull --ff-only
./update.sh controller v0.1.0-rc.5
```

首次从旧版迁移需升级到支持外部网页的镜像并使用新版 Compose 文件。脚本先拉取目标镜像，备份配置到 `deploy/compose/.update-backup`，原子替换版本号，只重建 Controller。脚本核对容器镜像、节点 API 响应、HTML 和入口资源，启动或检查失败时自动恢复原配置和本地旧镜像。检查通过后还需等 Agent 重新上线，按第 6 节确认节点数。重复指定运行版本只做检查。

启用工作区后，升级前请先按[工作区手册](../components/workspace.md#备份和升级)备份和迁移。监控与网页通过检查后，脚本单独验证工作区。仅工作区检查失败时返回非零退出码并保留正常的监控服务，排除故障后可运行 `./update.sh workspace-check` 复查。

手动回退时将目标换成旧版本。原镜像仍在本机或按第 3 节离线导入后，可直接运行 `./update.sh controller v0.1.0-rc.4 --local`。不要在升级期间清理旧镜像。没有完整仓库时仍可手工编辑 `.env` 并执行 `docker compose pull controller && docker compose up -d controller`。

### 只更新网页

开发机需要 Bash、Python 3.8+、SSH、Make 和 [前端构建环境](../components/web.md)。首次安装依赖运行 `make web-install`。在开发机仓库根目录执行，默认远端仓库位于 SSH 用户家目录下的 `labherd`，可用第三个参数指定绝对路径。

```bash
./update.sh web user@server
# WSL 使用 Windows 端密钥时
LABHERD_SSH=ssh.exe ./update.sh web user@server /srv/labherd
```

脚本构建当前工作区（含未提交的前端改动），只发送 `web/dist`。部署机无需 Node.js。开发机和部署机请同步使用新版脚本。涉及新 API 时请先升级 Controller。

构建会生成两份清单。`vite-assets.json` 记录 Vite 应输出的脚本、样式和依赖，`labherd-assets.json` 记录产物的 SHA-256，包括按需加载的项目页和图标。打包前、解压后和切回上一版前都要核对清单。切换目录后，通过 HTTP 逐项比对内容和来源，发现来自其他版本的替代资源也会回滚。早期没有清单的内嵌页和回退目标仍按入口检查。成功后刷新浏览器。

```bash
# 以下命令在部署机仓库根目录运行
./update.sh web-rollback  # 切回上一次网页，首次回滚会恢复内嵌版
./update.sh web-reset     # 直接使用当前镜像的内嵌版
```

`deploy/compose/web` 由部署账号写入，容器只读。各 Controller 版本单独保存当前版和上一版网页。回到旧镜像会恢复它原先的网页。只允许可信发布者写入该目录。通过 `curl -sSI http://127.0.0.1:8080/` 查看 `X-LabHerd-Web`，`current` 表示外部页面，`embedded` 表示内嵌页面。旧镜像没有这个响应头。

### 更新 Agent

在 Ansible 控制机仓库根目录执行。可先更新单台，核对上报后再更新全部。脚本沿用第 4 节的清单、下载校验和 systemd 检查。免密 sudo 可省略 `-K`。Agent 回滚时对相同主机显式指定旧版本。

```bash
./update.sh agent v0.1.0-rc.5 --limit 10.0.0.11 -K
./update.sh agent v0.1.0-rc.5 -K
```

## 6. 检查与日志

```bash
# Controller
docker compose ps
docker compose logs --tail 100 -f

# Agent（在 GPU 服务器上）
systemctl status labherd-agent
journalctl -u labherd-agent -f
/usr/local/bin/labherd-agent -version

# 批量查看所有 Agent 的状态与版本
ansible gpu_nodes -a "systemctl is-active labherd-agent"
ansible gpu_nodes -a "/usr/local/bin/labherd-agent -version"
```

### 检查 GPU 进程监控

升级时建议先换 Controller，再逐台更新 Agent。双方均支持[会话确认标识](../adr/0009-gpu-sample-freshness.md)后自动启用时钟偏差容错，混用旧版时仍按原始采样时间判定。更早的 Agent 若未提供进程快照，GPU 数值仍可查看，状态显示“未知”。使用默认系统用户即可，无需给 Agent 开放 Docker socket 或 sudo。

1. 在目标机查看 `nvidia-smi` 中已有的训练进程，对照网页详情中的 GPU 序号、PID、进程名与显存。进程每 5 秒采集一次，网页每 5 秒刷新一次。
2. 进程退出后，确认下一次有效快照中该行消失。使用首页筛选，确认低利用率但仍有计算进程的卡不会计入空闲。
3. 若进程数据不可用，可用 `sudo -u labherd nvidia-smi -q -x` 检查各卡是否都有可读的进程列表，并核对两端系统时间。推荐保留默认的 1 秒指标周期，给采集和传输留出余量，避免超过[状态判定时限](../design/web.md#关键规则)。
4. 驱动未提供单进程显存时显示“—”。若只看到 PID 和显存，检查该用户对 `/proc/<pid>/` 的读取权限以及系统账号解析。容器没有登录会话时，宿主机用户可能是 root，不能据此推断是谁提交了训练。

## 7. 卸载 Agent

```bash
ansible gpu_nodes -b -m shell -a "systemctl disable --now labherd-agent; \
  rm -f /etc/systemd/system/labherd-agent.service /usr/local/bin/labherd-agent; \
  rm -rf /etc/labherd; systemctl daemon-reload; userdel labherd"
```

## 为多人安装 CLI

开发机需有 OpenSSH 客户端和 rsync。向导可选的公钥安装步骤依赖 `ssh-keygen` 和 `ssh-copy-id`。Ubuntu 可执行 `sudo apt install openssh-client rsync`。目标机需要已有个人账号、SSH 服务、Python 3 和 rsync。

只需在用户发起任务的 Linux 开发机安装 CLI。如果多台服务器都作为开发机，可逐台安装同一版本。在仓库根目录使用已核验的发布包二进制，也可用本地构建的 `bin/labherd` 作为脚本参数。

```bash
sudo ./deploy/install-cli.sh /path/to/labherd-linux-amd64
/usr/local/bin/labherd --version
type -a labherd
```

脚本原子替换 `/usr/local/bin/labherd`，权限为 `0755`，不安装密钥、会话、个人配置或常驻服务。个人目录中旧版可能在 PATH 中优先，必要时使用完整路径。已启动的 Runner 仍使用原程序，空闲时由本人重启。每人用自己的账号[初始化 CLI](../components/cli.md#从网页初始化个人配置)，日常运行不要加 sudo。注册不会创建 Linux 账号或开通 SSH、目录、Docker 权限。Docker 组通常有主机 root 等效权限，请由管理员单独评估。
