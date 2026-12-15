import { Switch } from '@mantine/core';
import { LIGHT_PROCESS_MIB, LIGHT_PROCESS_PERCENT } from '../utils/usage';

export function ProcessFilter({
  checked,
  onChange,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <Switch
      label="隐藏轻量进程"
      description={`显存 ≤ ${LIGHT_PROCESS_MIB} MiB 且 SM 利用率 < ${LIGHT_PROCESS_PERCENT}%。缺少 SM 数据时，纯图形进程只看显存，其他进程参考整卡利用率。仅影响显示。`}
      checked={checked}
      onChange={(event) => onChange(event.currentTarget.checked)}
    />
  );
}
