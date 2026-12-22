# 个人工作区

监控默认免登录。启用工作区后，网页右上角会显示“登录”。普通账号在“我的项目”中管理自己的项目、Conda 环境和数据集。只读账号只能看监控。账号不会获得 Linux、SSH 或 Docker 权限。

**网页使用内网 HTTP，密码、会话和项目内容在传输中可能被窃听或篡改。** 仅向可信网段开放。请为网页单独设置密码，不要复用服务器密码，也不要在项目中保存令牌、私钥或其他凭据。

## 首次启用

只在 Controller 主机执行。先按[部署手册](../operations/deploy.md)安装支持工作区的 Controller 和配套网页。以下命令假定在完整仓库根目录，使用 Bash、Python 3、Docker Compose v2，已有 `deploy/compose/.env` 且其中填写了具体的镜像版本。只看监控可以跳过整节。Agent 无需升级或安装 PostgreSQL。

**第一步，准备数据库。** 以下配置命令只需运行一次。它保留镜像版本和已有监听参数，生成两个独立的随机密码，将 `.env` 权限设为 `600`。遇到已有的工作区密码或自定义 `COMPOSE_FILE` 时会停止。已经配置过的机器从 `cd deploy/compose` 继续。

```bash
./update.sh workspace-config
cd deploy/compose
docker compose config --quiet
docker compose pull postgres
docker compose up -d --wait postgres
docker compose run --rm --no-deps -T controller -workspace migrate
```

