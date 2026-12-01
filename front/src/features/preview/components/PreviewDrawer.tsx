import { DownloadOutlined, ExpandOutlined } from '@ant-design/icons';
import { useQuery } from '@tanstack/react-query';
import {
  Alert,
  Button,
  Drawer,
  Empty,
  Segmented,
  Space,
  Spin,
  Tabs,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import { useEffect, useState } from 'react';
import { api, qk } from '@/api';
import type { FileFormat, IrBlock, Locator } from '@/api/types';
import { ErrorState, LocatorBadge } from '@/components';
import { useCapabilities } from '@/hooks/useCapabilities';

export interface PreviewDrawerProps {
  open: boolean;
  spaceId: string;
  kbId: string;
  versionId: string;
  documentTitle: string;
  format?: FileFormat | null;
  locator?: Locator;
  canDownload?: boolean;
  onClose: () => void;
}

const PRECISION_LABEL: Record<string, string> = {
  page: '按页码精确定位（PDF）',
  sheet_row: '按工作表与行范围定位（Excel，非分页页码）',
  slide: '按幻灯片页码定位（PPT）',
  heading: '按章节标题与段落位置定位（非原版分页页码）',
  line: '按文本行号定位',
  none: '当前文档未提供精确位置坐标',
};

function DerivedPdfPreviewView({
  spaceId,
  kbId,
  versionId,
  initialPage,
  bbox,
  onFallbackIr,
}: {
  spaceId: string;
  kbId: string;
  versionId: string;
  initialPage: number;
  bbox?: [number, number, number, number];
  onFallbackIr: () => void;
}) {
  const [pageNum, setPageNum] = useState(initialPage);
  const [imgFailed, setImgFailed] = useState(false);

  useEffect(() => {
    setPageNum(initialPage);
    setImgFailed(false);
  }, [initialPage, versionId]);

  const previewImgUrl = api.versionsApi.previewPageUrl(spaceId, kbId, versionId, pageNum);

  if (imgFailed) {
    return (
      <Alert
        type="warning"
        showIcon
        title="暂无法加载服务端派生页面图像"
        description={
          <Button size="small" type="primary" onClick={onFallbackIr}>
            切换为结构化解析视图（IR）
          </Button>
        }
      />
    );
  }

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
        <Space wrap>
          <Button size="small" disabled={pageNum <= 1} onClick={() => setPageNum((p) => p - 1)}>
            上一页
          </Button>
          <span>第 {pageNum} 页</span>
          <Button size="small" onClick={() => setPageNum((p) => p + 1)}>
            下一页
          </Button>
        </Space>
        {bbox && <Tag color="magenta">坐标框：[{bbox.map((v) => Math.round(v)).join(', ')}]</Tag>}
      </Space>
      <div
        style={{
          overflow: 'auto',
          textAlign: 'center',
          background: '#f5f5f5',
          border: '1px solid #1e1e1e',
          padding: 12,
        }}
      >
        <img
          src={previewImgUrl}
          alt={`第 ${pageNum} 页预览`}
          style={{
            maxWidth: '100%',
            height: 'auto',
            display: 'inline-block',
            border: '1px solid #d9d9d9',
          }}
          onError={() => setImgFailed(true)}
        />
      </div>
    </Space>
  );
}

