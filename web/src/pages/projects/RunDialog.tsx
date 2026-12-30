import {
  Alert,
  Button,
  Checkbox,
  Group,
  Modal,
  Stack,
  Text,
  Textarea,
  TextInput,
} from '@mantine/core';
import { useState } from 'react';
import type { Target } from '../../api/preparations';
import {
  displayCommand,
  isFinished,
  isPreview,
  previewRun,
  updateRun,
  type Run,
} from '../../api/runs';
import type { RunsQuery } from '../../api/useRuns';
import { useNodeList } from '../../api/useNodeList';
import { workspaceError, type Project } from '../../api/workspace';
import { ActionHint } from './ActionHint';
import { RunActivity, RunDetails, RunStatus, RunTarget } from './RunDetails';
import { TargetFields } from './TargetFields';
import { TransferCacheField } from './TransferCacheField';
import { targetChoices } from './targetChoices';
import classes from './ProjectsPage.module.css';

export type RunDialogSelection =
  | { project: Project; previous?: Run }
  | { id: string; detail?: boolean; tasks?: boolean; cancel: boolean; previewOnly?: boolean };

interface Props {
  selection: RunDialogSelection;
  projects: Project[];
  userID: string;
  locked: boolean;
  query: RunsQuery;
  onError: (e: unknown) => void;
  onClose: () => void;
  onSubmitted: () => void;
}

