# 个人 CLI

在 Linux 开发机上运行。`nodes` 和 `doctor` 可独立使用。rc.11 的个人工作区命令需要配套 Controller 和已迁移的 PostgreSQL。个人 Runner 可以把代码同步到指定目录，不占卡、不启动训练。个人配置、SSH 密钥和实测报告请保存在仓库之外。

## 开始使用

从源码单独构建无需前端依赖。发布包中的 CLI 文件名为 `labherd-linux-amd64`，下载后先核对同一版的 `sha256sums.txt`。

```bash
CGO_ENABLED=0 make labherd
./bin/labherd --version
./bin/labherd help
./bin/labherd help doctor
./bin/labherd nodes --controller http://127.0.0.1:8080
./bin/labherd nodes --free --model 4090 --min-vram 20G
./bin/labherd nodes --json
```

`nodes` 只读取 Controller，默认地址为 `http://127.0.0.1:8080`。不需要 SSH 或个人配置。表格按 GPU 展示，磁盘按节点逐个列出。剩余显存取总量减已用，空闲时长来自 Controller。离线、失联、样本无效和缺少必要字段时不计入空闲。实时状态无法判定时不参与显存筛选。低负载但仍有计算进程的 GPU 也不计入空闲。

## 命令帮助与 AI Agent

运行 `labherd help` 查看常用命令。`labherd help nodes` 和 `labherd nodes --help` 等价，`doctor` 同理。帮助输出到标准输出，无需读取个人配置、访问 Controller 或连接 SSH。已发布的 rc.10 只有基础帮助，新版帮助需要更新发起端的个人 CLI。

```bash
labherd help-agent           # 给 AI Agent 阅读的操作指南
labherd help-agent --json    # 给程序解析的命令、选项、示例和退出码
labherd nodes --free --json
labherd doctor --node train --purpose output --need 50G --json
```

将 `train` 换成个人配置中已授权的节点。非交互 SSH 会话若找不到命令，可用 `~/.local/bin/labherd`。网页账号、SSH 密钥和个人配置均无需粘贴到 AI 对话。

机器可读指南的 `schema_version` 为 1，`cli_version` 标明程序版本。`commands` 按命令名索引。`example_argv` 是参数数组，按示例替换名称，避免拼接 shell 字符串。`flags[].effect` 标出临时写盘（`temporary_write`）、启动容器（`run_container`）和发布快照（`publish_snapshot`）。涉及写入的操作需先确认授权和目标，不能自动把预览升级为同步。

查询和诊断时分开捕获标准输出、标准错误和退出码。即使退出码为 1 或 2，仍应读取已有的 JSON 报告。默认只读检查常返回 2，表示有条件尚未验证。先报告缺失的验证项，不要自动追加试写或启动容器。退出码 0 也不能保证有空闲卡，应单独检查 `nodes[].gpus[].load` 或 `reports[].free_gpus`。

## 个人配置

在开发机建立 `~/.config/labherd/config.yaml`，建议权限为 `0600`。如有 `XDG_CONFIG_HOME` 则使用该目录。也可用 `LABHERD_CONFIG` 或子命令后的 `--config` 指定路径。Controller 地址依次优先使用 `--controller`、`LABHERD_CONTROLLER_URL`、配置文件和默认值。

```yaml
controller: http://127.0.0.1:8080
user: {id: researcher, role: user}
nodes:
  train:
    id: gpu-01
    ssh: research-host
    account: alice
    storage:
      - mount: /mnt/ssd
        path: /mnt/ssd/researcher/labherd
        owner_id: researcher
        uses: [code, environment, cache, output]
        max_write: 120G
        reserve: 50G
      - mount: /mnt/large
        path: /mnt/large/researcher/labherd
        reserve: 100G
  desk:
    id: gpu-02
    local: true
    storage:
      - {mount: /data, path: /data/researcher/labherd, reserve: 20G}
```

