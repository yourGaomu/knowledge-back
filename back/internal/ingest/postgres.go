package ingest

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

//go:embed schema.sql
var schema string

type Postgres struct{ DB *gorm.DB }

// Migrate 在 ctx 期限内初始化开发入库表，失败时整个事务回滚。
func (r Postgres) Migrate(ctx context.Context) error {
	return r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 以事务锁串行化建表，保持已有表和数据不变。
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(739185926)`).Error; err != nil {
			return err
		}
		return tx.Exec(schema).Error
	})
}

// CreateVersion 为指定知识库登记初版或新版，返回服务端分配的版本号和初始状态。
func (r Postgres) CreateVersion(ctx context.Context, kb string, v Version, newDocument bool) (Version, error) {
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 初版先建立文档；随后锁定相同空间和知识库内的目标文档。
		if newDocument {
			if err := tx.Exec(`INSERT INTO documents(id, space_id, knowledge_base_id) VALUES(?,?,?)`, v.DocumentID, v.SpaceID, kb).Error; err != nil {
				return err
			}
		}
		var lockedID string
		err := tx.Raw(`SELECT id FROM documents WHERE id=? AND space_id=? AND knowledge_base_id=? FOR UPDATE`, v.DocumentID, v.SpaceID, kb).Row().Scan(&lockedID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		// 2. 持有行锁时分配下一个版本号，防止并发换版重复编号。
		return tx.Raw(`INSERT INTO document_versions(id, document_id, version_number, filename, sha256)
            VALUES(?,?,(SELECT COALESCE(max(version_number),0)+1 FROM document_versions WHERE document_id=?),?,?)
            RETURNING version_number, status, attempt, created_at`, v.ID, lockedID, lockedID, v.Filename, v.SHA256).Row().
			Scan(&v.Number, &v.Status, &v.Attempt, &v.CreatedAt)
	})
	return v, err
}

const versionColumns = `v.id, v.document_id, d.space_id, v.version_number, v.filename, v.sha256, v.status, v.attempt, v.error_message, v.created_at`

func scanVersion(row interface{ Scan(...any) error }) (Version, error) {
	var v Version
	err := row.Scan(&v.ID, &v.DocumentID, &v.SpaceID, &v.Number, &v.Filename, &v.SHA256, &v.Status, &v.Attempt, &v.Error, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// Versions 按创建时间列出指定空间和知识库的版本，通过 limit、offset 分页。
func (r Postgres) Versions(ctx context.Context, space, kb string, limit, offset int) ([]Version, error) {
	rows, err := r.DB.WithContext(ctx).Raw(`SELECT `+versionColumns+` FROM document_versions v JOIN documents d ON d.id=v.document_id
        WHERE d.space_id=? AND d.knowledge_base_id=? ORDER BY v.created_at DESC, v.id LIMIT ? OFFSET ?`, space, kb, limit, offset).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]Version, 0)
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// Preview 在指定空间和知识库内读取版本 id；已准备的版本返回 after 之后最多 50 个切片。
func (r Postgres) Preview(ctx context.Context, space, kb, id string, after int) (Version, []Chunk, error) {
	// 1. 先校验版本归属，未准备的版本不读取切片。
	db := r.DB.WithContext(ctx)
	v, err := scanVersion(db.Raw(`SELECT `+versionColumns+` FROM document_versions v JOIN documents d ON d.id=v.document_id
        WHERE d.space_id=? AND d.knowledge_base_id=? AND v.id=?`, space, kb, id).Row())
	if err != nil {
		return v, nil, err
	}
	chunks := make([]Chunk, 0)
	if v.Status != "prepared" {
		return v, chunks, nil
	}
	// 2. 分页读取该版本切片，并还原结构化来源。
	rows, err := db.Raw(`SELECT ordinal, body, source FROM chunks WHERE version_id=? AND ordinal>? ORDER BY ordinal LIMIT 50`, id, after).Rows()
	if err != nil {
		return v, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var chunk Chunk
		var source []byte
		if err := rows.Scan(&chunk.Ordinal, &chunk.Text, &source); err != nil {
			return v, nil, err
		}
		if err := json.Unmarshal(source, &chunk.Source); err != nil {
			return v, nil, err
		}
		chunks = append(chunks, chunk)
	}
	return v, chunks, rows.Err()
}

// Retry 将指定空间和知识库的失败版本重新设为待处理；当前状态不允许时返回冲突。
func (r Postgres) Retry(ctx context.Context, space, kb, id string) error {
	result := r.DB.WithContext(ctx).Exec(`UPDATE document_versions v SET status='queued', attempt=attempt+1, error_message=''
        FROM documents d WHERE d.id=v.document_id AND d.space_id=? AND d.knowledge_base_id=? AND v.id=? AND v.status='failed'`, space, kb, id)
	if result.Error == nil && result.RowsAffected != 1 {
		return ErrConflict
	}
	return result.Error
}

// Pending 返回最多 limit 个未处理任务或租约已过期的任务。
func (r Postgres) Pending(ctx context.Context, limit int) ([]Work, error) {
	rows, err := r.DB.WithContext(ctx).Raw(`SELECT id, attempt FROM document_versions
        WHERE status='queued' OR (status='processing' AND lease_until <= now()) ORDER BY created_at, id LIMIT ?`, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Work
	for rows.Next() {
		var task Work
		if err := rows.Scan(&task.VersionID, &task.Attempt); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

// Claim 使用 leaseID 领取 task 指定的尝试，返回版本；不符合领取条件时返回 ErrNotFound。
func (r Postgres) Claim(ctx context.Context, task Work, leaseID string) (Version, error) {
	return scanVersion(r.DB.WithContext(ctx).Raw(`UPDATE document_versions v
        SET status='processing', lease_id=?, lease_until=now()+interval '2 minutes'
        FROM documents d WHERE d.id=v.document_id AND v.id=? AND v.attempt=?
        AND (v.status='queued' OR (v.status='processing' AND v.lease_until<=now())) RETURNING `+versionColumns,
		leaseID, task.VersionID, task.Attempt).Row())
}

// Finish 仅接受持有有效 leaseID 的 task；在同一事务保存切片与成功状态，或保存安全失败原因。
func (r Postgres) Finish(ctx context.Context, task Work, leaseID string, chunks []Chunk, failure string) error {
	return r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. 仅允许当前尝试的有效租约提交，避免迟到任务覆盖新结果。
		status := "prepared"
		if failure != "" {
			status = "failed"
		}
		result := tx.Exec(`UPDATE document_versions SET status=?, error_message=?, lease_id=NULL, lease_until=NULL
            WHERE id=? AND attempt=? AND lease_id=? AND status='processing' AND lease_until>now()`,
			status, failure, task.VersionID, task.Attempt, leaseID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		if failure != "" || len(chunks) == 0 {
			return nil
		}
		// 2. 通过单个绑定参数批量保存切片；任意一条失败时回滚本次状态更新。
		payload, err := json.Marshal(chunks)
		if err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO chunks(version_id, ordinal, body, source)
            SELECT ?, c.ordinal, c.text, c.source FROM jsonb_to_recordset(?::jsonb) AS c(ordinal integer, text text, source jsonb)`,
			task.VersionID, string(payload)).Error
	})
}

// CheckDocument 校验 id 属于指定空间与知识库；不存在时返回 ErrNotFound。
func (r Postgres) CheckDocument(ctx context.Context, space, kb, id string) error {
	var exists string
	err := r.DB.WithContext(ctx).Raw(`SELECT id FROM documents WHERE id=? AND space_id=? AND knowledge_base_id=?`, id, space, kb).Row().Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