export function RunDialog({
  selection,
  projects,
  userID,
  locked,
  query,
  onError,
  onClose,
  onSubmitted,
}: Props) {
  // Keep the draft and its initial revision together across brief disconnects.
  const project = 'project' in selection ? selection.project : undefined;
  const prior = 'previous' in selection ? selection.previous : undefined;
  const original = prior ? displayCommand(prior) : (project?.command ?? '');
  const [runName, setRunName] = useState(prior?.name ?? '');
  const [target, setTarget] = useState<Target>(
    prior?.work.target ?? project?.target ?? { node_id: '', storage: '', gpu_uuid: '' },
  );
  const [command, setCommand] = useState(original);
  const [hold, setHold] = useState(false);
  const [id, setID] = useState('id' in selection ? selection.id : '');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const nodes = useNodeList();
  if (locked) return null;

  const cancel = 'cancel' in selection && selection.cancel;
  const previewOnly = 'previewOnly' in selection && selection.previewOnly;
  const runner = query.data?.runner;
  const run = query.data?.runs.find((r) => r.id === id);
  const current = projects.find((p) => p.id === (run?.work.project_id ?? project?.id));
  const name = run?.work.project_name ?? project?.name;
  const stale =
    !current ||
    current.archived ||
    current.revision !== (run?.work.revision ?? project?.revision) ||
    current.dataset_path !== (run?.work.dataset_path ?? project?.dataset_path) ||
    current.environment !== (run ? (run.environment ?? '') : project?.environment);
  const chosen = run?.work.target ?? target;
  const options = targetChoices(
    chosen,
    runner?.nodes ?? [],
    nodes.data,
    nodes.isError || nodes.isStale,
  );
  const alreadyConfirmed = previewOnly && run && !isPreview(run) && !isFinished(run);
  const disabled = busy || query.isError || !query.data || alreadyConfirmed;
  const originalArgs = command === original ? (prior?.plan?.argv ?? prior?.argv) : undefined;
  const invalidCommand = /[\r\n]/.test(command) || (!originalArgs && command.length > 2048);
  const unavailable = options.invalid || !options.selected || options.selected.load === 'unknown';
  const isCacheUnavailable = !!chosen.cache && !runner?.transfers;
  const cannotStart =
    disabled || !runner?.execution || stale || unavailable || !chosen.storage || isCacheUnavailable;
  const hasPlan = run?.state === 'ready' && run.plan && !run.plan.shortfall_bytes;
  const title = cancel ? '取消实验' : id ? '核对实验' : '运行实验';
  const reviewing = !cancel && (!id || (run && isPreview(run)));
  async function handlePreview() {
    if (!project || cannotStart || invalidCommand || !command.trim()) return;
    setBusy(true);
    setError('');
    try {
      const preview = await previewRun(userID, {
        project_id: project.id,
        revision: project.revision,
        target,
        ...(originalArgs ? { argv: originalArgs } : { command }),
        ...(runName.trim() && { name: runName.trim() }),
        hold,
      });
      query.remember(preview);
      setID(preview.id);
    } catch (e) {
      setError(workspaceError(e));
      onError(e);
      void query.refetch();
    } finally {
      setBusy(false);
    }
  }
  async function handleAction(action: 'confirm' | 'cancel', edit = false) {
    if (disabled || !run || run.cancel_requested || isFinished(run)) return;
    if (action === 'confirm' && (cannotStart || !hasPlan)) return;
    setBusy(true);
    setError('');
    try {
      const result = await updateRun(userID, run.id, action, edit || previewOnly);
      query.remember(result);
      if (edit && result.state === 'canceled') setID('');
      else onSubmitted();
    } catch (e) {
      setError(workspaceError(e) + '。请先核对同一编号的最新状态。');
      onError(e);
      void query.refetch();
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      opened
      size="lg"
      closeOnClickOutside={false}
      closeOnEscape={!busy}
      onClose={() => {
        if (!busy) onClose();
      }}
      closeButtonProps={{ 'aria-label': '关闭实验窗口', disabled: busy }}
      title={
        <Text span fw={650} size="lg" className={classes.wrap}>
          {title}
          {name && ' · ' + name}
        </Text>
      }
    >
      <Stack gap="sm" className={classes.wrap}>
        {query.data === null ? (
          <Alert color="orange">当前 Controller 不支持实验，请先核对版本。</Alert>
        ) : query.isError ? (
          <Alert color="orange">实验状态刷新失败，正在重试。请先核对状态再操作。</Alert>
        ) : (
          reviewing &&
          !runner?.execution && (
            <Alert
              color="orange"
              title={runner ? '个人 Runner 尚未授权执行实验' : '个人 Runner 离线'}
            >
              在开发机用新版 <code>labherd runner --execute --source 项目绝对路径</code> 启动个人
              Runner。已有实例请先等准备任务完成再重启。
            </Alert>
          )
        )}
        {reviewing && stale && (
          <Alert color="orange">项目或关联资源已更改，请返回项目页核对后重新预览。</Alert>
        )}
        {reviewing && isCacheUnavailable && (
          <Alert color="orange">
            当前 Runner 不支持此接收方式，请升级个人 Runner 或改用磁盘接收后重新预览。
            {!id && (
              <Button
                size="xs"
                variant="light"
                disabled={busy}
                onClick={() => setTarget({ ...target, cache: undefined })}
              >
                改用磁盘接收
              </Button>
            )}
          </Alert>
        )}
        {!id && project && (
          <>
            <Text size="sm">
              预览会核对 {project.source_path}{' '}
              和目标机上的文件。确认后才复制缺少的内容并启动训练，保留原件和旧输出。
            </Text>
            {prior && (
              <Alert>
                复用 #{prior.id.slice(0, 8)}{' '}
                的命令与目标，按当前项目重新核对源码和输入。确认后使用新编号和独立输出。
              </Alert>
            )}
            <fieldset className={classes.runTarget} disabled={busy}>
              <Stack gap="sm">
                {runner && (
                  <TargetFields
                    run
                    target={target}
                    options={options}
                    loading={nodes.isPending}
                    onChange={setTarget}
                  />
                )}
                {runner?.transfers && (
                  <TransferCacheField
                    canUseMemory
                    value={target.cache}
                    onChange={(cache) => setTarget({ ...target, cache: cache || undefined })}
                  />
                )}
                {query.data?.results && (
                  <TextInput
                    label="实验名称"
                    maxLength={80}
                    placeholder="可选，如 baseline"
                    value={runName}
                    onChange={(e) => setRunName(e.currentTarget.value)}
                  />
                )}
                <Textarea
                  label="本次启动命令"
                  rows={3}
                  maxLength={2048}
                  description="整条替换，仅本次生效。用引号保留空格，不展开变量或重定向。请勿填写密码或令牌。"
                  error={
                    invalidCommand ? '请用一行填写完整命令，修改后不超过 2048 字。' : undefined
                  }
                  value={command}
                  onChange={(e) => setCommand(e.currentTarget.value)}
                  placeholder="python train.py --lr 0.0001"
                  spellCheck={false}
                />
                <Checkbox
                  checked={hold}
                  onChange={(e) => setHold(e.currentTarget.checked)}
                  label="准备期间临时占用显存"
                  description="仅在确认后尝试占位，验证和训练前释放。不能保证独占。"
                />
              </Stack>
            </fieldset>
            <Group justify="flex-end">
              <ActionHint text="仅检查文件、版本和空间。不会复制文件、占用显存或运行训练。">
                <Button
                  loading={busy}
                  disabled={cannotStart || invalidCommand || !command.trim()}
                  onClick={() => void handlePreview()}
                >
                  预览运行
                </Button>
              </ActionHint>
            </Group>
          </>
        )}
        {id && !run && query.data && !query.isError && (
          <Alert color="orange">实验状态暂不可用，请返回实验页核对。</Alert>
        )}
        {run && (
          <>
            <Group justify="space-between" gap="xs">
              <RunTarget run={run} nodes={nodes.data} />
              <RunStatus run={run} />
            </Group>
            <RunActivity run={run} />
            {cancel ? (
              <Stack gap="xs">
                <Text ff="monospace" size="xs">
                  {run.id}
                </Text>
                {!isFinished(run) && !run.cancel_requested && (
                  <Alert color="orange">
                    {alreadyConfirmed ? (
                      '本次预览已在其他终端确认。请返回实验页重新核对，当前操作不会停止它。'
                    ) : isPreview(run) ? (
                      '只撤销这个编号的预览，不会停止已经确认的实验。'
                    ) : (
                      <>
                        只停止这个编号对应的准备、占位或训练容器。保留已写入的输出、原件和完整副本。
                        {!runner?.execution &&
                          '当前执行端离线，已提交的训练需等 Runner 重连后核实。'}
                      </>
                    )}
                  </Alert>
                )}
              </Stack>
            ) : (
              <>
                {run.name && (
                  <Text size="sm" fw={600}>
                    {run.name}
                  </Text>
                )}
                {prior?.plan &&
                  run.plan &&
                  (prior.plan.digest !== run.plan.digest ||
                    prior.plan.image_id !== run.plan.image_id ||
                    JSON.stringify(prior.plan.inputs?.map((x) => x.content)) !==
                      JSON.stringify(run.plan.inputs?.map((x) => x.content))) && (
                    <Alert color="orange">本次代码、镜像或输入版本与原实验不同，请重新核对。</Alert>
                  )}
                <RunDetails run={run} />
                {run.state === 'inspecting' && (
                  <Text role="status" size="sm">
                    正在检查文件与空间，关闭窗口后可在「实验」页查看和确认。
                  </Text>
                )}
                {hasPlan && !run.cancel_requested && (
                  <Alert color="blue">
                    确认后按清单准备文件，使用独立工作目录和输出目录，原件与已有结果保留。关闭网页后训练继续。
                  </Alert>
                )}
                {hasPlan &&
                  runner?.execution &&
                  !nodes.isPending &&
                  (unavailable ? (
                    <Alert color="orange">
                      所选 GPU 或目录当前不可用。请等待有效采样，或重新选择目标。
                    </Alert>
                  ) : (
                    options.selected?.load !== 'free' && (
                      <Alert color="orange">
                        所选卡已有占用。确认后自动等待同一张卡空闲，不换卡或停止其他进程。
                      </Alert>
                    )
                  ))}
              </>
            )}
            <Group justify="flex-end" gap="xs">
              <Button variant="default" disabled={busy} onClick={onClose}>
                {cancel ? '返回' : '关闭'}
              </Button>
              {!cancel && project && isPreview(run) && !run.cancel_requested && (
                <ActionHint text="撤销此预览，保留当前窗口的命令与选择。不会停止已经确认的实验。">
                  <Button
                    variant="light"
                    disabled={disabled}
                    onClick={() => void handleAction('cancel', true)}
                  >
                    撤销预览并修改
                  </Button>
                </ActionHint>
              )}
              {project && isFinished(run) && !stale && (
                <Button
                  variant="light"
                  disabled={busy}
                  onClick={() => {
                    setError('');
                    setID('');
                  }}
                >
                  返回修改
                </Button>
              )}
              {cancel && !isFinished(run) && !run.cancel_requested && (
                <Button
                  color="red"
                  disabled={disabled}
                  loading={busy}
                  onClick={() => void handleAction('cancel')}
                >
                  确认取消
                </Button>
              )}
              {!cancel && hasPlan && !run.cancel_requested && (
                <Button
                  loading={busy}
                  disabled={cannotStart}
                  onClick={() => void handleAction('confirm')}
                >
                  确认运行
                </Button>
              )}
            </Group>
          </>
        )}
        {error && <Alert color="red">{error}</Alert>}
      </Stack>
    </Modal>
  );
}