- `train` 是自选别名，`id` 对应节点详情页里的节点 ID。每个目标配置 `ssh` 或 `local: true` 其中一项。后者表示运行 CLI 的本机。切换开发机时需相应调整配置。
- 省略整个 `user` 时沿用个人模式，逻辑 ID 为当前配置内的 `personal`。显式配置时须同时给出 ID 和角色。`viewer` 只能用 `nodes`，`user` 还可检查自己的目标。未知角色和管理角色均不接受。目录 `owner_id` 默认为逻辑 ID，若选中的目录归属不符，整台目标在连接前就会被拒绝。
- `account` 可选，用于核对目标上当前有效 UID 对应的 Linux 用户名。每台可不同，实际登录仍由 SSH 或本机进程决定。账号不符时跳过设备、目录与容器探测。逻辑 ID 和角色只在本地做限制，无法授予主机权限。可编辑的个人配置不能充当多人系统的认证凭证。
- SSH 使用个人的 OpenSSH 配置和已有密钥。首次使用前独立核实主机密钥，确认可非交互登录。CLI 不使用监控返回的 IP 发起连接，不转发密钥代理，不提权。
- 每个 `path` 必须在所声明的实际挂载点 `mount` 之下，使用不经过符号链接的绝对路径。不要登记其他人的目录。只检查配置中的目录，不从网页发现的盘自动增加候选。可以省略整个 `storage`，此时存储条件未验证。
- 容量使用整数，裸值为字节。K、M、G、T 按 1024 的幂计算，也接受 MiB、GiB 等写法。`reserve` 省略时为零。预留仅用于估算，没有预分配磁盘。
- `uses` 可列出 `code`、`dataset`、`environment`、`cache` 和 `output`。省略表示各用途都允许。`max_write` 可限制单次申请，省略表示没有配置上限，设为零会拒绝写入。此限制不统计目录累计占用，也不会修改系统配额。

## 与网页共用项目

