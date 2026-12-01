import { App as AntdApp } from 'antd';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { SecretRevealModal } from './SecretRevealModal';

describe('SecretRevealModal', () => {
  it('blocks closing until user checks the confirmation box', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    render(
      <AntdApp>
        <SecretRevealModal
          open
          title="MCP 令牌已创建"
          items={[{ label: 'Token Secret', value: 'mk_mcp_secret_123' }]}
          snippet={{ title: '客户端配置', language: 'json', content: '{"token":"mk_mcp_secret_123"}' }}
          onClose={onClose}
        />
      </AntdApp>,
    );

    const closeBtn = screen.getByRole('button', { name: '完成关闭' });
    expect(closeBtn).toBeDisabled();

    await user.click(screen.getByRole('checkbox'));
    expect(closeBtn).toBeEnabled();

    await user.click(closeBtn);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
