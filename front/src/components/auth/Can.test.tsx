import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router';
import { describe, expect, it } from 'vitest';
import { qk } from '@/api';
import { authApi } from '@/api/services';
import { HYBRID_CAPABILITIES } from '@/api/legacy/legacyMappers';
import { MOCK_DEFAULT_PASSWORD } from '@/mocks/seed';
import { useSessionStore } from '@/stores/session';
import { Can, DisabledWithTip } from './Can';

function renderWithSpace(ui: React.ReactNode, spaceId = 'space-rd') {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(qk.capabilities, HYBRID_CAPABILITIES);
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[`/s/${spaceId}/documents`]}>
        <Routes>
          <Route path="/s/:spaceId/documents" element={ui} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('Can and DisabledWithTip', () => {
  it('enforces both permission keys and feature flags', async () => {
    const me = await authApi.login({
      email: 'viewer@example.com',
      password: MOCK_DEFAULT_PASSWORD,
    });
    useSessionStore.getState().setSession(me);

    renderWithSpace(
      <div>
        <Can perm="doc.view" feature="upload">
          <button type="button">可查看文档</button>
        </Can>
        <Can perm="doc.withdraw" fallback={<span>无撤下权限</span>}>
          <button type="button">紧急撤下</button>
        </Can>
        <DisabledWithTip disabled reason="需要编辑者权限">
          <button type="button" disabled>
            禁用按钮
          </button>
        </DisabledWithTip>
      </div>,
    );

    expect(await screen.findByText('可查看文档')).toBeInTheDocument();
    expect(screen.queryByText('紧急撤下')).not.toBeInTheDocument();
    expect(screen.getByText('无撤下权限')).toBeInTheDocument();
    expect(screen.getByText('禁用按钮')).toBeDisabled();
  });
});