将个人配置中的 `controller` 指向与浏览器相同的服务，用同一网页账号登录。密码只从终端或标准输入读取，CLI 不保存密码。登录会在 `$XDG_CONFIG_HOME/labherd/session.json`（默认 `~/.config/labherd/session.json`）保存一份仅本人可读写的会话。会话绑定 Controller 地址，默认不按时间过期。浏览器和 CLI 分别登录、分别退出。内网 HTTP 的风险与设置见[工作区可选时限](workspace.md#可选时限)。

```bash
labherd login --user researcher
labherd projects
labherd envs
labherd datasets
```

已有记录直接使用。以下命令示范首次登记，路径要换成开发机上的实际目录。

```bash
labherd envs create vision --description 'Python 3.11 + PyTorch'
labherd datasets create images --path /data/datasets/images
labherd projects create demo --source /work/demo --env vision --dataset images --output /work/demo/outputs
labherd projects edit demo --command 'python train.py'
labherd projects show demo --json
```

三个资源命令均支持 `list`、`show`、`create`、`edit`、`archive` 和 `restore`。用名称或 ID 定位已有记录。选项放在操作和记录名后。编辑只填变更的项。项目用 `--env`、`--dataset` 引用已有记录，传空字符串可解除关联。手填项目独有值用 `--environment`、`--dataset-path`。同时编辑发生版本冲突时，先重新读取最新内容。相同账号在两端看到的是同一批已提交记录，草稿和个人 SSH 配置不会互传。

## 从开发机准备代码

开发机和目标机都要有 Linux、Python 3.8+、可读的 `/proc/self` 和 `rsync`。跨机传输还需已验证主机密钥的个人 SSH 连接。开发机在第一个终端中保持以下进程运行，目标机不需要安装 Runner。

```bash
labherd runner --source /work/demo
```

每个 `--source` 只授权一个与项目设置完全相同的真实绝对目录。可重复指定，不接受根目录、整个家目录或经过符号链接的路径。省略时只允许检查。每个账号同一时间一个前台 Runner、一个准备任务。按 Ctrl+C 停止。切换 CLI 账号前先停止 Runner 并运行 `labherd logout`。会话撤销或达到部署者设置的时限后，需要重新登录并启动。修改本机节点或磁盘授权后也需要重启 Runner。

单次准备任务默认不限时。如需限制每次检查、预览或同步的最长时间，可运行 `labherd runner --source /work/demo --job-timeout 2h`。省略该选项或传入 `0` 可关闭时限。时限从每次领取任务起算，当前任务超时后 Runner 仍可领取下一个任务。连接中断、退出账号或停止 Runner 仍会中止正在进行的操作，重试前请核对目标。

在第二个终端按需运行以下命令，也可以在[网页准备代码](workspace.md#从网页准备代码)。

```bash
labherd nodes --free
labherd target demo --node train --disk /mnt/ssd --gpu 0 --dataset-disk /mnt/large
labherd prepare demo --check
labherd jobs --json
```

- `target` 保存项目默认值。`prepare` 上的同名选项只覆盖本次请求。换节点会清空原节点的选卡和选盘偏好。第一次操作必须选节点。
- `--disk` 接受已授权的代码目录或只有一个符合用途目录的挂载点。`auto` 按扣除预留和写入限制后可用的容量推荐。手选失败不会换盘。环境、数据、缓存和输出可用 `--environment-disk`、`--dataset-disk`、`--cache-disk`、`--output-disk` 分别保存偏好，本阶段不传输这些目录。
- `--gpu` 接受节点上的序号或 UUID。序号会转为 UUID，Runner 核对监控和宿主机设备。`auto` 只推荐监控判定空闲的卡。忙卡可以提前准备代码。推荐和手选均不锁定 GPU。
- `--check` 只读检查组件、设备和代码目录。任务 `done` 表示检查完成，检查结论看 `result.status` 和 `result.report`。需要试写或容器测试时用下节的 `doctor`。

等检查结束后再预览。命令返回排队记录，使用 `jobs` 查询最近 30 条记录，按 `id` 找到本次结果。状态从 `queued`、`running` 到 `done` 或 `failed`。在未收到响应时先查询，避免重复操作。

```bash
labherd prepare demo
labherd jobs --json
```

默认只预览，不写入目标。确认 `result.storage`、`changes`、`transfer_bytes` 和 `snapshot_bytes` 后，输入该成功预览的任务 ID。预览默认不限时，仅同一 Runner 实例可用，成功同步后失效。确认时沿用预览目标，不能追加选盘或选卡参数。若已不在最近 30 条记录中，请重新预览。

```bash
read -r -p '已核对的预览 ID ' preview_id
labherd prepare demo --sync "$preview_id"
labherd jobs --json
```

### 快照与磁盘空间

项目中的实验配置、CUDA 算子源码和预训练权重随代码同步，不按权重扩展名排除。**请先登记位于源码内的数据集和输出目录**，否则其中的普通文件也会进入快照。默认跳过这两个已登记目录、符号链接、非普通文件、版本控制目录、常见缓存和常见凭据文件。完整默认列表见[发送端](../../internal/cli/sender.py)。不会读取 `.gitignore`，自定义命名的秘密文件应放在授权目录以外。每次最多 20 万个文件，预览仅列前 60 项变更。

确认时开发机会在临时目录暂存完整源码，请确保 `TMPDIR` 位于源码之外且空间充足。同步前必须能核对监控与目标机的 GPU 清单。使用 rsync 和上一版快照作为基准，未修改的文件在目标机本地复制。预计传输量按新增和修改文件的完整字节数计算，不含协议开销。目标盘需要容纳完整新版本和文件系统开销。没有变化时复用上次快照。

成功后 `result.snapshot` 给出目标目录下的 `.labherd/snapshots/项目ID/任务ID`。同级 `current` 文件保存当前版本 ID。历史版本独立保留，源端删除文件只影响新版本。不要直接改写快照。源码、基准版本、挂载或项目路径改变时请重新预览。若连接中断、磁盘满或配额耗尽，先检查任务结果、`current` 和磁盘，再重试。断线时可能留下 `.incoming-*` 暂存目录，核对任务已停止后再处理，不会自动清理旧版本。

## 检查目标

```bash
labherd doctor --all
labherd doctor --node train --need 80G --json
labherd doctor --node train --purpose output --need 80G --write-test
labherd doctor --node train --storage /mnt/ssd/researcher/labherd --need 80G --write-test
labherd doctor --node train --write-test --gpu-test "$LOCAL_IMAGE" --gpu 0
```

默认检查是只读的。目标需为 Linux，具备 Python 3.8+ 和可读的 `/proc/self`。程序通过标准输入临时执行，个人账号应能找到 `rsync`、`nvidia-smi` 和 `docker`。检查涵盖源端和目标端 rsync、目标 UID/GID、驱动、算力、GPU 序号与 UUID、本机 Docker 服务端访问，以及每个目录的实际挂载点和权限。Docker 探测固定使用目标宿主机的 `/var/run/docker.sock`。Toolkit CLI 是否存在仅供诊断。

| 选项 | 行为 |
|---|---|
| `--all` 或 `--node` | 选择个人配置中的所有目标或一个别名、节点 ID。一个目标失败仍报告其他目标 |
| `--need 80G` | 每个候选目录扣除预留后，至少能放下 80 GiB。可用目录按扣除后余量推荐，相同时按配置顺序。不同盘的余量不相加 |
| `--storage PATH` | 与 `--node` 配合，限定配置中一个目录。该目录不足时不回退到别处 |
| `--purpose output` | 只检查可用于输出的目录。可叠加 `--storage`，不匹配时跳过该目标并报告失败。省略用途时诊断全部候选目录 |
| `--write-test` | 只在合格目录创建私有临时目录，写入 4 KiB、同步、改名、读回校验并删除。缺少的路径逐级临时建立，只清理本次新建且仍为空的目录 |
| `--gpu-test IMAGE` | 指定目标机上已有的可信、支持 NVIDIA 工具的镜像。禁用拉取和容器网络，按 UUID 逐卡以个人 UID/GID 运行 `nvidia-smi`，要求每次恰好看到指定设备。省略此选项不会启动容器 |
| `--gpu N` | 与 `--gpu-test` 配合，只验证宿主机序号为 N 的 GPU |
| `--json` | 标准输出为 JSON。诊断读取 `reports` 和每台的 `result.status`，节点查询读取 `nodes`。错误摘要写入标准错误 |

设备清单无法与在线监控匹配时，跳过写入和容器测试。可用目录与 Docker 权限独立报告，某个候选目录失败不影响其余可用目录。退出码 0 表示请求成功且诊断所需条件通过，1 表示出错或存在失败节点，2 表示没有明确失败但仍有必要条件未验证。默认只读诊断通常会返回 2。GPU 当前忙闲单独列出，不影响环境检查结论。

小文件测试不能证明未来的完整配额、持续可用性或训练性能。空间不足、用户配额耗尽或写入失败时应换目录或腾出空间后重试。禁止放宽 Docker socket 权限来绕过访问错误。成功看到 GPU 后仍需用实际 CUDA 算子验证项目环境。多盘策略见 [ADR 0010](../adr/0010-personal-node-checks.md)。

## 存储失败与恢复

查看 JSON 中每个 `probe.storage[]` 的 `status` 和 `code`。已知容量不足时，`shortfall_bytes` 给出差额。试写还需至少 4096 字节预算，建目录和文件系统元数据可能消耗额外空间。试写结束后重新核对挂载点、写权限、inode 和可用空间。

| 故障码 | 处理 |
|---|---|
| `no_space`、`no_inodes`、`quota_exceeded` | 分别检查 `df -h`、`df -i` 和个人配额。释放资源后重新运行检查 |
| `limit_exceeded`、`budget_unavailable` | 检查单次上限或预算来源。当前个人模式尚未接入配额和预约服务 |
| `permission_denied`、`read_only`、`mount_changed`、`unsafe_path`、`missing_path` | 核对实际账号、挂载和目录，避免改用其他人的目录 |
| `short_write`、`io_error`、`cleanup_failed` | 检查文件系统及临时目录残留，保留已有数据。任何一个写入或清理步骤失败都不能通过 |
