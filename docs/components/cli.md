# 个人 CLI

在 Linux 开发机上运行。`nodes` 和 `doctor` 可独立使用。个人工作区命令需要配套 Controller 和已迁移的 PostgreSQL。个人 Runner 默认只做准备和存储操作，显式授权后可[运行单卡实验](#运行单卡实验)。个人配置、SSH 密钥和实测报告请保存在仓库之外。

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

运行 `labherd help` 查看常用命令。`labherd help nodes` 和 `labherd nodes --help` 等价，`doctor` 同理。帮助输出到标准输出，无需读取个人配置、访问 Controller 或连接 SSH。更新发起端的个人 CLI 后，运行 `labherd help run` 查看从预览到取消的完整示例。

```bash
labherd help runner          # 查看源码授权、执行授权和前台运行方式
labherd help run             # 查看选卡、传参、确认和输出位置
labherd help logs            # 跟随输出或分别读取标准输出和标准错误
labherd help pull            # 核对取回范围、冲突与确认方法
labherd help-agent           # 给 AI Agent 阅读的操作指南
labherd help-agent --json    # 给程序解析的命令、选项、示例和退出码
labherd help-agent run --json  # 只取 run 的说明和相关调用约定
labherd help-agent guide       # 列出任务教程
labherd help-agent guide train # 跨机选卡、分盘、传参和确认
labherd help-agent guide recover --json  # 实验、传输或取回中断后的核实步骤
labherd help-agent guide pull  # 训练中查看文件、解决冲突并取回
labherd help-agent template    # 输出可合入训练项目 AGENTS.md 的片段
labherd nodes --free --json
labherd doctor --node train --purpose output --need 50G --json
```

将 `train` 换成个人配置中已授权的节点。非交互 SSH 会话若找不到命令，可用 `~/.local/bin/labherd`。网页账号、SSH 密钥和个人配置均无需粘贴到 AI 对话。

机器可读指南的 `schema_version` 为 1，`cli_version` 标明程序版本。`commands` 按命令名索引。`example_argv` 是参数数组，按示例替换名称，避免拼接 shell 字符串。`flags[].effect` 标出临时写盘（`temporary_write`）、启动容器（`run_container`）、发布快照（`publish_snapshot`）、管理副本（`manage_replica`）、删除登记（`delete_registration`）、授权执行（`authorize_execution`）、确认实验（`launch_experiment`）和准备时临时占用显存（`hold_gpu_memory`）。涉及写入的操作需先确认授权和目标，不能自动把预览升级为同步或运行。

自动化执行[单卡实验](#运行单卡实验)前，先用 `labherd runs --json` 核对 `runner.execution`。首次调用 `labherd run PROJECT --dry-run --json` 返回预览。只有用户确认了状态为 `ready` 的这份预览，才能用 `labherd run --confirm ID --json` 提交。请求中断或取消后，用 `labherd status ID --json` 核实原实验。查询退出码 0 只代表请求成功，训练成功需核对 `state=succeeded` 和 `exit_code=0`。

查询和诊断时分开捕获标准输出、标准错误和退出码。即使退出码为 1 或 2，仍应读取已有的 JSON 报告。默认只读检查常返回 2，表示有条件尚未验证。先报告缺失的验证项，不要自动追加试写或启动容器。退出码 0 也不能保证有空闲卡，应单独检查 `nodes[].gpus[].load` 或 `reports[].free_gpus`。

### 按需读取帮助

单命令查询保留全量帮助的结构。例如 `labherd help-agent run --json` 只返回 `commands.run` 和相关规则，`--json` 也可放在命令名前。旧 CLI 不支持单项时，可读取全量帮助的同名条目。未知主题或多余参数会报错，不执行示例。帮助在离线环境也能用。

- `fields` 以 JSON 路径说明关键字段，`[]` 表示数组元素。`states` 解释已有状态，列表与单条记录共用状态定义。字段可能省略或为 null，遇到未知状态先核实。列表命令兼有单项操作时按 `output` 区分返回结构，例如 `transfers resume` 直接返回一个任务。
- `json_mode` 标记输出方式。`object` 为单个对象，`jsonl` 为逐行对象，`jsonl_on_watch` 只在加 `--watch` 时逐行返回，`none` 表示不接受 `--json`。示例中的 `--json` 不能代替预览或授权。
- `guides` 索引三份教程。指定 `guide 名称` 或 `template` 默认输出 Markdown，加 `--json` 后读取 `markdown` 字段。教程的命令按步骤选用，涉及确认的命令须先核对预览，不要整段执行。

| 要核实的操作 | 应保留的编号 | 查看进度 | 确认或恢复 |
|---|---|---|---|
| 实验 | 预览返回的 `id` | `status RUN_ID` | `run --confirm RUN_ID` |
| 源码同步 | `prepare` 预览返回的 `id` | `jobs` | `prepare PROJECT --sync PREVIEW_ID` |
| 副本复制或移动 | 提交后的任务 `id` 或预览的 `existing_job_id` | `transfers` | 首次确认在原命令追加 `--confirm TOKEN`，恢复用 `transfers resume JOB_ID` |
| 取回或清理 | 预览的任务 `id` 和实验 `run_id` | `results RUN_ID` | 原操作加 `--confirm TASK_ID` |

### 为训练项目接入 LabHerd Skill

[独立 Skill](../../skills/labherd/SKILL.md) 可随项目之外的个人工具一起安装。将整个 `skills/labherd` 目录放在运行 AI Agent 的用户目录中。下面在仓库根目录安装到 Codex 的个人目录，遇到已有安装会停止，便于先检查本地修改。

```bash
(
  set -eu
  dest="${CODEX_HOME:-$HOME/.codex}/skills/labherd"
  mkdir -p "$(dirname "$dest")"
  mkdir "$dest"
  cp -R skills/labherd/. "$dest/"
)
```

在新会话中可以说“用 LabHerd 找一张至少剩余 20 GiB 的空闲卡，预览 demo 的训练，等我确认”，或用 `$labherd` 显式指定。Skill 允许按任务自动选择，实际操作仍沿用开发机已有的 CLI 登录、Runner 和授权。不需要把账号写进 Skill。仅访问帮助无需 Runner。

如需让没有安装 Skill 的 Agent 也能找到命令，把 [项目模板](../../skills/labherd/assets/agents.md) 或 `labherd help-agent template` 的输出合并到**训练项目**的 `AGENTS.md`，保留原有说明。此命令只写标准输出，不改项目。CLI 与 Skill 共享[跨机训练](../../skills/labherd/references/train.md)、[异常恢复](../../skills/labherd/references/recover.md)和[结果取回](../../skills/labherd/references/pull.md)教程。只需更新使用方的 CLI 和 Skill，无需重启已有服务。

## 从网页初始化个人配置

在网页[注册并登记服务器账号](workspace.md#注册和登记服务器)。管理员可以[统一安装程序](../operations/deploy.md#为多人安装-cli)。每个人在开发机自己的 Linux 账号下运行以下命令，将地址换成实际网页地址。

```bash
labherd init --controller http://controller:8080
```

1. **登录工作区**。CLI 优先复用该地址的有效会话。首次使用或会话失效时输入网页用户名和密码。网页与 CLI 各自登录，使用同一工作区。内网 HTTP 未加密，请使用独立口令。
2. **核对节点**。逐台确认 Linux 用户名、SSH 目标和各挂载点下的个人目录，留空跳过目录。只有 `--local gpu-01` 指定的节点使用本机身份。确认后创建权限为 `0600` 的配置，后续某一步失败仍会保留。
3. **配置免密**。先尝试已有 SSH 公钥。首次连接时向管理员核实 OpenSSH 显示的指纹。指纹变更时停止安装。认证失败可选择用 `ssh-keygen` 生成无口令 Ed25519 专用密钥，由 `ssh-copy-id` 追加公钥。只在 OpenSSH 提示时输入服务器密码。私钥位于本人开发机 `~/.ssh/labherd/`，按工作区、节点和 SSH 目标隔离。配置中的 `labherd_key: true` 允许 CLI 和 Runner 复用对应密钥，不改写 SSH 配置。撤销时需在目标账号的 `authorized_keys` 中移除相应公钥。
4. **检查权限**。核对账号、GPU 序号与 UUID、Docker 访问、rsync、挂载点及空间。默认检查目录权限，确认试写或显式传入 `--write-test` 后才在核实身份的目标目录临时写入 4 KiB、同步、改名、读回并清理。不会启动容器。自测容器 GPU 请另用 `doctor --gpu-test IMAGE`。每台机器的状态与挂载点同步到本人网页，原始诊断留在终端。
5. **选择启动 Runner**。已有实例在线会跳过。启动后在前台等待，Ctrl+C 停止。留空源码目录只处理检查和存储，填写项目绝对路径可准备代码，执行实验与访问结果还需单独确认。启动不提交训练。再次运行 `labherd init` 可使用已绑定且与网页一致的配置复查和恢复，原文件保持不变。

非交互、`--json` 或 `--dry-run` 需本人先用 `labherd login --controller URL --user NAME` 登录。默认只预览，不写配置或连接 SSH。确认后新建配置、检查并同步，不安装密钥或启动 Runner。检查 `written`、`reports` 和逐节点的 `synced`，同步失败时在终端复查。试写选项必须同时出现在预览和确认中。可重复指定 `--node` 和 `--storage`，不指定节点时预览本人全部登记。检查返回的用户、SSH 目标、挂载点、目录和写入路径，再用同一组选项与返回的 `confirm` 摘要确认。任何配置内容变化都需要重新预览。

```bash
labherd init --node gpu-01 --storage gpu-01=/data:/data/researcher --dry-run --json
labherd init --node gpu-01 --storage gpu-01=/data:/data/researcher --confirm TOKEN --json
```

已有文件绝不会被覆盖。可用 `labherd init --config ~/.config/labherd/review.yaml` 生成新文件再手动合并，保留 `workspace_id`。新配置绑定登录账号，使用其他工作区会被拒绝。旧版无绑定的手写配置继续可用。各用户独立保管配置和会话，不共用一个 Linux 登录。网页修改不会自动变更本地授权。按需再配置原件、镜像和[运行环境](#配置运行环境)。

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

每个 `--source` 只授权一个与项目设置完全相同的真实绝对目录。可重复指定，不接受根目录、整个家目录或经过符号链接的路径。省略时不能从源码创建快照。个人配置授权的存储操作仍可使用。每个账号同一时间一个前台 Runner、一个准备任务。按 Ctrl+C 停止。切换 CLI 账号前先停止 Runner 并运行 `labherd logout`。会话撤销或达到部署者设置的时限后，需要重新登录并启动。修改本机节点或磁盘授权后也需要重启 Runner。

单次准备任务默认不限时。如需限制每次检查、预览或同步的最长时间，可运行 `labherd runner --source /work/demo --job-timeout 2h`。省略该选项或传入 `0` 可关闭时限。时限从每次领取任务起算，当前任务超时后 Runner 仍可领取下一个任务。连接中断、退出账号或停止 Runner 仍会中止正在进行的操作，重试前请核对目标。

在第二个终端按需运行以下命令，也可以在[网页准备代码](workspace.md#从网页准备代码)。

```bash
labherd nodes --free
labherd target demo --node train --disk /mnt/ssd --gpu 0 --dataset-disk /mnt/large
labherd prepare demo --check
labherd jobs --json
```

- `target` 保存项目默认值。`prepare` 上的同名选项只覆盖本次请求。换节点会清空原节点的选卡和选盘偏好。第一次操作必须选节点。
- `--disk` 接受已授权的代码目录或只有一个符合用途目录的挂载点。`auto` 按扣除预留和写入限制后可用的容量推荐。手选失败不会换盘。环境、数据、缓存和输出可用 `--environment-disk`、`--dataset-disk`、`--cache-disk`、`--output-disk` 分别保存偏好，准备代码时不自动传输这些目录。
- `--gpu` 接受节点上的序号或 UUID。序号会转为 UUID，Runner 核对监控和宿主机设备。`auto` 只推荐监控判定空闲的卡。忙卡可以提前准备代码。推荐和手选均不锁定 GPU。
- `--check` 只读检查组件、设备和代码目录。任务 `done` 表示检查完成，检查结论看 `result.status` 和 `result.report`。需要试写或容器测试时用下节的 `doctor`。

等检查结束后再预览。命令返回排队记录，使用 `jobs` 查询最近 30 条记录，按 `id` 找到本次结果。状态从 `queued`、`running` 到 `done` 或 `failed`。在未收到响应时先查询，避免重复操作。

执行中的任务可带 `progress`。新版 Runner 约每 5 秒随心跳报告最新变化，网页和 `labherd jobs --json` 读取同一份进度。阶段 `inspect`、`transfer`、`verify`、`clean`、`scan` 依次表示检查、传输、校验、清理和盘点。任务仅经历适用的阶段。短任务可能直接结束，旧版没有进度字段时按任务状态显示。传输时 `bytes / total_bytes` 统计本次需传的逻辑文件字节，代码同步只计新增和修改。副本还提供 `files / total_files`。传输完成后仍需等待校验等步骤，最终以 `state` 和 `result` 为准。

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

项目中的实验配置、CUDA 算子源码和预训练权重随代码同步，不按权重扩展名排除。**请先登记位于源码内的数据集和输出目录**，否则其中的普通文件也会进入快照。默认跳过这两个已登记目录、附加输入、本机授权的原件、符号链接、非普通文件、版本控制目录、常见缓存和常见凭据文件。完整默认列表见[发送端](../../internal/cli/sender.py)。不会读取 `.gitignore`，自定义命名的秘密文件应放在授权目录以外。每次最多 20 万个文件，预览仅列前 60 项变更。

确认时开发机会在临时目录暂存完整源码，请确保 `TMPDIR` 位于源码之外且空间充足。同步前必须能核对监控与目标机的 GPU 清单。使用 rsync 和上一版快照作为基准，未修改的文件在目标机本地复制。预计传输量按新增和修改文件的完整字节数计算，不含协议开销。目标盘需要容纳完整新版本和文件系统开销。没有变化时复用上次快照。

成功后 `result.snapshot` 给出目标目录下的 `.labherd/snapshots/项目ID/任务ID`。同级 `current` 文件保存当前版本 ID。历史版本独立保留，源端删除文件只影响新版本。不要直接改写快照。源码、基准版本、挂载或项目路径改变时请重新预览。若连接中断、磁盘满或配额耗尽，先检查任务结果、`current` 和磁盘，再重试。断线时可能留下 `.incoming-*` 暂存目录，核对任务已停止后再处理，不会自动清理旧版本。

### 项目忽略规则

同步前请更新开发机上的个人 CLI 并重启 Runner。旧版 Runner 不识别 `.labherdignore`，新版 Controller 只允许它检查环境，代码预览、同步和存储操作需要新版 Runner。

在源码根目录放置 UTF-8 编码的 `.labherdignore`，最多 64 KiB。每行一条排除规则。空行和以 `#` 开头的行跳过。不带路径分隔符的模式匹配任意层的文件名或目录名，含路径或以 `/` 开头时按项目相对路径匹配。末尾 `/` 可省略。使用区分大小写的 `fnmatch` 模式，`*` 在相对路径中可跨目录。匹配到目录就跳过整棵子树。不支持 `!` 反选或 `..`。忽略文件本身不上传。

```text
wandb/
logs/
optuna_*.db
/ops/build/
*.egg-info/
```

## 盘点和管理副本

工作区保存项目引用，Runner 所在机的个人配置决定能碰哪些文件。先在已有节点下补充 `origins`。示例中的路径和挂载点要换成实际值，`findmnt -T /实际路径` 可核对挂载点。没有授权的目录不会被遍历。

```yaml
nodes:
  desk:
    id: gpu-02
    local: true
    origins:
      - {kind: environment, name: vision, path: /home/alice/miniconda3/envs/vision, mount: /}
      - {kind: dataset, path: /data/images, mount: /data}
      - {kind: input, path: /data/features.pth, mount: /data}
      - {kind: output, path: /data/demo-results, mount: /data}
    storage:
      - {mount: /data, path: /data/researcher/labherd, reserve: 20G}
```

`environment` 按当前环境名匹配，`path` 是该节点上实际环境的前缀目录。其他原件按用途和项目或数据集的绝对路径匹配，支持单个文件或目录。每个原件都要精确指定，不能指向 `.labherd` 内部或包含托管根目录。按节点分别授权。原件授权允许读取并复制该路径的全部内容，代码忽略规则不作用于此。代码原件沿用 `--source`。修改配置后重启个人 Runner。

```bash
labherd projects edit demo --input /data/features.pth --input /data/annotations
labherd envs show vision
labherd datasets show images
labherd storage scan
labherd jobs --json
labherd storage list --json
```

`--input` 可重复设置最多 16 个附加只读输入，整组替换。传 `--input ''` 清空。输入彼此、与数据集和输出均不能重叠，也不能包含源码目录。附加输入写入用途为 `dataset` 的目录。输出、环境和数据集分别使用 `output`、`environment` 和 `dataset` 目录。

`scan` 返回任务 ID。等 `jobs` 中的任务结束后，查看 `storage list`。`assets[].projects` 给出关联项目，`locations[]` 按 `kind` 和 `asset_id` 对应资源，显示节点、挂载点、路径、逻辑字节数、文件数和位置 ID。没有 `copy_id` 表示只读原件。源码原件仅确认位置，大小在同步预览中计算。记录来自最近一次盘点或同步，`errors` 和 `unverified` 表示检查失败，已知的旧位置需重新核实。Runner 离线时仍可查询已保存的记录。

以下操作各自独立。用实际的 `locations[].id` 替换 `LOCATION`。先不带 `--confirm` 执行，核对本人需要的来源、目标及受影响项目后，用相同命令追加 `--confirm TOKEN`，将 `TOKEN` 换成对应预览的 `confirm`。每次仅提交一个任务，完成后查看更新过的清单。任务领取时再次核对来源和关联项目，排队期间有变化须重新预览。传输前先复核来源，清理时将副本移到同盘隔离目录并复核目录身份和文件清单。如发现替换或变动，操作会中止，保留隔离目录供核查。

```bash
labherd storage copy LOCATION --node train --disk /mnt/large
labherd storage move LOCATION --node desk --disk /data
labherd storage clean LOCATION
labherd datasets delete images
labherd envs delete vision
```

- `copy` 允许复制已授权原件和托管副本。源码原件走 `prepare`。`move` 和 `clean` 只接受托管副本。目标必须明确指定，`--disk` 支持目录或用途唯一的挂载点。移动、清理不修改项目的目标偏好。移走当前代码快照后，原目录下次同步重新建立基准。目标已有当前快照时保留原基准。
- `delete` 只删除共享登记并解除所有项目的显式关联，包含已归档项目。原件、托管副本和手填配置保留。失去登记的副本仍可在存储页查看和清理。项目引用变化后旧确认失效。若源码内有数据，建议同时配置本机 `origins` 或 `.labherdignore`，避免解绑后将数据放进快照。
- 每次操作都需核对个人账号、监控设备和挂载点。目标须能容纳整份副本。跨机传输通过开发机上的个人 SSH 流式转发，无需在开发机暂存数据集。仅保留目录、普通文件内容、可执行标志和指向树内的相对符号链接。链接中的 `..` 只允许出现在路径开头，避免穿过其他链接后越界。绝对链接、外部链接和特殊文件会使传输失败。Conda 副本未重写前缀，不能据此判定可直接运行。
- 目标机分批并发同步文件和目录，接收下一批时可以继续写回上一批。发布前须等全部同步成功，再读回核对大小与 SHA-256。同步失败会中止操作，移动时保留来源。代码快照也会在发布前等待文件同步成功。升级开发机 CLI 并在空闲时重启个人 Runner 即可使用，无需在目标机安装工具或更改挂载参数。
- `storage copy` 和 `storage move` 成功后，`labherd jobs --json` 的 `result.message` 与网页任务卡显示[分阶段耗时](workspace.md#查看传输进度)。这些时间适合比较同一资源在不同目标盘上的复制速度。
- 文件落在 `.labherd/copies/用户ID/任务ID/data`，同级 `asset.json` 标识来源。不要手动修改托管内容。写满、断线、校验失败或文件变化时查看 `jobs` 和重新盘点的结果。清理失败可能同时保留新旧副本或留下 `.incoming-*`、`.removing-*` 目录，先核实任务和文件，再处理残留。不要在其他程序使用副本时移动或清理。

## 控制副本传输

从 rc.14 升级时配套更新 Controller、网页和开发机 CLI，在空闲时重启个人 Runner。无需额外数据库迁移、监控 Agent 升级或目标机常驻服务。用 `labherd transfers --json` 核对 `runner.transfers`。下列 `ID` 为传输任务编号，与资源位置编号和实验编号不同。

```bash
labherd transfers
labherd transfers list --watch
labherd transfers pause ID
labherd transfers resume ID
labherd transfers cancel ID
```

- 列表包含副本操作和代码同步。加 `--json` 获取 `runner` 和 `jobs[]`。持续查看每 5 秒输出一份，Ctrl+C 只结束查看。只有 `resumable=true` 的手动复制或移动可以控制。实验的准备过程用 `labherd status ID --watch`，取回用 `labherd results`。
- `control` 非空表示请求待确认。暂停保留进度，恢复沿用任务编号并核对原件版本、目标和关联项目。相同请求命中未完成任务时，预览给出 `existing_job_id` 和 `existing_state`，查看或恢复旧任务即可。运行中的传输在目标机接管后不再接受暂停和取消。已发布内容不会因取消而回滚。清理失败时 `cleanup=true`，再次取消可重试清理。
- 大文件中断后重新核实已有内容再补传。接收、目标接管、校验、落盘和发布是不同阶段。可查 `progress.reused_bytes`、`bytes_per_second`、`bytes`、`total_bytes` 和文件数，速度与剩余时间只针对当前阶段。连接中断或写满后先查看状态，恢复空间或网络后再恢复任务。来源改变或移动清理结果不明确时先用 `storage scan` 盘点。
- 默认直接在指定磁盘接收，大数据集无需放入内存。大文件通常每 4 MiB 核实一个分块，小文件合并发送。恢复时两端重新读取对应内容，只在网络上补发缺失或损坏的块。若已收齐但查询中断，恢复会先核实目标机的后台任务或已发布副本。
- 可在手动复制或移动的预览和确认命令中都追加 `--cache tmpfs`。目标内存充足时先接收到私有内存盘，再持久化到指定目录。仍需等待磁盘发布成功。临时数据只在目标机有效，重启后可能需要补传。源码快照使用所选磁盘。监控 Agent 不代用户执行。
- 实验预览另支持 `--cache memory`。新增的环境或小数据集在内存中完整校验后即可只读挂载，同时后台落盘。已存在的有效副本优先直接复用。空间不足或内存挂载条件不满足时使用选定磁盘。运行时沿用原路径，输出和检查点写入磁盘。若实验结束时提示仍在落盘，稍后重新盘点。该参数与设置算子编译目录的 `--cache-disk` 相互独立。
- 同一账号一次接收一份新的内存暂存。预估占用超过可用内存的一半、内存盘空间不足或已有另一份输入正在接收时，新任务使用所选磁盘。`/dev/shm` 禁止执行时仍可暂存环境，但从磁盘启动。若实际落盘失败，检查空间、配额和挂载，再恢复副本任务或重新预览实验。

```bash
labherd storage copy LOCATION --node train --disk /mnt/large --cache tmpfs
labherd storage copy LOCATION --node train --disk /mnt/large --cache tmpfs --confirm TOKEN
labherd run demo --node train --gpu 0 --disk /mnt/large --cache memory --dry-run
labherd run --confirm RUN_ID
```

## 运行单卡实验

先按[工作区升级说明](workspace.md#备份和升级)应用至 0008，升级 Controller、网页和发起端 CLI。执行权限默认关闭。启用后，登录同一账号的人可以让个人 Runner 在授权节点的容器里运行程序、读取已挂载的输入和写入自己的实验目录。只在可信内网和个人设备上使用，命令参数会出现在实验记录中，不要放口令或令牌。

### 配置运行环境

以下示例沿用上文的 `demo` 项目。将节点、挂载点、实际路径和 SSH 别名换成自己的配置，合并到同一份文件。来源和目标都要能用监控核对设备。目标需要个人账号可用的 Docker、NVIDIA GPU 透传、支持 `bind-recursive=disabled` 的绑定挂载和已导入的镜像。先用下文的 `doctor` 检查。运行时禁用联网和拉取镜像。

```yaml
nodes:
  desk:
    id: gpu-02
    local: true
    origins:
      - {kind: environment, name: vision, path: /home/alice/miniconda3/envs/vision, mount: /}
      - {kind: dataset, path: /data/datasets/images, mount: /data}
  train:
    id: gpu-01
    ssh: research-host
    account: alice
    image: ubuntu:22.04
    storage:
      - {mount: /mnt/ssd, path: /mnt/ssd/researcher/labherd, reserve: 20G}
```

- 默认镜像为 `ubuntu:22.04`。使用 Conda 时，Runner 将环境副本只读挂回原前缀，设置 `CONDA_PREFIX`、程序路径和动态库搜索路径。需要额外激活脚本的项目请在源码里准备启动脚本。未指定环境时，镜像内要有 `python3` 和所需依赖。
- 每个环境、数据集和附加输入都要有匹配的 `origins`。优先匹配开发机，其他节点仅在没有本机匹配且来源唯一时使用。预览首次读取原件和候选副本核对内容。个人 Runner 为未变化的输入复用内容摘要，每次仍核实完整目录元数据、链接和挂载，重启后重新读取。匹配则复用，缺少则在确认后复制。即使原件与目标同机也使用托管副本。
- 可在目标的 `image` 同级添加 `libraries`，例如 `libraries: [/opt/cuda/lib64/libcudart.so.12]`。只列出允许容器读取的具体库或工具链目录。库文件按原文件名挂载，目录挂回原路径。目录含 `bin/nvcc` 时会设置 `CUDA_HOME`。仅挂载运行库不足以编译 CUDA 扩展。
- 验证容器先核对可见的唯一 GPU 和 Python 前缀，安装了 PyTorch 时再执行 CUDA 小样。检测到 `pdvc/ops/setup.py` 时会测试可变形注意力的前向和反向，必要时尝试编译并复测。目标镜像或授权工具链需提供兼容的编译器、头文件及其他构建依赖。错误与检查日志保留在目标机。
- 其他项目可以在配置的顶层按源码绝对路径指定以下可选命令。命令在容器中运行，每个参数占一项。测试通过时复用已有扩展。编译脚本要向 `LABHERD_BUILD_DIR` 写入产物，再通过测试。缓存按账号、源码、环境、镜像、工具链、算力和检查命令隔离，使用时以只读方式加入 `PYTHONPATH`。

```yaml
experiments:
  /work/demo:
    test: [python, tools/check_op.py]
    build: [python, tools/build_op.py]
```

### 预览、确认与取消

开发机只运行一个个人 Runner。等现有准备任务完成后，在前台启动带执行授权的实例。

```bash
labherd runner --execute --source /work/demo
```

在另一个终端或[网页](workspace.md#从网页运行实验)操作。以下命令仅创建预览，换成项目的实际参数和目标。

```bash
labherd run demo --node train --gpu 0 --disk /mnt/ssd/researcher/labherd --dry-run \
  -- python train.py --lr 0.0001 --name 'trial 1'
```

- 省略 `--` 和后续内容时沿用项目命令。给出时完整替换本次命令，不修改项目。CLI 保留分隔符后的每个参数，包括空参数和训练脚本自己的选项。网页和项目命令支持单行引号与转义，不展开变量、通配符或重定向。复杂流程可用 `bash scripts/train.sh`，在脚本内读取环境变量。
- 选定节点、显卡序号或 UUID、代码盘，已有明确项目偏好时可以省略。需要分盘时指定 `--environment-disk`、`--dataset-disk`、`--cache-disk`、`--output-disk`，各用途默认跟随代码盘。预计缺口包含新快照、独立工作副本及待复制输入，需要自行给编译、临时文件和训练结果留出空间。
- 默认不占位。加 `--hold` 后，在确认并固定代码、监控和主机都判定空闲后尝试临时分配显存，保留约 1 GiB 可用。验证和正式训练前会释放并复查。准备中断或失联时占位进程自行退出。这不能保证独占，遇到外部任务会等同一张卡，不终止其他人的进程。

核对命令、版本、目标、复制量和独立输出路径。将 `ID` 换成完整实验编号。交互终端也可去掉 `--dry-run`，看到预览后输入 `y`。非交互提交或加 `--json` 的首次提交只预览。明确确认只需一次，若请求中断先查状态。

```bash
labherd run --confirm ID
labherd runs
labherd status ID --json
```

确认后重新检查版本和挂载，固定目标机快照，再等卡。修改开发机文件不会改变已固定的版本。若固定前文件或基准发生变化，请重新预览。同项目同盘首次准备多次实验时，可先同步一份代码作为公共基准。一个节点上的同一 GPU 只能有一个已确认且未结束的实验。

用 `labherd cancel ID` 撤销预览或请求停止实验，再用 `status` 查询。关闭网页或停止 Runner 不会结束已启动的独立训练容器。重连后用同一账号、目标和执行授权核实。若显示 `unknown`，先恢复连接和原挂载，不要重复提交或手工删除容器。即使请求了取消，也要等 Runner 确认。工具会保护仍在使用或待核实的快照和副本。

### 查找输出

训练程序在独立工作副本中运行，容器内源码路径和输入路径沿用原绝对路径。每次只看见一张卡，程序应使用容器内的 `cuda:0`。将结果写到项目设置的输出目录，或读取 `LABHERD_OUTPUT`，未配置时为 `/labherd/output`。可用 `LABHERD_RUN_ID` 标记实验。容器不能向其他任意宿主机路径写入。

目标机的 `<输出盘目录>/.labherd/runs/<ID>/` 按实验隔离。`output/` 放结果和检查点，`logs/` 放检查日志与训练输出，`manifest.json` 记录启动时的参数与挂载。代码盘同编号目录保留控制记录、工作副本和临时文件。失败或取消时可能只有部分文件。

### 训练中查看日志和结果

将 `ID` 替换为 `labherd runs` 返回的完整实验编号。先核对 `labherd runs --json` 中的 `runner.results`。文件访问要求新版个人 Runner 在线，以 `--execute` 运行且仍授权该实验的原源码目录和实际目标。网页和 CLI 使用同一实验和个人账号。仅查看状态、历史或通知无需连接目标机。

```bash
labherd status ID --watch
labherd logs ID -f
labherd logs ID --stderr -n 50
labherd files ID --logs
labherd files ID
labherd stat ID checkpoints/best.pt
labherd head ID metrics.csv -n 2
labherd tail ID metrics.csv -n 20 -f
labherd cat ID evaluation.json
```

- 新实验独立保存 `stdout.log`、`stderr.log` 及按采集顺序合并的 `combined.log`。不同进程写入的先后顺序可能与采集顺序不同。旧实验没有合并日志时 CLI 回退到标准输出，另用 `--stderr` 查看错误。程序需要自行刷新缓冲区，训练容器已设置 `PYTHONUNBUFFERED=1`。
- `logs` 初次显示最近 100 行，`head`、`tail` 默认 10 行。尾部读取限于最近 256 KiB。`-f` 从上次读取位置继续，替换或截断后提示并重读，实验结束后再读一次。Ctrl+C 只退出查看。未使用 `-f` 时按首次观察到的长度读取，避免不断追赶正在增长的文件。查看文本不创建本地结果副本，二进制文件请用 `pull`。
- `files`、`stat`、`head`、`tail`、`cat`、`pull` 的路径相对 `output/`，加 `--logs` 改为相对 `logs/`。禁止绝对路径、向上跳转、跨挂载和链接。文本查看按字节分块，正在写入时最后一行可能尚未完整。没有 TensorBoard 或固定格式的训练脚本也可以直接看输出。
- 退出码和容器状态决定训练结果。异常提示仅作排查线索。CUDA 显存不足、容器被系统内存回收、无确证的退出码 137 分别显示。遇到文件、权限或空间错误时，结合 `status` 的证据和 `logs --stderr` 查看上下文。脚本捕获异常后仍可能继续训练。
- 用 `--json` 接入脚本时，`logs`、`head`、`tail`、`cat` 按块输出，`files` 按页输出，`status --watch` 按次输出，每行一个 JSON 对象。`labherd help-agent --json` 列出选项、风险及返回格式。

### 按需取回文件

```bash
labherd pull ID checkpoints/best.pt
labherd pull ID samples
labherd pull ID --all
labherd pull ID stdout.log --logs
labherd results ID
```

每条 `pull` 只预览一次所选范围。选择文件、目录或整个区域，核对文件数、字节数、冲突、来源和目标。用返回的**任务编号**替换 `TASK_ID` 后执行 `labherd pull --confirm TASK_ID`。这会提交后台操作，完成后用 `labherd results ID` 核实 `done`。保留目标机原文件，按原相对路径写入开发机的 `<源码目录>/.labherd/results/<ID>/output/` 或 `logs/`。该目录不进入源码快照。已有同名文件时默认拒绝替换，确需覆盖才在预览时加 `--overwrite`，再核对并确认新任务。

单个取回任务允许最多十万个文件和目录，超出时按子目录选择。单独取回追加写的 `.log` 或 `.jsonl` 文件时，只取预览时已有的前缀。正在变化的检查点或目录请等写完后重新预览。建议训练代码先写临时文件，完成后改名。传输中断或磁盘写满后，先核对已完成的文件，再重新预览并确认。可复用的暂存内容会重新校验，按文件发布。一次取回多个文件时，最终落盘期间发生故障可能只有部分文件已完成。取回失败单独记录，不改写训练状态。

读取、取回和训练控制各自调度。同一实验同时只执行一次取回或清理。Runner 默认允许 12 个读取、1 个取回或清理，按需用 `--read-workers`（1～16）、`--transfer-workers`（1～2）调整。加 `--pull-rate 20971520` 可以把每项取回限制在约 20 MiB/s，默认 0 不限速。

### 管理历史和临时空间

```bash
labherd runs --history --project demo --state failed --limit 20 --offset 0
labherd runs --search baseline --node train --since 2026-01-01T00:00:00Z
labherd annotate ID --name baseline --note '学习率 0.0001'
labherd notifications
labherd notifications --read all
labherd rerun ID
labherd rerun ID --name low-lr -- python train.py --lr 0.00005
labherd clean ID
```

- 历史只列已确认的实验，包含运行中记录。按创建时间筛选，`--since` 含起点，`--before` 不含终点。搜索覆盖实验编号、实验名、项目名和备注。新建实验也可传 `run PROJECT --name NAME`。编辑名称或备注不改变冻结的运行参数。
- `rerun` 默认复用原实验的实际参数与目标，使用项目**当前源码和输入**，始终先生成新预览。覆盖命令时给出完整参数。确认前对比摘要和挂载，使用 `labherd run --confirm NEW_ID` 提交新实验。旧输出不变，原实验也不会停止。
- `clean ID` 仅预览已结束实验的可释放空间。核对后用 `labherd clean --confirm TASK_ID` 删除专属临时目录、工作副本和已退出容器。保留控制记录、日志、结果、共享快照、副本及原件。放在工作副本里且未写入输出目录的文件会随之删除。状态或目录身份无法核实时停止操作。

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
