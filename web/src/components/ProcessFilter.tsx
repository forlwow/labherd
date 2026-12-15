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
      description={`显存 ≤ ${LIGHT_PROCESS_MIB} MiB 且利用率 < ${LIGHT_PROCESS_PERCENT}%。缺少进程利用率时参考整卡，不影响空闲判定`}
      checked={checked}
      onChange={(event) => onChange(event.currentTarget.checked)}
    />
  );
}
