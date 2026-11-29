package pgstore

import (
	"context"
	"encoding/json"
	"time"

	"myai-knowledge/internal/governance"
)

const uploadSessionCols = `id,space_id,kb_id,actor_id,fingerprint,manifest,document_id,version_id,multipart_id,expires_at,outcome,COALESCE(result_id::text,'')`

func scanUploadSession(row scanner) (governance.UploadSession, error) {
	var u governance.UploadSession
	var manifest []byte
	if err := row.Scan(&u.ID, &u.Scope.Space, &u.Scope.KB, &u.Actor, &u.Fingerprint, &manifest, &u.DocumentID,
		&u.VersionID, &u.MultipartID, &u.ExpiresAt, &u.Outcome, &u.ResultID); err != nil {
		return u, notFound(err)
	}
	return u, json.Unmarshal(manifest, &u.Manifest)
}

// UploadSessionByID 在数据库快照中按空间、库及账号隔离读取会话。
func (t txStore) UploadSessionByID(ctx context.Context, scope governance.DocumentScope, actor, id string) (governance.UploadSession, error) {
	return scanUploadSession(t.db.WithContext(ctx).Raw(`SELECT `+uploadSessionCols+` FROM knowledge_upload_sessions
	    WHERE space_id=? AND kb_id=? AND actor_id=? AND id=?`, scope.Space, scope.KB, actor, id).Row())
}

// FindUploadSession 读取同一用户和清单对应的最近有效会话，优先继续未完成会话。
func (t txStore) FindUploadSession(ctx context.Context, scope governance.DocumentScope, actor, fingerprint string, at time.Time) (governance.UploadSession, error) {
	return scanUploadSession(t.db.WithContext(ctx).Raw(`SELECT `+uploadSessionCols+` FROM knowledge_upload_sessions
	    WHERE space_id=? AND kb_id=? AND actor_id=? AND fingerprint=? AND expires_at>?
	    ORDER BY expires_at DESC LIMIT 1`, scope.Space, scope.KB, actor, fingerprint, at).Row())
}

// CreateUploadSession 在治理事务内确认账号配额并写入新会话。
func (t txStore) CreateUploadSession(ctx context.Context, u governance.UploadSession, at time.Time) error {
	db := t.db.WithContext(ctx)
	var count int
	if err := db.Raw(`SELECT count(*) FROM knowledge_upload_sessions WHERE actor_id=? AND expires_at>? AND outcome='open'`, u.Actor, at).Row().Scan(&count); err != nil {
		return err
	}
	if count >= 32 {
		return governance.ErrUploadCapacity
	}
	manifest, err := json.Marshal(u.Manifest)
	if err != nil {
		return err
	}
	return db.Exec(`INSERT INTO knowledge_upload_sessions(id,space_id,kb_id,actor_id,fingerprint,manifest,document_id,version_id,multipart_id,expires_at)
	    VALUES (?,?,?,?,?,?::jsonb,?,?,?,?)`, u.ID, u.Scope.Space, u.Scope.KB, u.Actor, u.Fingerprint, string(manifest), u.DocumentID, u.VersionID, u.MultipartID, u.ExpiresAt).Error
}

// FinishUploadSession 同事务保存原登记或去重结果。
func (t txStore) FinishUploadSession(ctx context.Context, id, outcome, result string) error {
	return t.db.WithContext(ctx).Exec(`UPDATE knowledge_upload_sessions SET outcome=?,result_id=? WHERE id=? AND outcome='open'`, outcome, result, id).Error
}

// ExpiredUploadSessions 返回需要回收的限量会话，按到期时间优先处理。
func (s Store) ExpiredUploadSessions(ctx context.Context, before time.Time, limit int) ([]governance.UploadSession, error) {
	rows, err := s.DB.WithContext(ctx).Raw(`SELECT `+uploadSessionCols+` FROM knowledge_upload_sessions WHERE expires_at<? ORDER BY expires_at,id LIMIT ?`, before, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]governance.UploadSession, 0, limit)
	for rows.Next() {
		u, err := scanUploadSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteExpiredUploadSession 回收结束后仅删除已经失效的上传记录。
func (s Store) DeleteExpiredUploadSession(ctx context.Context, id string, before time.Time) error {
	return s.DB.WithContext(ctx).Exec(`DELETE FROM knowledge_upload_sessions WHERE id=? AND expires_at<?`, id, before).Error
}
