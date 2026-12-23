import { EXTRA_USES, type Candidate, type ExtraUse, type Target } from '../../api/preparations';
import type { Node } from '../../api/types';
import { formatBytes, shortGpuModel } from '../../utils/format';
import { GPU_LOAD_LABEL, gpuLoad } from '../../utils/usage';

export const EXTRAS = Object.keys(EXTRA_USES) as ExtraUse[];

export function targetChoices(
  target: Target,
  choices: Candidate[],
  nodes: Node[] | undefined,
  failed: boolean,
) {
  const candidate = choices.find((c) => c.node_id === target.node_id);
  const node = nodes?.find((n) => n.node_id === candidate?.node_id);
  const live = !failed && node?.status === 'online' && node.sample_status === 'fresh';
  const disks = (use: string) =>
    (candidate?.storage ?? [])
      .filter((d) => !d.uses?.length || d.uses.includes(use))
      .map((d) => {
        const disk = live ? node.host.disks.find((x) => x.mount_point === d.mount) : undefined;
        return {
          value: d.path,
          label: d.path + (disk ? ' · 盘剩余 ' + formatBytes(disk.available_bytes) : ''),
        };
      });
  const code = disks('code');
  const gpus = (node?.gpus ?? [])
    .filter((g) => g.uuid)
    .map((g) => {
      const load = live && node.processes_status === 'fresh' ? gpuLoad(g) : 'unknown';
      return {
        value: g.uuid,
        load,
        label:
          '#' +
          g.index +
          ' · ' +
          shortGpuModel(g.model) +
          ' · ' +
          GPU_LOAD_LABEL[load] +
          (live && g.memory_used_bytes !== null
            ? ' · 剩余 ' + formatBytes(g.memory_total_bytes - g.memory_used_bytes)
            : ''),
      };
    });
  const invalid =
    !candidate ||
    !live ||
    !code.length ||
    (!!target.storage && !code.some((d) => d.value === target.storage)) ||
    (!!target.gpu_uuid && !gpus.some((g) => g.value === target.gpu_uuid)) ||
    EXTRAS.some(
      (key) => target.paths?.[key] && !disks(key).some((d) => d.value === target.paths?.[key]),
    );
  const selected = gpus.find((g) => g.value === target.gpu_uuid);
  return { choices, candidate, live, disks, code, gpus, invalid, selected };
}
