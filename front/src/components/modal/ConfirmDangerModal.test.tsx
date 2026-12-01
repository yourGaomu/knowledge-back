import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { ConfirmDangerModal } from './ConfirmDangerModal';

describe('ConfirmDangerModal', () => {
  it('enforces required confirmation text and reason before allowing submission', async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();

    render(
      <ConfirmDangerModal
        open
        title="删除知识库"
        description="删除后不可恢复"
        requireText="员工制度库"
        requireReason
        onConfirm={onConfirm}
        onCancel={vi.fn()}
      />,
    );

    const okBtn = screen.getByRole('button', { name: /确\s*认/ });
    expect(okBtn).toBeDisabled();

    await user.type(screen.getByPlaceholderText('请输入 员工制度库'), '员工制度库');
    expect(okBtn).toBeDisabled();

    await user.type(screen.getByPlaceholderText('请填写操作原因，将记入审计日志'), '制度已废弃');
    expect(okBtn).toBeEnabled();

    await user.click(okBtn);
    expect(onConfirm).toHaveBeenCalledWith({ reason: '制度已废弃' });
  });
});
