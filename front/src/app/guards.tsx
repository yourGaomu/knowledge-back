import { Spin } from 'antd';
import { useEffect, type ReactNode } from 'react';
import { Navigate, Outlet, useLocation, useParams } from 'react-router';
import type { Permission } from '@/api/types';
import ForbiddenPage from '@/features/system/pages/ForbiddenPage';
import { usePermission } from '@/hooks/usePermission';
import { useSessionStore } from '@/stores/session';

const LAST_SPACE_KEY = 'mk.lastSpaceId';

function FullScreenLoading() {
  return (
    <div
      style={{
        minHeight: '100vh',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
      }}
    >
      <Spin size="large" />
    </div>
  );
}

export function RequireAuth({ children }: { children?: ReactNode }) {
  const hydrated = useSessionStore((s) => s.hydrated);
  const user = useSessionStore((s) => s.user);
  const location = useLocation();

  if (!hydrated) {
    return <FullScreenLoading />;
  }
  if (!user) {
    const redirect = encodeURIComponent(`${location.pathname}${location.search}`);
    return <Navigate to={`/login?redirect=${redirect}`} replace />;
  }
  return children ? <>{children}</> : <Outlet />;
}

export function RequireSpace({ children }: { children?: ReactNode }) {
  const { spaceId } = useParams();
  const membership = useSessionStore((s) => s.getMembership(spaceId));

  useEffect(() => {
    if (membership && spaceId) {
      try {
        localStorage.setItem(LAST_SPACE_KEY, spaceId);
      } catch {
        // ignore
      }
    }
  }, [membership, spaceId]);

  if (!membership) {
    return <Navigate to="/403" replace />;
  }
  return children ? <>{children}</> : <Outlet />;
}

export function RequirePermission({
  perm,
  children,
}: {
  perm: Permission;
  children: ReactNode;
}) {
  const can = usePermission();
  if (!can(perm)) {
    return <ForbiddenPage />;
  }
  return <>{children}</>;
}

export function RequirePlatformAdmin({ children }: { children?: ReactNode }) {
  const user = useSessionStore((s) => s.user);
  if (user?.platform_role !== 'platform_admin') {
    return <Navigate to="/403" replace />;
  }
  return children ? <>{children}</> : <Outlet />;
}

export function RootSpaceRedirect() {
  const hydrated = useSessionStore((s) => s.hydrated);
  const user = useSessionStore((s) => s.user);
  const memberships = useSessionStore((s) => s.memberships);

  if (!hydrated) {
    return <FullScreenLoading />;
  }
  if (!user) {
    return <Navigate to="/login" replace />;
  }

  let savedSpaceId: string | null = null;
  try {
    savedSpaceId = localStorage.getItem(LAST_SPACE_KEY);
  } catch {
    savedSpaceId = null;
  }

  const preferred =
    (savedSpaceId && memberships.find((m) => m.space.id === savedSpaceId)) ??
    memberships[0];

  if (!preferred) {
    return <Navigate to="/no-space" replace />;
  }
  return <Navigate to={`/s/${preferred.space.id}/overview`} replace />;
}
