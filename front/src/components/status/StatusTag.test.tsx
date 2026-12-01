import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { StatusTag } from './StatusTag';

describe('StatusTag', () => {
  it('renders stage name override when processing and hybrid pending message', () => {
    render(
      <div>
        <StatusTag kind="processing" value="processing" stage="ocr" progress={{ done: 5, total: 10 }} />
        <StatusTag kind="publish" value="pending" hybridPending />
        <StatusTag kind="sync" value="n/a" />
        <StatusTag kind="graph" value="budget_exceeded" />
      </div>,
    );

    expect(screen.getByText('OCR 识别')).toBeInTheDocument();
    expect(screen.getByText('已切片，待接入检索')).toBeInTheDocument();
    expect(screen.getByText('-')).toBeInTheDocument();
    expect(screen.getByText('超出预算')).toBeInTheDocument();
  });
});
