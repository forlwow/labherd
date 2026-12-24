import { NativeSelect, Text } from '@mantine/core';
import type { TransferCache } from '../../api/preparations';

const NAMES = {
  '': '磁盘接收',
  tmpfs: '内存接收，再写入磁盘',
  memory: '优先从内存启动',
};

const DESCRIPTIONS = {
  '': '在所选磁盘接收文件，校验通过后发布副本。大数据集建议用这个选项。',
  tmpfs: '优先在目标机的临时内存盘（tmpfs）接收，再写入所选磁盘并校验。内存不足时直接用所选磁盘。',
  memory:
    '环境和小数据集在内存中校验通过后即可只读挂载，后台继续落盘。内存不足时使用所选磁盘。输出和检查点始终写入磁盘。',
};

export function TransferCacheSummary({ cache }: { cache: TransferCache }) {
  return (
    <Text size="sm">
      接收偏好 · {NAMES[cache]}。{DESCRIPTIONS[cache]}
    </Text>
  );
}

export function TransferCacheField({
  value = '',
  onChange,
  disabled,
  canUseMemory,
}: {
  value?: TransferCache;
  onChange: (value: TransferCache) => void;
  disabled?: boolean;
  canUseMemory?: boolean;
}) {
  return (
    <NativeSelect
      label="文件接收方式"
      description={DESCRIPTIONS[value]}
      value={value}
      disabled={disabled}
      data={Object.entries(NAMES)
        .filter(([key]) => key !== 'memory' || canUseMemory)
        .map(([key, label]) => ({ value: key, label }))}
      onChange={(e) => onChange(e.currentTarget.value as TransferCache)}
    />
  );
}
