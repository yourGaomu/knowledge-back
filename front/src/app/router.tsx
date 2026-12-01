import { Spin } from 'antd';
import { Suspense, lazy, type ReactNode } from 'react';
import { Navigate, createBrowserRouter } from 'react-router';
import ForbiddenPage from '@/features/system/pages/ForbiddenPage';
import { RouteErrorBoundary } from '@/features/system/pages/RouteErrorBoundary';
import {
  RequireAuth,
  RequirePermission,
  RequirePlatformAdmin,
  RequireSpace,
  RootSpaceRedirect,
} from './guards';
import { AppShell } from './layouts/AppShell';
import { AuthLayout } from './layouts/AuthLayout';
import { KbLayout } from './layouts/KbLayout';

const LandingPage = lazy(() => import('@/features/landing/pages/LandingPage'));
const LoginPage = lazy(() => import('@/features/auth/pages/LoginPage'));
const AcceptInvitePage = lazy(() => import('@/features/auth/pages/AcceptInvitePage'));
const ForgotPasswordPage = lazy(() => import('@/features/auth/pages/ForgotPasswordPage'));
const ResetPasswordPage = lazy(() => import('@/features/auth/pages/ResetPasswordPage'));
const NoSpacePage = lazy(() => import('@/features/system/pages/NoSpacePage'));
const NotFoundPage = lazy(() => import('@/features/system/pages/NotFoundPage'));
const ProfilePage = lazy(() => import('@/features/profile/pages/ProfilePage'));
const SpaceOverviewPage = lazy(() => import('@/features/spaces/pages/SpaceOverviewPage'));
const SpaceSettingsPage = lazy(() => import('@/features/spaces/pages/SpaceSettingsPage'));
const KbListPage = lazy(() => import('@/features/knowledge-bases/pages/KbListPage'));
const KbOverviewPage = lazy(() => import('@/features/knowledge-bases/pages/KbOverviewPage'));
const KbAccessPage = lazy(() => import('@/features/knowledge-bases/pages/KbAccessPage'));
const KbSettingsPage = lazy(() => import('@/features/knowledge-bases/pages/KbSettingsPage'));
const DocumentListPage = lazy(() => import('@/features/documents/pages/DocumentListPage'));
const DocumentDetailPage = lazy(() => import('@/features/documents/pages/DocumentDetailPage'));
const BatchListPage = lazy(() => import('@/features/batches/pages/BatchListPage'));
const BatchDetailPage = lazy(() => import('@/features/batches/pages/BatchDetailPage'));
const SearchDebugPage = lazy(() => import('@/features/search/pages/SearchDebugPage'));
const GraphPage = lazy(() => import('@/features/graph/pages/GraphPage'));
const EntityDetailPage = lazy(() => import('@/features/graph/pages/EntityDetailPage'));
const MetadataSchemaPage = lazy(
  () => import('@/features/metadata-schema/pages/MetadataSchemaPage'),
);
const MembersPage = lazy(() => import('@/features/members/pages/MembersPage'));
const McpTokensPage = lazy(() => import('@/features/mcp-tokens/pages/McpTokensPage'));
const ModelsPage = lazy(() => import('@/features/models/pages/ModelsPage'));
const SpaceAuditPage = lazy(() => import('@/features/audit/pages/SpaceAuditPage'));
const AdminSpacesPage = lazy(() => import('@/features/platform/pages/AdminSpacesPage'));
const AdminUsersPage = lazy(() => import('@/features/platform/pages/AdminUsersPage'));
const AdminEndpointsPage = lazy(() => import('@/features/platform/pages/AdminEndpointsPage'));
const AdminRuntimeConfigPage = lazy(() => import('@/features/platform/pages/AdminRuntimeConfigPage'));
const AdminHealthPage = lazy(() => import('@/features/health/pages/AdminHealthPage'));
const AdminAuditPage = lazy(() => import('@/features/platform/pages/AdminAuditPage'));

function withSuspense(node: ReactNode) {
  return (
    <Suspense
      fallback={
        <div style={{ padding: 48, textAlign: 'center' }}>
          <Spin />
        </div>
      }
    >
      {node}
    </Suspense>
  );
}

