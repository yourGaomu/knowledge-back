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

// BindPublisher 验证目标是真实物理索引而非别名，不创建或改写索引。
func (b *BM25) BindPublisher(ctx context.Context) (*Publisher, error) {
	if strings.HasPrefix(b.config.Index, "bm25_chunks_eval_") {
		return nil, errors.New("评测索引不能用于正式发布")
	}
	id, err := b.physicalUUID(ctx)
	if err != nil {
		return nil, err
	}
	return &Publisher{index: b, uuid: id}, nil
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
	row := Projection{ID: c.ID, SpaceID: v.Scope.Space, KBID: v.Scope.KB, VersionID: v.ID, Text: c.Text, VisibleFrom: from, WriteVersion: v.WriteEpoch}
	if c.Revision > 1 {
		row.Revision = c.Revision
	}
	return row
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
