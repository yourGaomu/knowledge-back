package opensearch

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"myai-knowledge/internal/governance"
)

// Publisher 将单批正式文档切片投影到启动时验证过的物理索引。
type Publisher struct {
	index *BM25  // 只向指定索引写入的适配器。
	uuid  string // 物理索引 UUID，防止接管同名重建索引。
}

type bm25FieldMapping struct {
	Type       string `json:"type"`       // OpenSearch 字段类型。
	Analyzer   string `json:"analyzer"`   // 正文固定使用 CJK 分析器。
	Similarity string `json:"similarity"` // 正文固定使用 BM25 相似度。
}

type bm25MappingResponse struct {
	Mappings struct {
		Dynamic    string `json:"dynamic"` // 严格映射禁止写入未声明字段。
		Properties struct {
			SpaceID               bm25FieldMapping `json:"space_id"`                // 空间隔离字段。
			KBID                  bm25FieldMapping `json:"kb_id"`                   // 知识库隔离字段。
			VersionID             bm25FieldMapping `json:"version_id"`              // 版本排除字段。
			Text                  bm25FieldMapping `json:"text"`                    // BM25 正文与中文分析字段。
			Revision              bm25FieldMapping `json:"chunk_revision"`          // 人工切片修订代次。
			VisibleFrom           bm25FieldMapping `json:"visible_from"`            // 含起点的发布可见序号。
			VisibleTo             bm25FieldMapping `json:"visible_to"`              // 不含终点的发布可见序号。
			Tags                  bm25FieldMapping `json:"tags"`                    // 文档标签精确过滤字段。
			MetadataVersion       bm25FieldMapping `json:"metadata_version"`        // 权威元数据版本。
			MetadataSchemaVersion bm25FieldMapping `json:"metadata_schema_version"` // 知识库 Schema 版本。
			MetadataAttributes    struct {
				Type string `json:"type"` // 固定 nested 类型化过滤容器。
			} `json:"metadata_attributes"` // 不生成租户自定义顶层字段。
		} `json:"properties"` // 所有业务查询和写入依赖的索引字段。
	} `json:"mappings"` // 物理索引映射。
}

// BindPublisher 验证目标为映射兼容的真实物理索引而非别名，不创建或改写索引。
func (b *BM25) BindPublisher(ctx context.Context) (*Publisher, error) {
	if strings.HasPrefix(b.config.Index, "bm25_chunks_eval_") {
		return nil, errors.New("评测索引不能用于正式发布")
	}
	id, err := b.physicalUUID(ctx)
	if err != nil {
		return nil, err
	}
	// 1. 启动时拒绝不兼容正文分析、过滤或修订映射，避免错误索引进入正式写入。
	if err := b.validateMapping(ctx); err != nil {
		return nil, err
	}
	publisher := &Publisher{index: b, uuid: id}
	// 2. 映射读取期间索引可能被运维重建；再次校验 UUID 后才完成绑定。
	if err := publisher.verify(ctx); err != nil {
		return nil, err
	}
	return publisher, nil
}

// validateMapping 确认正式 BM25 索引包含每个已授权过滤字段和 CJK/BM25 正文配置。
func (b *BM25) validateMapping(ctx context.Context) error {
	var response map[string]bm25MappingResponse
	if err := b.request(ctx, http.MethodGet, "/"+b.config.Index+"/_mapping", "", nil, &response); err != nil {
		return err
	}
	if len(response) != 1 {
		return errors.New("OpenSearch BM25 索引映射不兼容")
	}
	index, ok := response[b.config.Index]
	if !ok {
		return errors.New("OpenSearch BM25 索引映射不兼容")
	}
	p := index.Mappings.Properties
	if index.Mappings.Dynamic != "strict" || p.SpaceID.Type != "keyword" || p.KBID.Type != "keyword" ||
		p.VersionID.Type != "keyword" || p.Text.Type != "text" || p.Text.Analyzer != "cjk" || p.Text.Similarity != "BM25" ||
		p.Revision.Type != "integer" || p.VisibleFrom.Type != "long" || p.VisibleTo.Type != "long" ||
		p.Tags.Type != "keyword" || p.MetadataVersion.Type != "integer" || p.MetadataSchemaVersion.Type != "integer" || p.MetadataAttributes.Type != "nested" {
		return errors.New("OpenSearch BM25 索引映射不兼容")
	}
	return nil
}

// Destination 返回可持久化的具体索引身份。
func (p *Publisher) Destination() string { return p.index.config.Index + ":" + p.uuid }

// Check 验证已绑定的物理索引仍存在且 UUID 未变，不写入索引。
func (p *Publisher) Check(ctx context.Context) error { return p.verify(ctx) }

// WritePublication 写入同一版本的固定批次，确认记录刷新且目标身份未变化。
func (p *Publisher) WritePublication(ctx context.Context, v governance.DocumentVersion, seq int64, chunks []governance.PublicationChunk) error {
	if v.WriteEpoch <= 0 {
		return errors.New("缺少正式发布写版本")
	}
	// 1. 前后检查索引身份，避免把旧检查点用于同名重建索引。
	if err := p.verify(ctx); err != nil {
		return err
	}
	rows := make([]Projection, 0, len(chunks))
	for _, c := range chunks {
		row := publicationRow(v, c, seq)
		if v.PublishedSeq > 0 {
			row.VisibleFrom, row.VisibleTo = v.PublishedSeq, seq
		}
		if c.Disabled {
			row.Text, row.VisibleFrom, row.VisibleTo, row.tombstone = "", 0, 0, true
		}
		rows = append(rows, row)
	}
	// 2. 每条投影都等待刷新；失败整批按同 ID 和内容覆盖重试。
	if err := p.index.BulkIndex(ctx, rows); err != nil {
		return err
	}
	return p.verify(ctx)
}