export function createAppRouter() {
  return createBrowserRouter([
    {
      path: '/',
      element: withSuspense(<LandingPage />),
      errorElement: <RouteErrorBoundary />,
    },
    {
      path: '/workspace',
      element: <RootSpaceRedirect />,
      errorElement: <RouteErrorBoundary />,
    },
    {
      element: <AuthLayout redirectAuthenticated />,
      errorElement: <RouteErrorBoundary />,
      children: [
        {
          path: '/login',
          element: withSuspense(<LoginPage />),
        },
      ],
    },
    {
      element: <AuthLayout />,
      errorElement: <RouteErrorBoundary />,
      children: [
        {
          path: '/invite/:token',
          element: withSuspense(<AcceptInvitePage />),
        },
        {
          path: '/forgot-password',
          element: withSuspense(<ForgotPasswordPage />),
        },
        {
          path: '/reset-password',
          element: withSuspense(<ResetPasswordPage />),
        },
      ],
    },
    {
      path: '/no-space',
      element: <RequireAuth>{withSuspense(<NoSpacePage />)}</RequireAuth>,
      errorElement: <RouteErrorBoundary />,
    },
    {
      path: '/me',
      element: (
        <RequireAuth>
          <AppShell />
        </RequireAuth>
      ),
      errorElement: <RouteErrorBoundary />,
      children: [{ index: true, element: withSuspense(<ProfilePage />) }],
    },
    {
      path: '/s/:spaceId',
      element: (
        <RequireAuth>
          <RequireSpace>
            <AppShell />
          </RequireSpace>
        </RequireAuth>
      ),
      errorElement: <RouteErrorBoundary />,
      children: [
        { index: true, element: <Navigate to="overview" replace /> },
        {
          path: 'overview',
          element: (
            <RequirePermission perm="space.view">
              {withSuspense(<SpaceOverviewPage />)}
            </RequirePermission>
          ),
        },
        {
          path: 'kb',
          element: (
            <RequirePermission perm="kb.view">{withSuspense(<KbListPage />)}</RequirePermission>
          ),
        },
        {
          path: 'kb/:kbId',
          element: <KbLayout />,
          children: [
            { index: true, element: <Navigate to="overview" replace /> },
            {
              path: 'overview',
              element: withSuspense(<KbOverviewPage />),
            },
            {
              path: 'documents',
              element: withSuspense(<DocumentListPage />),
            },
            {
              path: 'documents/:docId',
              element: withSuspense(<DocumentDetailPage />),
            },
            {
              path: 'batches',
              element: (
                <RequirePermission perm="batch.view">
                  {withSuspense(<BatchListPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'batches/:batchId',
              element: (
                <RequirePermission perm="batch.view">
                  {withSuspense(<BatchDetailPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'search',
              element: (
                <RequirePermission perm="search.debug">
                  {withSuspense(<SearchDebugPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'graph',
              element: (
                <RequirePermission perm="graph.view">
                  {withSuspense(<GraphPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'graph/entities/:entityId',
              element: (
                <RequirePermission perm="graph.view">
                  {withSuspense(<EntityDetailPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'schema',
              element: withSuspense(<MetadataSchemaPage />),
            },
            {
              path: 'access',
              element: (
                <RequirePermission perm="kb.manage_access">
                  {withSuspense(<KbAccessPage />)}
                </RequirePermission>
              ),
            },
            {
              path: 'settings',
              element: (
                <RequirePermission perm="kb.update_settings">
                  {withSuspense(<KbSettingsPage />)}
                </RequirePermission>
              ),
            },
          ],
        },
        {
          path: 'search',
          element: (
            <RequirePermission perm="search.debug">
              {withSuspense(<SearchDebugPage />)}
            </RequirePermission>
          ),
        },
        {
          path: 'members',
          element: (
            <RequirePermission perm="member.view">
              {withSuspense(<MembersPage />)}
            </RequirePermission>
          ),
        },
        {
          path: 'mcp-tokens',
          element: (
            <RequirePermission perm="mcp.self_manage">
              {withSuspense(<McpTokensPage />)}
            </RequirePermission>
          ),
        },
        {
          path: 'models',
          element: (
            <RequirePermission perm="model.view">{withSuspense(<ModelsPage />)}</RequirePermission>
          ),
        },
        {
          path: 'audit',
          element: (
            <RequirePermission perm="audit.view">
              {withSuspense(<SpaceAuditPage />)}
            </RequirePermission>
          ),
        },
        {
          path: 'settings',
          element: (
            <RequirePermission perm="space.update">
              {withSuspense(<SpaceSettingsPage />)}
            </RequirePermission>
          ),
        },
      ],
    },
    {
      path: '/admin',
      element: (
        <RequireAuth>
          <RequirePlatformAdmin>
            <AppShell />
          </RequirePlatformAdmin>
        </RequireAuth>
      ),
      errorElement: <RouteErrorBoundary />,
      children: [
        { index: true, element: <Navigate to="spaces" replace /> },
        {
          path: 'spaces',
          element: withSuspense(<AdminSpacesPage />),
        },
        {
          path: 'users',
          element: withSuspense(<AdminUsersPage />),
        },
        {
          path: 'endpoints',
          element: withSuspense(<AdminEndpointsPage />),
        },
        {
          path: 'runtime-config',
          element: withSuspense(<AdminRuntimeConfigPage />),
        },
        {
          path: 'health',
          element: withSuspense(<AdminHealthPage />),
        },
        {
          path: 'audit',
          element: withSuspense(<AdminAuditPage />),
        },
      ],
    },
    {
      path: '/403',
      element: <ForbiddenPage />,
    },
    {
      path: '*',
      element: withSuspense(<NotFoundPage />),
    },
  ]);
}
