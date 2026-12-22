import { Tooltip } from '@mantine/core';
import type { ReactElement } from 'react';

export function ActionHint({ text, children }: { text: string; children: ReactElement }) {
  return (
    <Tooltip
      label={text}
      withArrow
      multiline
      w={246}
      openDelay={200}
      events={{ hover: true, focus: true, touch: false }}
    >
      {children}
    </Tooltip>
  );
}