function renderIrBlock(block: IrBlock, highlighted: boolean) {
  const wrapStyle: React.CSSProperties = {
    padding: '8px 12px',
    borderRadius: 6,
    border: highlighted ? '2px solid #2f54eb' : '1px solid transparent',
    background: highlighted ? '#f0f5ff' : 'transparent',
    marginBottom: 8,
  };

  let content: React.ReactNode = null;
  if (block.type === 'heading') {
    const level = Math.min(4, Math.max(1, block.level)) as 1 | 2 | 3 | 4;
    content = (
      <Typography.Title level={level} style={{ margin: 0 }}>
        {block.text}
      </Typography.Title>
    );
  } else if (block.type === 'paragraph') {
    content = (
      <Typography.Paragraph style={{ margin: 0, whiteSpace: 'pre-wrap' }}>
        {block.text}
      </Typography.Paragraph>
    );
  } else if (block.type === 'code') {
    content = (
      <pre
        className="mk-mono"
        style={{
          margin: 0,
          padding: 12,
          background: '#fafafa',
          border: '1px solid #f0f0f0',
          borderRadius: 6,
          overflowX: 'auto',
          fontSize: 12,
        }}
      >
        {block.text}
      </pre>
    );
  } else if (block.type === 'table') {
    content = (
      <div style={{ overflowX: 'auto' }}>
        {block.caption && <Typography.Text strong>{block.caption}</Typography.Text>}
        <table style={{ width: '100%', borderCollapse: 'collapse', marginTop: 4, fontSize: 13 }}>
          <thead>
            <tr>
              {block.headers.map((h, i) => (
                <th
                  key={`${i}-${h}`}
                  style={{
                    border: '1px solid #d9d9d9',
                    padding: '6px 8px',
                    background: '#fafafa',
                    textAlign: 'left',
                  }}
                >
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {block.rows.map((row, rIdx) => (
              <tr key={rIdx}>
                {row.map((cell, cIdx) => (
                  <td key={cIdx} style={{ border: '1px solid #f0f0f0', padding: '6px 8px' }}>
                    {cell}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  } else if (block.type === 'image') {
    content = (
      <Alert
        type="info"
        title={block.alt ? `图片：${block.alt}` : '文档内嵌图片'}
        description={
          block.ocr_text ? (
            <Typography.Text style={{ whiteSpace: 'pre-wrap' }}>{block.ocr_text}</Typography.Text>
          ) : (
            '无 OCR 提取文本'
          )
        }
      />
    );
  }

  return (
    <div key={block.ordinal} id={`ir-block-${block.ordinal}`} style={wrapStyle}>
      {content}
    </div>
  );
}

export function PreviewDrawer({
  open,
  spaceId,
  kbId,
  versionId,
  documentTitle,
  format,
  locator,
  canDownload: canDownloadProp,
  onClose,
}: PreviewDrawerProps) {
  const [fullScreen, setFullScreen] = useState(false);
  const [viewMode, setViewMode] = useState<'page' | 'ir'>('page');
  const [activeSheet, setActiveSheet] = useState<string | undefined>();
  const [positions, setPositions] = useState<number[]>([]);
  const from = positions.at(-1) ?? 0;
  const { data: capabilities } = useCapabilities();
  const pdfPages = format === 'pdf' && Boolean(capabilities?.features.pdf_preview);

  const kbQuery = useQuery({
    queryKey: qk.kb(spaceId, kbId),
    queryFn: () => api.kbApi.get(spaceId, kbId),
    enabled: open && Boolean(spaceId && kbId) && canDownloadProp === undefined,
  });

  const canDownload = canDownloadProp ?? kbQuery.data?.access.can_download ?? false;

  const irQuery = useQuery({
    queryKey: qk.ir(spaceId, kbId, versionId, from),
    queryFn: () => api.versionsApi.ir(spaceId, kbId, versionId, from, 200),
    enabled: open && Boolean(versionId),
  });

  useEffect(() => {
    setViewMode(pdfPages ? 'page' : 'ir');
    setActiveSheet(locator?.sheet);
    setPositions([]);
  }, [pdfPages, locator, versionId, open]);

  useEffect(() => {
    if (!open || !locator?.block_range || !irQuery.data) return;
    const targetOrdinal = locator.block_range[0];
    const timer = setTimeout(() => {
      const el = document.getElementById(`ir-block-${targetOrdinal}`);
      if (el && typeof el.scrollIntoView === 'function') {
        el.scrollIntoView({ behavior: 'smooth', block: 'center' });
      }
    }, 100);
    return () => clearTimeout(timer);
  }, [irQuery.data, locator, open]);

  const useDerivedPdfPreview = pdfPages && viewMode === 'page';
  const originalDownloadUrl = api.versionsApi.originalUrl(spaceId, kbId, versionId, 'attachment');

  const visibleBlocks = (irQuery.data?.blocks ?? []).filter((b) => {
    if (!activeSheet || !irQuery.data?.sheets?.length) return true;
    if (b.locator?.sheet) return b.locator.sheet === activeSheet;
    return true;
  });

  return (
    <Drawer
      open={open}
      title={
        <Space wrap>
          <span>原文预览与定位：{documentTitle}</span>
          {locator && <LocatorBadge locator={locator} />}
        </Space>
      }
      width={fullScreen ? '100vw' : 840}
      onClose={onClose}
      extra={
        <Space>
          {pdfPages && (
            <Segmented<'page' | 'ir'>
              size="small"
              value={viewMode}
              onChange={(v) => setViewMode(v)}
              options={[
                { label: '派生页预览', value: 'page' },
                { label: '结构化文本 (IR)', value: 'ir' },
              ]}
            />
          )}
          <Button size="small" icon={<ExpandOutlined />} onClick={() => setFullScreen((f) => !f)}>
            {fullScreen ? '还原宽度' : '全屏'}
          </Button>
          {canDownload && originalDownloadUrl ? (
            <Button
              size="small"
              icon={<DownloadOutlined />}
              href={originalDownloadUrl}
              target="_blank"
              rel="noopener noreferrer"
            >
              下载原件
            </Button>
          ) : (
            <Tooltip title="当前成员在此知识库默认仅支持在线预览；如需下载原件，请联系空间管理员为此知识库开启下载授权">
              <Button size="small" icon={<DownloadOutlined />} disabled>
                下载原件
              </Button>
            </Tooltip>
          )}
        </Space>
      }
    >
      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        {irQuery.data && (
          <Alert
            type="info"
            showIcon
            title={`定位方式：${PRECISION_LABEL[irQuery.data.location_precision] ?? '结构化片段定位'}`}
          />
        )}

        {useDerivedPdfPreview ? (
          <DerivedPdfPreviewView
            spaceId={spaceId}
            kbId={kbId}
            versionId={versionId}
            initialPage={locator?.page ?? 1}
            bbox={locator?.bbox}
            onFallbackIr={() => setViewMode('ir')}
          />
        ) : irQuery.isLoading ? (
          <div style={{ padding: 48, textAlign: 'center' }}>
            <Spin />
          </div>
        ) : irQuery.isError ? (
          <ErrorState error={irQuery.error} onRetry={() => void irQuery.refetch()} />
        ) : visibleBlocks.length === 0 ? (
          <Empty description="暂无结构化预览内容" />
        ) : (
          <div>
            {irQuery.data?.sheets && irQuery.data.sheets.length > 0 && (
              <Tabs
                size="small"
                activeKey={activeSheet ?? irQuery.data.sheets[0]}
                onChange={setActiveSheet}
                items={irQuery.data.sheets.map((s) => ({ key: s, label: s }))}
              />
            )}
            {visibleBlocks.map((b) => {
              const range = locator?.block_range;
              const hit = Boolean(range && b.ordinal >= range[0] && b.ordinal <= range[1]);
              return renderIrBlock(b, hit);
            })}
            {(positions.length > 0 || irQuery.data?.next_from != null) && (
              <Space>
                <Button
                  disabled={positions.length === 0}
                  onClick={() => setPositions((p) => p.slice(0, -1))}
                >
                  上一页
                </Button>
                <Button
                  disabled={irQuery.data?.next_from == null}
                  onClick={() => {
                    const next = irQuery.data?.next_from;
                    if (next != null) setPositions((p) => [...p, next]);
                  }}
                >
                  下一页
                </Button>
              </Space>
            )}
            {format === 'pdf' && <Tag color="default">当前展示 PDF 结构化解析结果</Tag>}
          </div>
        )}
      </Space>
    </Drawer>
  );
}
