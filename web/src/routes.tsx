import type { RouteObject } from 'react-router';
import { Layout } from './components/Layout';
import { NodeDetailPage } from './pages/node-detail/NodeDetailPage';
import { NodeListPage } from './pages/node-list/NodeListPage';
import { NotFoundPage } from './pages/not-found/NotFoundPage';

export const routes: RouteObject[] = [
  {
    element: <Layout />,
    children: [
      { index: true, element: <NodeListPage /> },
      { path: 'nodes/:nodeID', element: <NodeDetailPage /> },
      {
        path: 'projects',
        lazy: async () => {
          const { ProjectsPage } = await import('./pages/projects/ProjectsPage');
          return { Component: ProjectsPage };
        },
      },
      {
        path: 'account',
        lazy: async () => {
          const { AccountPage } = await import('./pages/account/AccountPage');
          return { Component: AccountPage };
        },
      },
      { path: '*', element: <NotFoundPage /> },
    ],
  },
];
