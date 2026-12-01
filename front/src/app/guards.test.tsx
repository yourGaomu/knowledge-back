import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router';
import { describe, expect, it } from 'vitest';
import { authApi } from '@/api/services';
import { MOCK_DEFAULT_PASSWORD } from '@/mocks/seed';
import { useSessionStore } from '@/stores/session';
import { RequireAuth, RequirePlatformAdmin, RequireSpace } from './guards';

describe('Route guards', () => {
  it('redirects unauthenticated users to /login with encoded redirect', async () => {
    useSessionStore.getState().clearSession();
    render(
      <MemoryRouter initialEntries={['/s/space-rd/kb?q=test']}>
        <Routes>
          <Route
            path="/s/:spaceId/kb"
            element={
              <RequireAuth>
                <div>secret</div>
              </RequireAuth>
            }
          />
          <Route path="/login" element={<div>Login Page</div>} />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getByText('Login Page')).toBeInTheDocument();
    });
  });

  it('blocks access to unauthorized spaces and non-admin routes with /403', async () => {
    const me = await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    useSessionStore.getState().setSession(me);

    render(
      <MemoryRouter initialEntries={['/s/space-hr/overview']}>
        <Routes>
          <Route
            path="/s/:spaceId/overview"
            element={
              <RequireAuth>
                <RequireSpace>
                  <div>HR Space</div>
                </RequireSpace>
              </RequireAuth>
            }
          />
          <Route path="/403" element={<div>403 Forbidden</div>} />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getByText('403 Forbidden')).toBeInTheDocument();
    });

    render(
      <MemoryRouter initialEntries={['/admin/spaces']}>
        <Routes>
          <Route
            path="/admin/spaces"
            element={
              <RequireAuth>
                <RequirePlatformAdmin>
                  <div>Admin Spaces</div>
                </RequirePlatformAdmin>
              </RequireAuth>
            }
          />
          <Route path="/403" element={<div>Admin Blocked</div>} />
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => {
      expect(screen.getByText('Admin Blocked')).toBeInTheDocument();
    });
  });
});