每步成功后再继续。额外的 [Compose 文件](../../deploy/compose/workspace.yaml)将 PostgreSQL 17 端口绑定到 `127.0.0.1:15432`。端口冲突时在 `.env` 中设置 `LABHERD_DB_PORT`。数据保存在命名卷 `workspace_data`。[PostgreSQL 官方镜像](https://hub.docker.com/_/postgres)仅在空卷上运行[初始化脚本](../../deploy/compose/init-workspace.sh)，为 Controller 创建普通数据库角色和专用 schema。已有卷请保留原密码，修改环境变量不会修改库内密码。

**第二步，创建首个账号。** 将 `researcher` 换成自己的网页用户名。终端输入一行独立密码，长度为 12～72 字节。密码通过标准输入传递。没有默认账号，也没有公开注册入口。

```bash
(
  set -euo pipefail
  IFS= read -r -s -p '网页密码 ' web_password
  printf '\n'
  printf '%s\n' "$web_password" | docker compose run --rm --no-deps -T controller \
    -workspace create-user -username researcher -role user
)
```

用户名区分大小写，长度为 1～48 个字符，可用英文字母、数字、下划线、点和短横线。首字符限字母、数字或下划线。需要只读账号时将角色改为 `viewer`。

**第三步，应用配置并验证。** 重建 Controller 会短暂中断监控。Agent 会自动重连。以下命令使用默认端口。

```bash
docker compose up -d --no-deps controller
curl -fsS --retry 5 --retry-connrefused http://127.0.0.1:8080/api/v1/workspace/session
curl -fsS http://127.0.0.1:8080/api/v1/nodes
../../update.sh workspace-check
```

匿名请求返回 `{"enabled":true,"user":null}` 只表示入口已启用。打开原监控页，确认设备重新上线。登录后新建一个项目并刷新页面，确认项目保留。退出后直接访问 `/projects` 应提示登录。

## 项目与可复用资源

例如，两个实验使用相同的 Conda 环境和训练图片，只需登记一次。

1. 打开“我的项目 → 环境”，新建环境并填写开发机上的 Conda 环境名，例如 `vision-cu12`。可在说明中记录 Python 和 PyTorch 版本。
2. 在“数据集”中新建一条记录，填写名称和目录，例如 `训练图片` 和 `/data/datasets/images`。
3. 在“项目”中新建或编辑项目。填写名称和源码目录，从下拉框选择环境和数据集，再保存。另一个项目可直接选择同一组资源。每个项目可选一个环境和一个数据集，两项均可留空。

也可以在项目编辑器中点“＋ 新建”。新资源保存后自动选中，项目草稿保留。即使随后取消项目编辑，已保存的资源仍可复用。

**草稿只在当前页面内存中。** 编辑项目、环境和数据集时，只有提交相应表单才会发送该表单的内容。浏览器离线或暂时无法确认会话时隐藏个人内容，重连并确认同一账号后可继续编辑，不会自动提交。取消、刷新、离开项目页、会话失效、权限被拒绝或切换账号都会丢弃草稿。

保存成功后若列表刷新失败，页面保留已确认的更改，可稍后重试刷新。提交过程中断线且未收到响应时，请先核实列表再决定是否重试。

项目、环境和数据集按卡片展示，宽屏三列、平板两列、手机一列。“使用中”和“已归档”分别按完全相同的源码目录分组。默认展示最近更新的项目，展开“同目录子项目”可独立编辑其他项目。分组仅用于展示，不合并配置、输出或资源关联。

使用项目卡片上的“复制配置”可预填新项目。副本保留源码目录、启动命令、手填值和仍可选的资源关联，清空输出目录及已归档的资源关联。请核对项目名称、输出目录和命令中的硬编码路径，再点“保存项目”。不会复制实际文件。

**修改前先看关联项目。** 展开资源卡片可查看关联项目，包括已归档的项目。更改环境名或数据集目录后，所有关联项目都会读到新值。只想修改一个项目时，在该项目中改选“手动填写，仅用于此项目”，会带入当前值，保存后独立维护。选“暂不设置”可清空该项。归档资源后，原有项目保留关联，其他项目须等资源恢复后才能选择它。每个账号下，同一类记录的名称须唯一，归档后仍保留名称。

目录按开发机上的 Linux 绝对路径填写，例如 `/data/projects/vision`，不要填写根目录、尾部斜杠或 `..`。实验配置、CUDA 算子源码和可选的预训练权重可放在源码目录中。实验结果和检查点使用同一输出目录。输出目录和单行启动命令可选。Controller 只登记信息，不读取或同步文件、安装环境或启动训练。

源码目录下可以有各自独立的 `datasets/` 和 `outputs/` 子目录。数据集和输出目录不能重合或相互包含，也不能等于或包含源码目录。更改共享数据集的路径时，所有关联项目都要满足这些条件，包括已归档的项目。检查只比较路径中的目录名，无法判断开发机上的符号链接或实际挂载。

旧的归档项目如果有目录冲突，可以点“修正并恢复”。修改路径后点“保存并恢复”，即可沿用原项目和已有的资源关联。

## 从网页准备代码

1. 在存放源码的开发机上按[个人 CLI 手册](cli.md#从开发机准备代码)配置节点和磁盘，登录同一账号并启动 `labherd runner --source /work/demo`。将路径换成项目中填写的真实目录。只有开发机保存 SSH 配置，监控 Agent 无需改动。
2. 打开“我的项目”，点“同步代码”。选择已授权节点、GPU 和代码目录，也可以让 Runner 推荐空闲卡和可用空间最大的候选目录。“分开选择其他存储位置”仅记录环境、数据集、编译缓存和输出的偏好。
3. 点“保存为默认目标”可让两端复用选择。只想临时更换目标就直接点“检查节点”或“预览同步”。同步窗口会刷新任务状态，关闭窗口不会取消已提交的任务。网页上的项目列表约每 15 秒刷新一次。
4. 检查实际目录、增删改明细、预计传输量和完整快照大小。点“开始同步”再点“确认同步”，由个人 Runner 把代码直接写入目标机。成功后在检查与同步记录或 `labherd jobs` 中查看快照路径。CLI 创建的预览也可在相同目标下确认，反向同样适用。

准备代码不占显存，不执行项目中的启动命令，也不安装环境或移动数据集。显示的 GPU 忙闲只代表采样时状态。Runner 离线时仍可查看项目和已有记录。任务失联后会标为失败，请核对目标再重试。详见 [Runner 设计](../adr/0012-personal-runner.md)。

## 查看分布和管理副本

1. 在开发机按 [CLI 手册](cli.md#盘点和管理副本)配置原件和候选目录。在“我的项目”里点“存储”或项目卡片上的“查看分布”。选择“盘点已授权位置”，即可按项目、类型、服务器和路径筛选。盘点不扫描整块磁盘。显示的是最近观察结果，机器不可达时先查看“未核实”的记录。
2. 代码原件用“同步代码”生成快照。项目的“附加只读输入”可填写多行文件或目录，随项目保存，并从代码同步中排除。首次同步旧项目建议检查 [忽略规则](cli.md#项目忽略规则)。环境、数据集、附加输入和输出需授权具体原件，之后可点“复制”选择目标服务器及磁盘。
3. 托管副本可单独复制、移动和清理。先看预览，核对项目名单和完整路径后确认。移动在新副本写完并读回校验通过后才清理旧副本。操作完成后刷新位置，保留项目引用和选盘偏好。清理当前快照会移除原目录的同步基准。失败或断线后先重新盘点，避免重复复制。
4. 如果要移除共享配置，在“环境”或“数据集”中选择“删除登记”。弹窗列出所有关联项目，包括归档项目。确认时一起清空对应选择与选盘偏好，并保留文件。其他同名手填项不变。关联项目有变更时需重新预览。保留的托管副本会显示“已解除登记”，仍可手动清理。

目前只管理文件，不自动重定位 Conda 环境、编译 CUDA 算子或提交训练。复制的是独立副本，不会自动跟随原件变化。

## 查看传输进度

项目、环境和数据集页显示个人 Runner 最近一次任务。同步窗口和存储页也会显示正在处理的任务。切换标签或关闭窗口不取消任务。项目卡片的“查看分布”按项目筛选，环境和数据集卡片的同名入口只展示该项资源。展开关联项目或位置可核对已归档项目、原件和副本。悬停或聚焦操作按钮可看说明，触屏上先打开窗口，确认前即可核对影响。

进度条只表示文件传输，代码按增量字节数，托管副本按完整文件字节并附文件数。校验、移动后的清理和重新盘点单列阶段。没有可靠总量时只显示阶段。未改动的代码可直接复用快照。等待“已完成”后再使用副本。失败时先核对来源、目标和最近盘点结果。

显示进度需要配套更新 Controller、网页和开发机 CLI，并在空闲时重启个人 Runner。无需新数据库迁移或升级监控 Agent。旧版 Runner 或 Controller 只能显示任务状态。短任务可能在首次进度心跳前完成。[个人跨机实验计划](../product/personal-experiments.md)列出了后续的训练进度和结果管理。

## 工作区检查

在部署机仓库根目录运行 `./update.sh workspace-check`。脚本核对入口状态、Compose 与运行容器的数据库配置，并在 Controller 容器内执行 `-workspace check`。直接运行二进制时使用 `./bin/labherd-controller -workspace check`，传入服务使用的数据库环境变量。

检查会核对迁移记录与读取所需的表和列，在一个独立事务内试写账号、会话、项目、环境、数据集、Runner 和准备任务，随后回滚。不会自动迁移或保存测试记录。试写只反映检查时的状态，无法保证后续写入或磁盘容量。

| 诊断结果 | 含义 |
|---|---|
| `disabled` | 未配置工作区，仅监控 |
| `ready` | 连接、迁移记录、读取所需列、试写和回滚通过 |
| `unavailable` | 无法访问数据库或检查超时 |
| `migration_required` | 缺少迁移、表或列，核对备份和版本后处理 |
| `write_failed` | 试写失败，检查磁盘空间、配额和权限 |

后面三种状态返回非零退出码。检查不会让正在运行的监控退出。通过 Compose 启用工作区时，升级 Controller 后自动检查，失败时保留已通过监控检查的版本，修复后单独重试。旧镜像可能没有检查命令，回退到只读版本时请一并核对 Compose 配置。

## 可选时限

**默认无需配置。** 新登录的网页和 CLI 会话、代码同步预览都不会因经过一段时间而失效。网页使用持久 Cookie，浏览器可能限制保存时长，清除网站数据后需重新登录。内网使用 HTTP 时，会话一旦泄露就可能被长期使用。共用设备用完请主动退出。

如需限时，在 `deploy/compose/.env` 中分别设置以下两项。直接启动 Controller 时使用同名环境变量。

```dotenv
LABHERD_SESSION_TTL=12h
LABHERD_PREVIEW_TTL=1h
```

每项都可独立配置。省略、留空或设为 `0` 表示不限时。正值使用整秒时长，如 `90m`、`24h` 或 `168h`。格式错误时工作区会停用并记录错误，匿名监控继续运行。修改后在 `deploy/compose` 目录执行 `docker compose up -d --no-deps controller`，切换期间监控会短暂中断。

- 登录时限只作用于新会话。旧版已签发的会话保留原期限。升级后想立即应用新设置，可在网页和 CLI 分别退出并重新登录。若要撤销全部旧会话，可重置密码。
- 预览时限按提交预览的时间计算，调整后对现有预览也生效。确认时仍需同一 Runner 实例、相同项目版本和目标。源码、基准快照或挂载改变时需重新预览。成功同步的预览不能重复使用。
- 单次准备任务默认不限时，可在开发机用 [Runner 参数](cli.md#从开发机准备代码) 单独设置。Runner 连续 30 秒没有心跳会被判为离线，防止失联实例一直占用任务。监控采样时效和网络请求超时保持原有规则。

## 账号维护

每个账号最多保留最近 8 个会话。退出只撤销当前会话。重置密码、停用或重新启用会撤销该账号所有会话，保留项目。在 `deploy/compose` 下，重置密码可复用建号命令，将 `create-user` 改为 `reset-password`，去掉 `-role user`。停用或启用时按需选一条执行。

```bash
docker compose run --rm --no-deps -T controller -workspace disable-user -username researcher
docker compose run --rm --no-deps -T controller -workspace enable-user -username researcher
```

## 备份和升级

在 `deploy/compose` 下备份到仓库外的可用磁盘。备份包含项目资料和密码摘要，排除已登录会话。将备份、`.env` 和 `.update-backup` 视为敏感文件。不要分享 `docker compose config` 的完整输出。

```bash
(
  set -euo pipefail
  umask 077
  backup="$HOME/labherd-$(date +%Y%m%d-%H%M%S).dump"
  docker compose exec -T postgres pg_dump -U postgres -d labherd \
    --exclude-table-data=workspace.sessions --exclude-table-data=workspace.runners -Fc > "$backup"
  docker compose exec -T postgres pg_restore -l < "$backup" >/dev/null
  printf '备份已写入 %s\n' "$backup"
)
```

恢复演练使用单独的空数据库，确保已创建 `workspace` 角色。使用 `pg_restore --exit-on-error` 恢复后核对项目和用户数、会话表为空。切换到新库时还需设置该库的角色搜索路径，参考初始化脚本。不要在生产卷上运行 `docker compose down -v` 或直接执行删除表的回退脚本。

日常升级沿用仓库根目录的 `./update.sh controller <版本>`。脚本只更新 Controller，不迁移数据库。已启用工作区的旧版本首次升级到可复用资源时，需要执行 [0002 迁移](../../migrations/0002_project_resources.up.sql)。原项目的手填环境名和数据集目录保持原样，不自动按名称或路径关联。需要复用时，在项目编辑器中选已有资源或用“＋ 新建”登记当前值，再保存项目。

从 rc.10 升级到支持个人 Runner 的版本需要 [0003 迁移](../../migrations/0003_personal_runner.up.sql) 和 [0004 存储迁移](../../migrations/0004_storage.up.sql)。一次运行迁移命令会依次应用所有缺失脚本。已有 rc.11 工作区只需补 0004。已有项目默认未选择目标。备份不保留会话和在线 Runner，代码快照和托管副本留在目标机，数据库备份只包含位置记录。恢复后应重新盘点。升级配套网页、Controller 和发起端 CLI，原监控 Agent 可沿用。

备份完成后，从仓库根目录执行以下命令。输入包含新迁移的已发布版本，使用该版本的 Controller 执行迁移，成功后再切换服务。首次启用时按上面的“首次启用”操作即可。

```bash
(
  set -euo pipefail
  read -r -p '目标 Controller 版本 ' target
  test -n "$target"
  cd deploy/compose
  LABHERD_VERSION="$target" docker compose pull controller
  LABHERD_VERSION="$target" docker compose run --rm --no-deps -T controller -workspace migrate
  cd ../..
  ./update.sh controller "$target"
)
```

重复迁移会跳过已应用的脚本。回退镜像不会撤销表结构变更。故障处理见[运行手册](../operations/runbook.md#个人工作区不可用)。

## 本机开发

直接运行二进制时，给维护命令和服务进程提供同一个 `LABHERD_DATABASE_URL`，指向独立开发库，数据库角色须能在目标 schema 中建表。使用 `./bin/labherd-controller -workspace migrate` 和上述账号参数，再正常启动 Controller。未提供连接串时只启用监控。设计依据见 [ADR 0011](../adr/0011-personal-workspace.md)。

本地 CI 在有 Docker 和已缓存的 `postgres:17-alpine` 时使用一次性数据库。运行 `LABHERD_REQUIRE_POSTGRES_TEST=1 make ci` 可要求必须执行数据库验收。测试不会连接部署库。
