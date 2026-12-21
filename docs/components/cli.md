# 个人 CLI

在发起检查的 Linux 开发机上运行。命令不提交训练、不占位、不移动文件。现有 Controller 和 Agent 可继续使用支持会话计时的版本。个人配置、SSH 密钥和实测报告请保存在仓库之外。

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

机器可读指南的 `schema_version` 为 1，`cli_version` 标明程序版本。`commands` 按命令名索引。`example_argv` 是参数数组，将其中的 `NAME` 替换为已配置的目标，避免拼接 shell 字符串。`flags[].effect` 会标出临时写盘（`temporary_write`）和启动容器（`run_container`）的选项。两者都应在获得对应授权后使用。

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
