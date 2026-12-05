package pgstore

import (
	"context"
	"encoding/json"
	"strings"

	"myai-knowledge/internal/governance"
)

// SearchPassages 在现有权限读事务回查候选 UUID，按空间、许可库及生效版本取正文和位置。
func (t txStore) SearchPassages(ctx context.Context, space string, kbs, chunks []string) (map[string]governance.SearchPassage, error) {
	// 1. 使用主键批量回查，排除撤下与历史版本；仅以 PostgreSQL 正文响应。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT c.id,v.kb_id,v.document_id,v.id,v.number,v.published_seq,d.title,v.filename,COALESCE(c.edited_body,c.body),c.source,c.source_spans,c.revision,d.tags,d.builtin_metadata,d.metadata_values
        FROM knowledge_document_chunks c JOIN knowledge_document_versions v ON v.id=c.version_id
        JOIN knowledge_documents d ON (d.space_id,d.kb_id,d.id)=(v.space_id,v.kb_id,v.document_id)
        JOIN knowledge_bases k ON (k.space_id,k.id)=(v.space_id,v.kb_id)
        WHERE c.id IN ? AND v.space_id=? AND v.kb_id IN ? AND k.status='active' AND k.bm25 AND d.deleted_at IS NULL
          AND c.disabled_code IS NULL AND d.withdrawn_at IS NULL AND v.superseded_seq IS NULL AND v.status='completed' AND v.published_seq<=k.published_seq`, chunks, space, kbs).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]governance.SearchPassage, len(chunks))
	for rows.Next() {
		var p governance.SearchPassage
		var source, spans, tags, builtin, metadata []byte
		var filename string
		if err := rows.Scan(&p.ID, &p.KB, &p.Document, &p.Version, &p.Number, &p.PublishedSeq, &p.Title, &filename, &p.Text, &source, &spans, &p.Revision, &tags, &builtin, &metadata); err != nil {
			return nil, err
		}
		p.Format = (governance.DocumentVersion{Filename: filename}).Format()
		if err := json.Unmarshal(source, &p.Source); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(spans, &p.Spans); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(tags, &p.Tags); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(builtin, &p.Builtin); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(metadata, &p.Metadata); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Text) != "" {
			out[p.ID] = p
		}
	}
	return out, rows.Err()
}

// WithdrawnVersions 返回已撤下文档可能残留在索引里的版本，按 UUID 固定顺序比较快照。
func (t txStore) WithdrawnVersions(ctx context.Context, space string, kbs []string, limit int) ([]string, error) {
	var ids []string
	err := t.db.WithContext(ctx).Raw(`SELECT v.id FROM knowledge_documents d JOIN knowledge_document_versions v ON v.document_id=d.id
	    WHERE d.space_id=? AND d.kb_id IN ? AND d.withdrawn_at IS NOT NULL AND v.superseded_seq IS NULL
	      AND NOT EXISTS (SELECT 1 FROM knowledge_withdrawal_cleanup c JOIN knowledge_bases k ON (k.space_id,k.id)=(c.space_id,c.kb_id)
	        WHERE c.document_id=d.id AND c.done AND c.target=k.publication_target)
	      AND (v.published_seq IS NOT NULL OR v.status='completed') ORDER BY v.id LIMIT ?`, space, kbs, limit).Scan(&ids).Error
	return ids, err
}
