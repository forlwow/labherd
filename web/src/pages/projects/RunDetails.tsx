import { Alert, Badge, Group, Paper, Stack, Text } from '@mantine/core';
import { displayCommand, isFinished, isPreview, RUN_STATES, type Run } from '../../api/runs';
import { kinds } from '../../api/storage';
import type { Node } from '../../api/types';
import { formatBytes, formatDuration, shortGpuModel } from '../../utils/format';
import { TaskProgress } from './TaskProgress';
import { TransferCacheSummary } from './TransferCacheField';
import classes from './ProjectsPage.module.css';

export function RunStatus({ run }: { run: Run }) {
  const canceling = run.cancel_requested && !isFinished(run);
  const color =
    canceling || run.state === 'unknown' || run.state === 'waiting'
      ? 'orange'
      : run.state === 'succeeded'
        ? 'teal'
        : run.state === 'failed'
          ? 'red'
          : run.state === 'canceled'
            ? 'gray'
            : 'blue';
  return (
    <Badge color={color} variant="light">
      {canceling ? '取消待核实' : RUN_STATES[run.state]}
    </Badge>
  );
}

export function RunTarget({ run, nodes }: { run: Run; nodes?: Node[] }) {
  const target = run.work.target;
  const gpu = nodes
    ?.find((n) => n.node_id === target.node_id)
    ?.gpus.find((g) => g.uuid === target.gpu_uuid);
  return (
    <Text size="sm" className={classes.wrap}>
      {target.node_id} · {gpu ? shortGpuModel(gpu.model) + ' #' + gpu.index : target.gpu_uuid}
    </Text>
  );
}

export function RunActivity({ run }: { run: Run }) {
  const active = !isFinished(run);
  const showProgress =
    ['inspecting', 'preparing', 'building', 'starting'].includes(run.state) &&
    !run.cancel_requested;
  return (
    <>
      {showProgress && run.progress && <TaskProgress progress={run.progress} />}
      {run.message && (
        <Text size="sm" c={run.state === 'failed' ? 'red' : undefined}>
          {run.message}
        </Text>
      )}
      {run.diagnosis && (
        <Text c={run.state === 'failed' ? 'red' : 'orange'} fw={600} size="sm">
          {run.state !== 'failed' && '日志提示 · '}
          {run.diagnosis.summary}
        </Text>
      )}
      {active && run.cancel_requested ? (
        <Text size="sm" c="orange">
          已请求取消，等待个人 Runner 核实是否停止。
        </Text>
      ) : run.state === 'unknown' ? (
        <Text size="sm" c="orange">
          无法核实容器状态。训练可能仍在运行，请勿重复提交。
        </Text>
      ) : run.state === 'waiting' ? (
        <Text size="sm" c="orange">
          等待指定显卡空闲。要换卡，请先取消，再重新提交。
        </Text>
      ) : null}
      <Group gap="xs">
        {run.started_at && (
          <Text size="xs">
            运行时长 {formatDuration(run.started_at, run.finished_at ?? run.updated_at)}
          </Text>
        )}
        {run.last_output_at && (
          <Text size="xs" c="dimmed">
            最近输出 {new Date(run.last_output_at).toLocaleString('zh-CN')}
          </Text>
        )}
        {run.exit_code != null && <Text size="xs">退出码 {run.exit_code}</Text>}
        <Text size="xs" c="dimmed">
          更新于 {new Date(run.updated_at).toLocaleString('zh-CN')}
        </Text>
      </Group>
    </>
  );
}

