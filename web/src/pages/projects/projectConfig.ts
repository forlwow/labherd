import {
  projectDraft,
  type Catalog,
  type Project,
  type ProjectDraft,
  type Resource,
  type ResourceKind,
  type Workspace,
} from '../../api/workspace';

function contains(parent: string, dir: string) {
  return !!parent && (parent === dir || dir.startsWith(parent + '/'));
}

export function pathConflict(source: string, data: string, output: string) {
  if (contains(output, source)) return '输出目录不能等于或包含源码目录';
  return datasetConflict(source, data, output);
}

export function datasetConflict(source: string, data: string, output: string) {
  if (contains(data, source)) return '数据集目录不能等于或包含源码目录';
  if (contains(data, output) || contains(output, data))
    return '数据集目录和输出目录不能相同或相互包含';
  return '';
}

export function copyDraft(project: Project, catalog?: Catalog): ProjectDraft {
  const draft = projectDraft(project);
  draft.name = Array.from(project.name).slice(0, 75).join('') + '（副本）';
  draft.output_path = '';
  draft.archived = false;
  draft.revision = 0;
  if (
    draft.environment_id &&
    !catalog?.environments.some((r) => r.id === draft.environment_id && !r.archived)
  )
    draft.environment_id = '';
  if (draft.dataset_id && !catalog?.datasets.some((r) => r.id === draft.dataset_id && !r.archived))
    draft.dataset_id = '';
  return draft;
}

export function withProject(workspace: Workspace, saved: Project): Workspace {
  const { projects, catalog } = workspace;
  if (projects.some((p) => p.id === saved.id && p.revision >= saved.revision)) return workspace;
  // A newer list may have arrived before the write response. Linked values
  // change independently of the project's revision.
  const item = {
    ...saved,
    environment:
      catalog?.environments.find((r) => r.id === saved.environment_id)?.name ?? saved.environment,
    dataset_path:
      catalog?.datasets.find((r) => r.id === saved.dataset_id)?.path ?? saved.dataset_path,
  };
  return { ...workspace, projects: [item, ...projects.filter((p) => p.id !== saved.id)] };
}

export function withResource(workspace: Workspace, kind: ResourceKind, item: Resource): Workspace {
  const catalog = workspace.catalog;
  if (!catalog) return workspace;
  const resources = catalog[kind];
  if (resources.some((r) => r.id === item.id && r.revision > item.revision)) return workspace;
  return {
    catalog: { ...catalog, [kind]: [item, ...resources.filter((r) => r.id !== item.id)] },
    projects: workspace.projects.map((project) => {
      if (kind === 'environments' && project.environment_id === item.id)
        return { ...project, environment: item.name };
      if (kind === 'datasets' && project.dataset_id === item.id)
        return { ...project, dataset_path: item.path ?? '' };
      return project;
    }),
  };
}
