import { Alert, NativeSelect, SimpleGrid, Text } from '@mantine/core';
import { EXTRA_USES, type Target } from '../../api/preparations';
import { EXTRAS, type targetChoices } from './targetChoices';
import classes from './PreparationDialog.module.css';

function missing(value: string, values: string[]) {
  return value && !values.includes(value) ? [{ value, label: '不可用 · ' + value }] : [];
}

export function TargetFields({
  target,
  options,
  run,
  loading,
  onChange,
}: {
  target: Target;
  options: ReturnType<typeof targetChoices>;
  run?: boolean;
  loading: boolean;
  onChange: (value: Target) => void;
}) {
  const { choices, candidate, live, gpus, disks, code, invalid, selected } = options;
  return (
    <>
      <NativeSelect
        label="目标节点"
        value={target.node_id}
        data={[
          { value: '', label: '选择已授权节点' },
          ...choices.map((n) => ({ value: n.node_id, label: n.alias + ' · ' + n.node_id })),
          ...missing(
            target.node_id,
            choices.map((n) => n.node_id),
          ),
        ]}
        onChange={(e) =>
          onChange({
            node_id: e.currentTarget.value,
            storage: '',
            gpu_uuid: '',
            ...(run && target.cache && { cache: target.cache }),
          })
        }
      />
      {candidate && (
        <>
          <NativeSelect
            label="GPU"
            description={
              run
                ? '只使用指定显卡，空闲后启动。容器内为 cuda:0。'
                : '按 UUID 核对。同步不占卡，忙卡也可选。'
            }
            value={target.gpu_uuid}
            data={[
              { value: '', label: run ? '选择一张显卡' : '自动推荐空闲卡' },
              ...gpus.map(({ value, label }) => ({ value, label })),
              ...missing(
                target.gpu_uuid,
                gpus.map((g) => g.value),
              ),
            ]}
            onChange={(e) => onChange({ ...target, gpu_uuid: e.currentTarget.value })}
          />
          <NativeSelect
            label="代码存储目录"
            description="只列出已授权的目录。手动选择后不会自动换盘。"
            value={target.storage}
            data={[
              { value: '', label: run ? '选择已授权目录' : '自动推荐 · 按扣除预留后的空间' },
              ...code,
              ...missing(
                target.storage,
                code.map((d) => d.value),
              ),
            ]}
            onChange={(e) => onChange({ ...target, storage: e.currentTarget.value })}
          />
          <details className={classes.details}>
            <summary>分开选择其他存储位置</summary>
            <Text size="xs" c="dimmed" my="xs">
              {run
                ? '按用途选择已授权目录。需要复制的文件和实际位置会在预览中列出。'
                : '仅保存偏好。本次只同步代码，环境、数据集和输出不会移动。'}
            </Text>
            <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="xs">
              {EXTRAS.map((key) => {
                const options = disks(key);
                const current = target.paths?.[key] ?? '';
                return (
                  <NativeSelect
                    key={key}
                    label={EXTRA_USES[key]}
                    value={current}
                    data={[
                      { value: '', label: '默认' },
                      ...options,
                      ...missing(
                        current,
                        options.map((d) => d.value),
                      ),
                    ]}
                    onChange={(e) => {
                      const paths = { ...target.paths };
                      if (e.currentTarget.value) paths[key] = e.currentTarget.value;
                      else delete paths[key];
                      onChange({ ...target, paths });
                    }}
                  />
                );
              })}
            </SimpleGrid>
          </details>
          {invalid && !loading && (
            <Alert color="orange">
              {!live
                ? '节点离线或监控已过期，等待新采样。'
                : '所选 GPU 或目录不可用，请核对本机授权或重新选择。'}
            </Alert>
          )}
          {run && !invalid && selected && selected.load !== 'free' && (
            <Alert color="orange">
              {selected.load === 'unknown'
                ? '所选卡的进程或负载未核实，等待新采样。'
                : '所选卡已有占用。确认后自动等待同一张卡空闲，不换卡或停止其他进程。'}
            </Alert>
          )}
        </>
      )}
    </>
  );
}
