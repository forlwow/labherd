import { Badge, Button, Group, Paper, Stack, Text, Title } from '@mantine/core';
import type { Catalog, Project } from '../../api/workspace';
import { isFinished, isPreview, type Run } from '../../api/runs';
import { RunStatus } from './RunDetails';
import type { RunDialogSelection } from './RunDialog';
import { pathConflict } from './projectConfig';
import { ActionHint } from './ActionHint';
import classes from './ProjectsPage.module.css';

interface Props {
  catalog?: Catalog;
  runs?: Run[];
  onHistory?: (projectID: string) => void;
  onRun: (dialog: RunDialogSelection) => void;
  onOpen: (dialog: { kind: 'copy' | 'archive' | 'edit'; project: Project }) => void;
  onStorage: (projectID: string) => void;
  onPrepare: (projectID: string) => void;
}

export function ProjectCards({ projects, ...props }: Props & { projects: Project[] }) {
  const groups = new Map<string, [Project, ...Project[]]>();
  for (const project of projects) {
    const group = groups.get(project.source_path);
    if (group) group.push(project);
    else groups.set(project.source_path, [project]);
  }
  return (
    <div className={classes.cards}>
      {Array.from(groups, ([source, [first, ...rest]]) => (
        <Paper key={source} withBorder radius="md" className={classes.card}>
          <ProjectCard {...props} project={first} />
          {rest.length > 0 && (
            <details className={classes.children}>
              <summary>同目录子项目（{rest.length}）</summary>
              {rest.map((p) => (
                <ProjectCard key={p.id} {...props} project={p} />
              ))}
            </details>
          )}
        </Paper>
      ))}
    </div>
  );
}

function ProjectCard({
  project: p,
  catalog,
  onOpen,
  runs,
  onRun,
  onPrepare,
  onStorage,
  onHistory,
}: Props & { project: Project }) {
  const environment = catalog?.environments.find((item) => item.id === p.environment_id);
  const dataset = catalog?.datasets.find((item) => item.id === p.dataset_id);
  const repair = p.archived && !!pathConflict(p.source_path, p.dataset_path, p.output_path);
  const target = p.target;
  const active = (runs ?? []).filter(
    (r) => r.work.project_id === p.id && !isFinished(r) && !isPreview(r),
  );
  return (
    <Stack component="article" p="md" gap="xs" className={classes.project}>
      <Group gap="xs" justify="space-between">
        <Title order={3} size="md">
          {p.name}
        </Title>
        {!p.archived && target && (
          <Group gap={4} className={classes.runActions}>
            <ActionHint text="预览源码差异，确认后把变更同步到目标机。不会启动训练、占卡或复制环境和数据集。">
              <Button size="xs" variant="light" onClick={() => onPrepare(p.id)}>
                同步代码
              </Button>
            </ActionHint>
            {runs && (
              <ActionHint text="选择显卡、磁盘与本次命令。预览后再确认复制哪些文件并启动训练，原件与旧结果保留。">
                <Button size="xs" onClick={() => onRun({ project: p })}>
                  运行实验
                </Button>
              </ActionHint>
            )}
          </Group>
        )}
      </Group>
      <Text ff="monospace" size="sm" c="dimmed" truncate title={p.source_path}>
        {p.source_path}
      </Text>
      {(p.environment || p.dataset_path) && (
        <Group gap={5}>
          {p.environment && (
            <Badge variant="light" tt="none" className={classes.env} title={p.environment}>
              Conda · {p.environment}
              {environment?.archived && '（已归档）'}
            </Badge>
          )}
          {p.dataset_path && (
            <Badge
              color="teal"
              variant="light"
              tt="none"
              className={classes.env}
              title={p.dataset_path}
            >
              数据集 · {dataset?.name || p.dataset_path}
              {dataset?.archived && '（已归档）'}
            </Badge>
          )}
        </Group>
      )}
      {target?.node_id && (
        <Text size="xs" c="dimmed" truncate title={target.node_id}>
          默认目标 · {target.node_id}
        </Text>
      )}
      {active.length > 0 && (
        <details className={classes.details}>
          <summary>进行中的实验（{active.length}）</summary>
          {active.map((run) => (
            <Group key={run.id} gap={6} mt="xs">
              <RunStatus run={run} />
              <Text size="xs">{run.work.target.node_id}</Text>
              <Button
                size="compact-xs"
                variant="subtle"
                onClick={() => onRun({ id: run.id, cancel: false, detail: !!onHistory })}
              >
                查看 #{run.id.slice(0, 8)}
              </Button>
            </Group>
          ))}
        </details>
      )}
      <details className={classes.details}>
        <summary>项目配置</summary>
        <dl>
          {[
            ['源码目录', p.source_path],
            [
              'Conda 环境',
              p.environment ? p.environment + (environment ? '（关联）' : '（手填）') : '',
            ],
            ['数据集目录', p.dataset_path],
            ['附加输入', p.input_paths?.join('\n') ?? ''],
            ['输出目录', p.output_path],
            ['启动命令', p.command],
            ...(target?.node_id
              ? [
                  ['目标节点', target.node_id],
                  ['代码目录', target.storage || '推荐磁盘'],
                  ['GPU', target.gpu_uuid || '推荐 GPU'],
                ]
              : []),
            ['更新时间', new Date(p.updated_at).toLocaleString('zh-CN')],
          ].map(([name, value]) => (
            <div key={name}>
              <dt>{name}</dt>
              <dd>{value || '未填写'}</dd>
            </div>
          ))}
        </dl>
      </details>
      <Group gap={4} className={classes.footer}>
        {onHistory && (
          <Button variant="light" size="xs" onClick={() => onHistory(p.id)}>
            实验历史
          </Button>
        )}
        {catalog && (
          <ActionHint text="按项目查看代码、环境、数据集和输出所在的服务器与磁盘，不传输文件。">
            <Button variant="light" size="xs" onClick={() => onStorage(p.id)}>
              查看分布
            </Button>
          </ActionHint>
        )}
        {!p.archived && (
          <Button variant="subtle" size="xs" onClick={() => onOpen({ kind: 'edit', project: p })}>
            编辑
          </Button>
        )}
        <ActionHint text="将源码路径、命令和可用资源关联填入新项目，清空输出目录。不会复制文件。">
          <Button variant="subtle" size="xs" onClick={() => onOpen({ kind: 'copy', project: p })}>
            复制配置
          </Button>
        </ActionHint>
        <ActionHint text="只改变项目在列表中的状态，保留资源关联和磁盘上的文件。">
          <Button
            variant="subtle"
            size="xs"
            color={p.archived ? 'blue' : 'gray'}
            ml="auto"
            onClick={() => onOpen({ kind: repair ? 'edit' : 'archive', project: p })}
          >
            {repair ? '修正并恢复' : p.archived ? '恢复' : '归档'}
          </Button>
        </ActionHint>
      </Group>
    </Stack>
  );
}
