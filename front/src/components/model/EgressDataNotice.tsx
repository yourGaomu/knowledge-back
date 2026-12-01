import { Alert, Table, Typography } from 'antd';

const EGRESS_ROWS = [
  {
    key: 'ocr',
    stage: '文档解析与 OCR',
    data: '仅当启用可选 VLM 时，发送选定页面图像/裁剪图与指令',
    behavior: '默认使用 Python 本地解析/OCR，不启用 VLM 则不外发',
  },
  {
    key: 'embedding',
    stage: 'Embedding 向量化',
    data: '入库时的切片正文，搜索时的查询文本',
    behavior: '按知识库绑定的同一向量空间端点批量调用',
  },
  {
    key: 'graph',
    stage: '图谱抽取',
    data: '被选中切片的正文与抽取指令',
    behavior: '可使用企业内网 API、获准云端 API 或本地规则抽取器',
  },
  {
    key: 'rerank',
    stage: 'Rerank 重排',
    data: '查询文本与权限过滤后的候选切片文本',
    behavior: '按知识库单独启用，并受候选数量与文本长度上限限制',
  },
  {
    key: 'bm25',
    stage: 'BM25 关键词检索',
    data: '无外部模型数据发送',
    behavior: '完全在本地 OpenSearch 内完成',
  },
];

export function EgressDataNotice() {
  return (
    <div>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 12 }}
        title="外部云端模型数据外发说明"
        description="默认关闭空间对外部云端模型端点的调用。仅内网模型端点在平台登记批准的内部网段运行，不向公网发送文档数据。"
      />
      <Table
        size="small"
        pagination={false}
        dataSource={EGRESS_ROWS}
        columns={[
          { title: '处理环节', dataIndex: 'stage', width: 150 },
          {
            title: '模型端点可能收到的数据',
            dataIndex: 'data',
            render: (text: string) => <Typography.Text>{text}</Typography.Text>,
          },
          { title: 'V1 约束行为', dataIndex: 'behavior' },
        ]}
      />
    </div>
  );
}