export function RunDetails({ run }: { run: Run }) {
  const { work, plan } = run;
  const { target } = work;
  const argv = plan?.argv ?? run.argv;
  const command = displayCommand(run);
  return (
    <Stack gap="xs" className={classes.wrap}>
      <Text size="xs" ff="monospace" c="dimmed">
        {run.id}
      </Text>
      <Text size="sm" fw={600}>
        本次启动命令
      </Text>
      <pre className={classes.command}>{command || '等待 Runner 解析'}</pre>
      {argv && (
        <details className={classes.details}>
          <summary>逐项查看参数（{argv.length}）</summary>
          <ol start={0} className={classes.names}>
            {argv.map((arg, i) => (
              <li key={i}>
                <code>{JSON.stringify(arg)}</code>
              </li>
            ))}
          </ol>
        </details>
      )}
      <Text size="sm">
        {run.hold ? '准备期间临时占用显存，验证算子和训练前释放。' : '准备期间不占用显存。'}
      </Text>
      {target.cache && <TransferCacheSummary cache={target.cache} />}
      {plan && (
        <>
          <Group gap="xs" justify="space-between" mt={4}>
            <Text size="sm" fw={600}>
              {isPreview(run) ? '文件准备清单' : '提交时的文件计划'}
            </Text>
            <Text size="sm" c="blue">
              预计传输 {formatBytes(plan.transfer_bytes)}
            </Text>
          </Group>
          <Paper withBorder radius="md" p="sm">
            <Stack gap={6}>
              <Group gap={6} justify="space-between">
                <Text size="sm" fw={500}>
                  代码 · 含配置与算子源码
                </Text>
                <Text size="xs" c={plan.code_transfer_bytes ? 'blue' : 'teal'}>
                  {plan.code_transfer_bytes
                    ? '同步 ' + formatBytes(plan.code_transfer_bytes)
                    : '无需传输代码'}
                </Text>
              </Group>
              <Text size="xs" ff="monospace">
                {work.source_path} → {target.node_id} · {target.storage}
              </Text>
              <Text size="xs" c="dimmed">
                快照 {formatBytes(plan.snapshot_bytes)} · 版本 {plan.digest.slice(0, 12)}
              </Text>
              {plan.inputs?.map((input) => (
                <Stack key={input.dest} gap={4} className={classes.location}>
                  <Group gap={6} justify="space-between">
                    <Text size="sm" fw={500}>
                      {kinds[input.from.kind]} · {input.from.name}
                    </Text>
                    <Text size="xs" c={input.copy ? 'blue' : 'teal'}>
                      {input.copy ? '复制' : '复用'} · {formatBytes(input.from.bytes)}
                    </Text>
                  </Group>
                  <Text size="xs" ff="monospace">
                    {input.from.node_id} · {input.from.path}
                    {input.copy && ' → ' + target.node_id + ' · ' + input.root}
                  </Text>
                  <Text size="xs" c="dimmed">
                    只读挂载到 {input.dest} · 版本 {input.content.slice(0, 12)}
                  </Text>
                </Stack>
              ))}
            </Stack>
          </Paper>
          {!!plan.shortfall_bytes && (
            <Alert color="orange">
              磁盘空间还差 {formatBytes(plan.shortfall_bytes)}，请修改选盘后重新预览。
            </Alert>
          )}
        </>
      )}
      <Text size="sm" fw={600}>
        独立输出目录
      </Text>
      <Text size="xs" ff="monospace">
        {run.output_path || plan?.output_path || (isFinished(run) ? '未返回输出位置' : '等待检查')}
      </Text>
      {work.output_path && (
        <Text size="xs" c="dimmed">
          容器内写入 {work.output_path}
        </Text>
      )}
      <details className={classes.details}>
        <summary>设备、版本与运行信息</summary>
        <dl>
          {[
            ['提交时间', new Date(run.created_at).toLocaleString('zh-CN')],
            ['开始时间', run.started_at && new Date(run.started_at).toLocaleString('zh-CN')],
            ['结束时间', run.finished_at && new Date(run.finished_at).toLocaleString('zh-CN')],
            ['显卡 UUID', target.gpu_uuid],
            ['Conda 环境', run.environment],
            ['镜像', plan?.image],
            ['镜像 ID', plan?.image_id],
            ['代码摘要', plan?.digest],
            ['快照 ID', plan?.snapshot_id],
            ['编译缓存所在目录', target.paths?.cache || target.storage],
            ['算子', run.operator],
            ['容器', run.container],
          ].map(
            ([label, value]) =>
              value && (
                <div key={label}>
                  <dt>{label}</dt>
                  <dd>{value}</dd>
                </div>
              ),
          )}
        </dl>
      </details>
    </Stack>
  );
}