func publicationRow(v governance.DocumentVersion, c governance.PublicationChunk, from int64) Projection {
	row := Projection{ID: c.ID, SpaceID: v.Scope.Space, KBID: v.Scope.KB, VersionID: v.ID, Text: c.Text, VisibleFrom: from, WriteVersion: v.WriteEpoch,
		Tags: c.Tags, MetadataAttributes: convertMetadataAttributes(c.MetadataAttributes), MetadataVersion: c.MetadataVersion, MetadataSchemaVersion: c.MetadataSchemaVersion}
	if c.Revision > 1 {
		row.Revision = c.Revision
	}
	return row
}

func convertMetadataAttributes(values []governance.MetadataIndexAttribute) []MetadataAttribute {
	attributes := make([]MetadataAttribute, 0, len(values))
	for _, value := range values {
		attributes = append(attributes, MetadataAttribute{Key: value.Key, Type: value.Type, Keyword: value.Keyword, Number: value.Number, Date: value.Date, Boolean: value.Boolean})
	}
	return attributes
}

// WriteChunkProjection 刷新同一生效版本中的切片修订；停用后清除索引正文。
func (p *Publisher) WriteChunkProjection(ctx context.Context, job governance.ChunkProjection) error {
	if job.Target != p.Destination() || job.Version.WriteEpoch <= 0 || job.Chunk.Revision <= 1 {
		return errors.New("切片同步的目标或写版本无效")
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	row := publicationRow(job.Version, job.Chunk, job.Version.PublishedSeq)
	if job.Chunk.Disabled {
		row.Text, row.VisibleFrom, row.tombstone = "", 0, true
	}
	if err := p.index.BulkIndex(ctx, []Projection{row}); err != nil {
		return err
	}
	return p.verify(ctx)
}

// WriteDocumentMetadataProjection 仅替换现有 Chunk 的过滤字段，不覆盖正文、修订或发布可见范围。
func (p *Publisher) WriteDocumentMetadataProjection(ctx context.Context, job governance.DocumentMetadataProjection) error {
	if job.Target != p.Destination() || job.Epoch < 1 || job.MetadataVersion < 1 || len(job.Chunks) < 1 || len(job.Chunks) > MaxBatch {
		return errors.New("文档元数据投影目标或版本无效")
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	rows := make([]Projection, 0, len(job.Chunks))
	for _, chunk := range job.Chunks {
		if chunk.MetadataVersion != job.MetadataVersion {
			return errors.New("文档元数据投影批次版本不一致")
		}
		rows = append(rows, Projection{ID: chunk.ID, Tags: chunk.Tags, MetadataAttributes: convertMetadataAttributes(chunk.MetadataAttributes), MetadataVersion: chunk.MetadataVersion, MetadataSchemaVersion: job.MetadataSchemaVersion})
	}
	if err := writeMetadataUpdates(ctx, p.index.indexClient, rows); err != nil {
		return err
	}
	return p.verify(ctx)
}

// CleanWithdrawal 清除切片投影的全部正文及可见范围，保留防止迟到写入的最小索引记录。
func (p *Publisher) CleanWithdrawal(ctx context.Context, cleanup governance.WithdrawalCleanup, chunks []governance.CleanupChunk) error {
	if cleanup.Target != p.Destination() || cleanup.Epoch <= 0 {
		return errors.New("撤下清理目标或写版本无效")
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	rows := make([]Projection, 0, len(chunks))
	for _, c := range chunks {
		rows = append(rows, Projection{ID: c.ID, SpaceID: cleanup.Scope.Space, KBID: cleanup.Scope.KB,
			VersionID: c.Version, WriteVersion: cleanup.Epoch, tombstone: true})
	}
	if err := p.index.BulkIndex(ctx, rows); err != nil {
		return err
	}
	return p.verify(ctx)
}

func (p *Publisher) verify(ctx context.Context) error {
	id, err := p.index.physicalUUID(ctx)
	if err != nil {
		return err
	}
	if id != p.uuid {
		return errors.New("物理索引身份已改变，发布已暂停")
	}
	return nil
}

func (b *indexClient) physicalUUID(ctx context.Context) (string, error) {
	var out map[string]struct {
		Settings map[string]string `json:"settings"` // 扁平化索引设置，读取 UUID。
	}
	if err := b.request(ctx, http.MethodGet, "/"+b.config.Index+"/_settings/index.uuid?flat_settings=true", "", nil, &out); err != nil {
		return "", err
	}
	id := out[b.config.Index].Settings["index.uuid"]
	if len(out) != 1 || !validID(id) || id == "_na_" {
		return "", errors.New("未找到指定名称的 OpenSearch 物理索引")
	}
	return id, nil
}
