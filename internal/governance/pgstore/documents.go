package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/ingest"
)

const documentCols = `d.id,d.title,d.tags,d.created_by,du.display_name,d.created_at,d.updated_at,d.withdrawn_at,COALESCE(d.withdrawn_by::text,'') AS withdrawn_by,COALESCE(wu.display_name,'') AS withdrawer,d.withdrawal_reason,COALESCE(cv.id::text,'') AS current_id,COALESCE(rp.status,'') AS restore_state,COALESCE(d.restore_attempt_id::text,'') AS restore_id,COALESCE(d.source_url,'') AS source_url`
const publishingExpr = `COALESCE(p.seq IS NOT NULL AND p.status='pending',false)`
const publishStateExpr = `CASE WHEN d.withdrawn_at IS NOT NULL THEN 'withdrawn' WHEN cv.id IS NOT NULL THEN 'published' WHEN ` + publishingExpr + ` THEN 'publishing' ELSE 'pending' END`
const formalVersionCols = `v.id,v.space_id,v.kb_id,v.document_id,v.number,v.filename,v.sha256,v.size_bytes,v.status,v.attempt,v.chunk_count,v.error_code,v.created_by,vu.display_name,v.created_at,
    COALESCE(v.published_seq,0) AS published_seq,COALESCE(v.superseded_seq,0) AS superseded_seq,d.withdrawn_at IS NOT NULL AS withdrawn,` + publishingExpr + ` AS publishing,p.published_at,p.attempt_id IS NOT NULL AS has_publication,COALESCE(v.original_version_id::text,'') AS original_id,
    (SELECT count(*) FROM knowledge_document_chunks mc WHERE mc.version_id=v.id AND mc.edited_body IS NOT NULL) AS edited_chunks,
    (SELECT count(*) FROM knowledge_document_chunks mc WHERE mc.version_id=v.id AND mc.disabled_code IS NOT NULL) AS disabled_chunks`
const publicationJoin = ` LEFT JOIN knowledge_document_attempts pa ON pa.version_id=v.id AND pa.number=v.attempt
    LEFT JOIN knowledge_publications p ON p.attempt_id=pa.id `
const latestJoin = ` FROM knowledge_documents d JOIN knowledge_accounts du ON du.id=d.created_by
    LEFT JOIN knowledge_accounts wu ON wu.id=d.withdrawn_by
    LEFT JOIN knowledge_publications rp ON rp.attempt_id=d.restore_attempt_id
    LEFT JOIN knowledge_document_versions cv ON cv.document_id=d.id AND cv.published_seq IS NOT NULL AND cv.superseded_seq IS NULL
    JOIN LATERAL (SELECT * FROM knowledge_document_versions vv WHERE vv.document_id=d.id ORDER BY vv.number DESC LIMIT 1) v ON true
    JOIN knowledge_accounts vu ON vu.id=v.created_by ` + publicationJoin
const documentSearchJoin = ` JOIN knowledge_bases sk ON (sk.space_id,sk.id)=(d.space_id,d.kb_id) `
const documentSearchTarget = `CASE WHEN sk.status='active' AND sk.bm25 AND NOT sk.vector AND d.withdrawn_at IS NULL
    AND cv.published_seq<=sk.published_seq THEN COALESCE(sk.publication_target,'') ELSE '' END AS search_target`

func versionCols(v *governance.DocumentVersion) []any {
	return []any{&v.ID, &v.Scope.Space, &v.Scope.KB, &v.DocumentID, &v.Number, &v.Filename, &v.SHA256, &v.Size, &v.Status, &v.Attempt, &v.ChunkCount, &v.ErrorCode, &v.Creator.ID, &v.Creator.DisplayName, &v.CreatedAt, &v.PublishedSeq, &v.SupersededSeq, &v.Withdrawn, &v.Publishing, &v.PublishedAt, &v.HasPublication, &v.OriginalID, &v.Manual.Edited, &v.Manual.Disabled}
}

func scanDocument(row scanner, scope governance.DocumentScope) (governance.Document, error) {
	d := governance.Document{Scope: scope}
	var tags []byte
	var at *time.Time
	var withdrawal governance.DocumentWithdrawal
	var current string
	cols := []any{&d.ID, &d.Title, &tags, &d.Creator.ID, &d.Creator.DisplayName, &d.CreatedAt, &d.UpdatedAt, &at, &withdrawal.By.ID, &withdrawal.By.DisplayName, &withdrawal.Reason, &current, &d.RestoreState, &d.RestoreID, &d.SourceURL}
	if err := row.Scan(append(append(cols, versionCols(&d.Latest)...), &d.SearchTarget)...); err != nil {
		return d, notFound(err)
	}
	if at != nil {
		withdrawal.At = *at
		d.Withdrawal = &withdrawal
	}
	if current != "" {
		d.Current = &governance.DocumentVersion{ID: current}
	}
	return d, json.Unmarshal(tags, &d.Tags)
}

// DocumentStats 按当前成员可读的库统计最新版本与已准备的切片。
func (t txStore) DocumentStats(ctx context.Context, space, kb, user string) (s governance.DocumentStats, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT count(*),count(*) FILTER (WHERE cv.id IS NOT NULL AND d.withdrawn_at IS NULL),count(*) FILTER (WHERE d.withdrawn_at IS NOT NULL),count(*) FILTER (WHERE v.status IN ('queued','processing')),
	    count(*) FILTER (WHERE v.status='failed'),COALESCE(sum(v.chunk_count),0),COALESCE(sum(v.size_bytes),0)`+latestJoin+`
	    JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
	    LEFT JOIN knowledge_base_grants g ON (g.space_id,g.kb_id,g.user_id)=(d.space_id,d.kb_id,?::uuid)
	    WHERE d.space_id=? AND (NULLIF(?,'') IS NULL OR d.kb_id=NULLIF(?,'')::uuid)
	      AND k.status<>'deleting' AND (k.visibility='space_members' OR g.content_access)`, user, space, kb, kb).Row().
		Scan(&s.Count, &s.Published, &s.Withdrawn, &s.Processing, &s.Failed, &s.Chunks, &s.Bytes)
	return
}

// Documents 返回指定范围与筛选条件的分页，多取一条供调用方判断是否存在下一页。
func (t txStore) Documents(ctx context.Context, s governance.DocumentScope, f governance.DocumentFilter) ([]governance.Document, error) {
	// 1. 发布筛选按生效版本判断；图谱仍未接通。
	if !matches(f.Graph, "disabled") {
		return []governance.Document{}, nil
	}
	where := `d.space_id=? AND d.kb_id=? AND strpos(lower(d.title),lower(?))>0`
	args := []any{s.Space, s.KB, f.Query}
	if len(f.Source) > 0 {
		where += ` AND (CASE WHEN d.source_url IS NULL THEN 'upload' ELSE 'url' END) IN ?`
		args = append(args, f.Source)
	}
	if f.Withdrawn {
		where += ` AND d.withdrawn_at IS NOT NULL`
	}
	if len(f.Publish) > 0 {
		where += ` AND (` + publishStateExpr + `) IN ?`
		args = append(args, f.Publish)
	}
	if len(f.Processing) > 0 {
		where += ` AND v.status IN ?`
		args = append(args, f.Processing)
	}
	if len(f.Format) > 0 {
		where += ` AND lower(regexp_replace(v.filename,'^.*\.', '')) IN ?`
		args = append(args, f.Format)
	}
	for _, tag := range f.Tags {
		b, err := json.Marshal([]string{tag})
		if err != nil {
			return nil, err
		}
		where += ` AND d.tags @> ?::jsonb`
		args = append(args, string(b))
	}
	key, dir := "d.updated_at", "DESC"
	if strings.HasPrefix(f.Sort, "title") {
		key = "lower(d.title)"
	}
	if strings.HasPrefix(f.Sort, "size_bytes") {
		key = "v.size_bytes"
	}
	if f.Sort == "title" || strings.HasSuffix(f.Sort, ":asc") {
		dir = "ASC"
	}
	// 2. 游标只从作用域内且符合筛选的行定位，ID 用作稳定次序。
	q := `WITH eligible AS (SELECT ` + documentCols + `,` + formalVersionCols + `,` + documentSearchTarget + `,d.id AS cursor_id,
	    row_number() OVER(ORDER BY ` + key + ` ` + dir + `,d.id ` + dir + `) AS rn ` + latestJoin + documentSearchJoin + ` WHERE ` + where + `)
	    SELECT * FROM eligible WHERE NULLIF(?,'') IS NULL OR rn>(SELECT rn FROM eligible WHERE cursor_id=NULLIF(?,'')::uuid) ORDER BY rn LIMIT ?`
	rows, err := t.db.WithContext(ctx).Raw(q, append(args, f.Cursor, f.Cursor, f.Limit+1)...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]governance.Document, 0)
	for rows.Next() {
		d, err := scanDocument(documentPageScanner{rows}, s)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := t.loadCurrentVersions(ctx, s, out); err != nil {
		return nil, err
	}
	return out, nil
}

type documentPageScanner struct{ scanner }

func (s documentPageScanner) Scan(fields ...any) error {
	var id string
	var n int64
	return s.scanner.Scan(append(fields, &id, &n)...)
}

func matches(wanted []string, value string) bool {
	if len(wanted) == 0 {
		return true
	}
	for _, s := range wanted {
		if s == value {
			return true
		}
	}
	return false
}

// Document 按完整空间和库作用域读取文档与最新版本。
func (t txStore) Document(ctx context.Context, s governance.DocumentScope, id string) (governance.Document, error) {
	d, err := scanDocument(t.db.WithContext(ctx).Raw(`SELECT `+documentCols+`,`+formalVersionCols+`,`+documentSearchTarget+latestJoin+documentSearchJoin+`WHERE d.space_id=? AND d.kb_id=? AND d.id=?`, s.Space, s.KB, id).Row(), s)
	if err != nil {
		return d, err
	}
	items := []governance.Document{d}
	err = t.loadCurrentVersions(ctx, s, items)
	return items[0], err
}

// FindURLImport 读取同库、同创建人的幂等导入记录，返回当前文档摘要、原首版与请求指纹。
func (t txStore) FindURLImport(ctx context.Context, s governance.DocumentScope, actorID, key string) (governance.Document, governance.DocumentVersion, string, error) {
	var id, versionID, fingerprint string
	err := t.db.WithContext(ctx).Raw(`SELECT d.id,v.id,d.url_import_fingerprint FROM knowledge_documents d
	    JOIN knowledge_document_versions v ON v.document_id=d.id AND v.number=1
	    WHERE d.space_id=? AND d.kb_id=? AND d.created_by=? AND d.url_import_key=?`, s.Space, s.KB, actorID, key).Row().Scan(&id, &versionID, &fingerprint)
	if err != nil {
		return governance.Document{}, governance.DocumentVersion{}, "", notFound(err)
	}
	d, err := t.Document(ctx, s, id)
	if err != nil {
		return d, governance.DocumentVersion{}, "", err
	}
	if d.Latest.ID == versionID {
		return d, d.Latest, fingerprint, nil
	}
	v, err := t.DocumentVersion(ctx, s, versionID)
	return d, v, fingerprint, err
}

const versionReadJoin = ` JOIN knowledge_accounts vu ON vu.id=v.created_by JOIN knowledge_documents d ON d.id=v.document_id ` + publicationJoin

// loadCurrentVersions 在同一快照批量装配与最新版本不同的生效版本。
func (t txStore) loadCurrentVersions(ctx context.Context, s governance.DocumentScope, items []governance.Document) error {
	ids := make([]string, 0)
	byID := make(map[string]*governance.Document)
	for i := range items {
		d := &items[i]
		if d.Current == nil {
			continue
		}
		if d.Current.ID == d.Latest.ID {
			v := d.Latest
			d.Current = &v
			continue
		}
		ids = append(ids, d.Current.ID)
		byID[d.Current.ID] = d
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+formalVersionCols+` FROM knowledge_document_versions v `+versionReadJoin+` WHERE v.space_id=? AND v.kb_id=? AND v.id IN ?`, s.Space, s.KB, ids).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v governance.DocumentVersion
		if err := rows.Scan(versionCols(&v)...); err != nil {
			return err
		}
		byID[v.ID].Current = &v
		delete(byID, v.ID)
	}
	if len(byID) != 0 {
		return errors.New("缺少生效版本")
	}
	return rows.Err()
}

// DocumentVersions 先验证文档归属，再返回当前同库文档的版本。
func (t txStore) DocumentVersions(ctx context.Context, s governance.DocumentScope, id string) ([]governance.DocumentVersion, error) {
	if _, err := t.Document(ctx, s, id); err != nil {
		return nil, err
	}
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+formalVersionCols+` FROM knowledge_document_versions v `+versionReadJoin+`
	    WHERE v.space_id=? AND v.kb_id=? AND v.document_id=? ORDER BY v.number DESC`, s.Space, s.KB, id).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]governance.DocumentVersion, 0)
	for rows.Next() {
		var v governance.DocumentVersion
		if err := rows.Scan(versionCols(&v)...); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DocumentVersion 通过空间、库和版本 UUID 确认归属并读出版本记录。
func (t txStore) DocumentVersion(ctx context.Context, s governance.DocumentScope, id string) (v governance.DocumentVersion, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT `+formalVersionCols+` FROM knowledge_document_versions v `+versionReadJoin+`
	    WHERE v.space_id=? AND v.kb_id=? AND v.id=?`, s.Space, s.KB, id).Row().Scan(versionCols(&v)...)
	return v, notFound(err)
}

const attemptCols = `a.id,a.version_id,a.number,a.actor_id,au.display_name,au.status,a.request_id,a.trigger,a.parser_strategy_id,a.parser_config_version,a.status,a.created_at,a.started_at,a.finished_at,COALESCE(a.lease_id::text,''),a.lease_until`

func attemptScan(a *governance.DocumentAttempt) []any {
	return []any{&a.ID, &a.VersionID, &a.Number, &a.Actor.ID, &a.Actor.DisplayName, &a.Actor.Status, &a.RequestID, &a.Trigger, &a.ParserStrategyID, &a.ParserConfigVersion, &a.Status, &a.CreatedAt, &a.StartedAt, &a.FinishedAt, &a.Lease, &a.LeaseUntil}
}

// DocumentAttempts 返回已鉴权版本的尝试历史。
func (t txStore) DocumentAttempts(ctx context.Context, id string) ([]governance.DocumentAttempt, error) {
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+attemptCols+` FROM knowledge_document_attempts a JOIN knowledge_accounts au ON au.id=a.actor_id WHERE a.version_id=? ORDER BY a.number DESC`, id).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]governance.DocumentAttempt, 0)
	for rows.Next() {
		var a governance.DocumentAttempt
		if err := rows.Scan(attemptScan(&a)...); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DerivedBlocks 查询已授权版本的派生正文，按序号游标返回有限结果。
func (t txStore) DerivedBlocks(ctx context.Context, id string, chunks bool, after, limit int, q string) ([]governance.DerivedBlock, error) {
	table, fields := "knowledge_document_blocks", "'',ordinal,body,source,structure,'[]'::jsonb"
	if chunks {
		table, fields = "knowledge_document_chunks", "id::text,ordinal,body,source,'{}'::jsonb,source_spans"
	}
	rows, err := t.db.WithContext(ctx).Raw(`SELECT `+fields+` FROM `+table+`
	    WHERE version_id=? AND ordinal>? AND strpos(lower(body),lower(?))>0 ORDER BY ordinal LIMIT ?`, id, after, q, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]governance.DerivedBlock, 0)
	for rows.Next() {
		var b governance.DerivedBlock
		var source, structure, spans []byte
		if err := rows.Scan(&b.ID, &b.Ordinal, &b.Text, &source, &structure, &spans); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(source, &b.Source); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(structure, &b.Structure); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(spans, &b.Spans); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

const findDuplicate = `SELECT document_id FROM knowledge_document_versions WHERE space_id=? AND kb_id=? AND sha256=? AND NOT dedup_released AND superseded_seq IS NULL AND status IN ('queued','processing','completed')`

// ReparseVersion 按空间、库、文档和请求键查找先前提交的重解析。
func (t txStore) ReparseVersion(ctx context.Context, s governance.DocumentScope, id, key string) (v governance.DocumentVersion, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT `+formalVersionCols+` FROM knowledge_document_versions v `+versionReadJoin+`
	    WHERE v.space_id=? AND v.kb_id=? AND v.document_id=? AND v.reparse_key=?`, s.Space, s.KB, id, key).Row().Scan(versionCols(&v)...)
	return v, notFound(err)
}

// versionHashReleased 在治理锁内确认有效哈希归属；同文档重解析允许共用占位。
func versionHashReleased(db *gorm.DB, v governance.DocumentVersion) (bool, error) {
	var id string
	err := db.Raw(findDuplicate, v.Scope.Space, v.Scope.KB, v.SHA256).Row().Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if v.OriginalID != "" && id == v.DocumentID {
		return true, nil
	}
	return false, governance.DuplicateDocumentError{DocumentID: id}
}

// InsertDocument 在同一个治理写事务登记新文档及排队尝试；重复文件返回已有文档 ID。
func (t txStore) InsertDocument(ctx context.Context, d governance.Document, a governance.DocumentAttempt, source *governance.URLImportSource) error {
	db := t.db.WithContext(ctx)
	tags, err := json.Marshal(d.Tags)
	if err != nil {
		return err
	}
	// 1. 批次可以在重复后继续写跳过项；回滚到保存点，避免提交没有版本的文档。
	return db.Transaction(func(savepoint *gorm.DB) error {
		var key, fingerprint string
		if source != nil {
			key, fingerprint = source.Key, source.Fingerprint
		}
		if err := savepoint.Exec(`INSERT INTO knowledge_documents(id,space_id,kb_id,title,tags,created_by,created_at,updated_at,source_url,url_import_key,url_import_fingerprint)
		    VALUES(?,?,?,?,?::jsonb,?,?,?,NULLIF(?,''),NULLIF(?,'')::uuid,NULLIF(?,''))`, d.ID, d.Scope.Space, d.Scope.KB, d.Title, string(tags), d.Creator.ID, d.CreatedAt, d.UpdatedAt, d.SourceURL, key, fingerprint).Error; err != nil {
			return err
		}
		return (txStore{savepoint}).InsertVersion(ctx, d.Latest, a)
	})
}

// InsertVersion 写入不可变新版、尝试和更新时间；同库有效哈希冲突时返回重复文档。
func (t txStore) InsertVersion(ctx context.Context, v governance.DocumentVersion, a governance.DocumentAttempt) error {
	db := t.db.WithContext(ctx)
	released, err := versionHashReleased(db, v)
	if err != nil {
		return err
	}
	res := db.Exec(`INSERT INTO knowledge_document_versions(id,space_id,kb_id,document_id,number,filename,sha256,size_bytes,created_at,created_by,status,attempt,original_version_id,reparse_key,dedup_released)
	    VALUES(?,?,?,?,?,?,?,?,?,?,?,?,NULLIF(?,'')::uuid,NULLIF(?,'')::uuid,?) ON CONFLICT (space_id,kb_id,sha256) WHERE NOT dedup_released AND superseded_seq IS NULL AND status IN ('queued','processing','completed') DO NOTHING`, v.ID, v.Scope.Space, v.Scope.KB, v.DocumentID, v.Number, v.Filename, v.SHA256, v.Size, v.CreatedAt, v.Creator.ID, v.Status, v.Attempt, v.OriginalID, v.ReparseKey, released)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		var id string
		if err := db.Raw(findDuplicate, v.Scope.Space, v.Scope.KB, v.SHA256).Row().Scan(&id); err != nil {
			return err
		}
		return governance.DuplicateDocumentError{DocumentID: id}
	}
	if err := db.Exec(`UPDATE knowledge_documents SET updated_at=? WHERE id=?`, v.CreatedAt, v.DocumentID).Error; err != nil {
		return err
	}
	return insertAttempt(db, a)
}

// WithdrawDocument 写入撤下记录、释放去重资格与未完成预留，不删除历史版本或原件。
func (t txStore) WithdrawDocument(ctx context.Context, s governance.DocumentScope, id string, w governance.DocumentWithdrawal) error {
	db := t.db.WithContext(ctx)
	res := db.Exec(`UPDATE knowledge_documents SET withdrawn_at=?,withdrawn_by=?,withdrawal_reason=?,updated_at=?,restore_attempt_id=NULL WHERE space_id=? AND kb_id=? AND id=?`, w.At, w.By.ID, w.Reason, w.At, s.Space, s.KB, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return governance.ErrDocumentState
	}
	// 1. 撤下后不再占用有效哈希，历史原件仍按原版本保留。
	if err := db.Exec(`UPDATE knowledge_document_versions SET dedup_released=true WHERE space_id=? AND kb_id=? AND document_id=? AND NOT dedup_released`, s.Space, s.KB, id).Error; err != nil {
		return err
	}
	// 2. 同事务取消解析租约；即使稍后恢复，旧尝试也不能重新提交产物。
	if err := db.Exec(`DELETE FROM knowledge_chunk_projections p USING knowledge_document_chunks c,knowledge_document_versions v
	    WHERE p.chunk_id=c.id AND c.version_id=v.id AND v.document_id=?`, id).Error; err != nil {
		return err
	}
	if err := db.Exec(`UPDATE knowledge_document_attempts a SET status='cancelled',error_code='document_withdrawn',finished_at=?,lease_id=NULL,lease_until=NULL
	    FROM knowledge_document_versions v WHERE v.id=a.version_id AND v.document_id=? AND a.status IN ('queued','processing')`, w.At, id).Error; err != nil {
		return err
	}
	if err := db.Exec(`UPDATE knowledge_document_versions SET status='cancelled',error_code='document_withdrawn' WHERE document_id=? AND status IN ('queued','processing')`, id).Error; err != nil {
		return err
	}
	// 3. 权威撤下过滤保护残留投影，同事务释放预留并以更高写版本登记清理。
	if err := db.Exec(`UPDATE knowledge_publications p SET status='blocked',failure_code='document_withdrawn',seq=NULL,target=NULL,
	    acknowledged_ordinal=0,closed_ordinal=0,lease_id=NULL,lease_until=NULL FROM knowledge_document_attempts a
	    JOIN knowledge_document_versions v ON v.id=a.version_id WHERE p.attempt_id=a.id AND v.document_id=? AND p.status<>'completed'`, id).Error; err != nil {
		return err
	}
	return t.resetWithdrawalCleanup(ctx, s, id, w.At)
}

func insertAttempt(db *gorm.DB, a governance.DocumentAttempt) error {
	// 1. 旧调用方不需要感知策略切换，但新 Attempt 必须在同一事务内锁定当前快照。
	if a.ParserStrategyID == "" || a.ParserConfigVersion < 1 {
		if err := db.Raw(`SELECT active_strategy_id,version FROM knowledge_parser_settings WHERE singleton=true`).Row().Scan(&a.ParserStrategyID, &a.ParserConfigVersion); err != nil {
			return err
		}
	}
	// 2. 策略标识和配置版本与 Attempt 一起提交，后续 Worker 只信任这两个字段。
	return db.Exec(`INSERT INTO knowledge_document_attempts(id,version_id,number,actor_id,request_id,trigger,parser_strategy_id,parser_config_version,status,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, a.ID, a.VersionID, a.Number, a.Actor.ID, a.RequestID, a.Trigger, a.ParserStrategyID, a.ParserConfigVersion, a.Status, a.CreatedAt).Error
}

// QueueRetry 将目标失败版本重新置为待处理，并写入新的尝试 ID。
func (t txStore) QueueRetry(ctx context.Context, v governance.DocumentVersion, a governance.DocumentAttempt) error {
	db := t.db.WithContext(ctx)
	released, err := versionHashReleased(db, v)
	var duplicate governance.DuplicateDocumentError
	if errors.As(err, &duplicate) {
		return governance.ErrDocumentState
	}
	if err != nil {
		return err
	}
	res := db.Exec(`UPDATE knowledge_document_versions SET status='queued',attempt=?,error_code='',dedup_released=? WHERE id=? AND attempt=? AND status IN ('failed','cancelled')`, a.Number, released, v.ID, v.Attempt)
	var pg *pgconn.PgError
	if errors.As(res.Error, &pg) && pg.ConstraintName == "knowledge_document_live_hash" {
		return governance.ErrDocumentState
	}
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return governance.ErrDocumentState
	}
	if err := db.Exec(`UPDATE knowledge_documents SET updated_at=? WHERE id=?`, a.CreatedAt, v.DocumentID).Error; err != nil {
		return err
	}
	return insertAttempt(db, a)
}

// LoadAttempt 通过尝试 UUID 回查队列权威记录，不从队列接收空间或原件路径。
func (t txStore) LoadAttempt(ctx context.Context, id string) (a governance.DocumentAttempt, v governance.DocumentVersion, err error) {
	err = t.db.WithContext(ctx).Raw(`SELECT `+attemptCols+`,`+formalVersionCols+` FROM knowledge_document_attempts a
	    JOIN knowledge_accounts au ON au.id=a.actor_id JOIN knowledge_document_versions v ON v.id=a.version_id
	    `+versionReadJoin+`WHERE a.id=?`, id).Row().Scan(append(attemptScan(&a), versionCols(&v)...)...)
	return a, v, notFound(err)
}

// LeaseAttempt 设置任务租约和开始时间，并推进版本处理状态。
func (t txStore) LeaseAttempt(ctx context.Context, a governance.DocumentAttempt, at time.Time) error {
	db := t.db.WithContext(ctx)
	if err := db.Exec(`UPDATE knowledge_document_attempts SET status='processing',lease_id=?,lease_until=?,started_at=COALESCE(started_at,?) WHERE id=?`, a.Lease, a.LeaseUntil, at, a.ID).Error; err != nil {
		return err
	}
	return db.Exec(`UPDATE knowledge_document_versions SET status='processing' WHERE id=? AND attempt=?`, a.VersionID, a.Number).Error
}

// FinishAttempt 原子写入派生块、切片、尝试终态和版本终态；应用层已校验最新租约。
func (t txStore) FinishAttempt(ctx context.Context, a governance.DocumentAttempt, status, code string, b []ingest.Block, c []ingest.Chunk, at time.Time) error {
	db := t.db.WithContext(ctx)
	// 1. 使用批量参数写入，失败时不会留下可读的半套产物。
	if status == "completed" {
		blocks := make([]map[string]any, 0, len(b))
		chunks := make([]map[string]any, 0, len(c))
		for i, x := range b {
			blocks = append(blocks, map[string]any{"ordinal": i + 1, "body": x.Text, "source": x.Source, "structure": x.Structure})
		}
		for _, x := range c {
			chunks = append(chunks, map[string]any{"id": uuid.NewString(), "ordinal": x.Ordinal, "body": x.Text, "source": x.Source, "source_spans": x.Spans, "index_prefix": x.IndexPrefix, "index_text": x.IndexText})
		}
		for _, group := range []struct {
			items []map[string]any
			query string
		}{
			{blocks, `INSERT INTO knowledge_document_blocks(version_id,ordinal,body,source,structure) SELECT ?,ordinal,body,source,structure FROM jsonb_to_recordset(?::jsonb) AS x(ordinal int,body text,source jsonb,structure jsonb)`},
			{chunks, `INSERT INTO knowledge_document_chunks(version_id,id,ordinal,body,source,source_spans,index_prefix,index_text) SELECT ?,id,ordinal,body,source,source_spans,index_prefix,index_text FROM jsonb_to_recordset(?::jsonb) AS x(id uuid,ordinal int,body text,source jsonb,source_spans jsonb,index_prefix text,index_text text)`},
		} {
			raw, err := json.Marshal(group.items)
			if err != nil {
				return err
			}
			if err := db.Exec(group.query, a.VersionID, string(raw)).Error; err != nil {
				return err
			}
		}
	}
	// 2. 清租约并推进终态，与文档更新时间同事务提交。
	if err := db.Exec(`UPDATE knowledge_document_attempts SET status=?,error_code=?,finished_at=?,lease_until=NULL,lease_id=NULL WHERE id=?`, status, code, at, a.ID).Error; err != nil {
		return err
	}
	if err := db.Exec(`UPDATE knowledge_document_versions SET status=?,error_code=?,chunk_count=? WHERE id=? AND attempt=?`, status, code, len(c), a.VersionID, a.Number).Error; err != nil {
		return err
	}
	// 3. 发布任务与解析产物一起登记；通道和权限由发布阶段复核。
	if status == "completed" {
		if err := db.Exec(`INSERT INTO knowledge_publications(attempt_id,space_id,kb_id,next_at)
		    SELECT ?,v.space_id,v.kb_id,? FROM knowledge_document_versions v WHERE v.id=? AND v.attempt=?`,
			a.ID, at, a.VersionID, a.Number).Error; err != nil {
			return err
		}
	}
	return db.Exec(`UPDATE knowledge_documents SET updated_at=? WHERE id=(SELECT document_id FROM knowledge_document_versions WHERE id=?)`, at, a.VersionID).Error
}

// PendingDocumentAttempts 扫描待投递及租约已过期的尝试 UUID，不返回正文或路径。
func (s Store) PendingDocumentAttempts(ctx context.Context, limit int) ([]string, error) {
	var ids []string
	err := s.DB.WithContext(ctx).Raw(`SELECT id FROM knowledge_document_attempts WHERE status='queued' OR (status='processing' AND lease_until<now()) ORDER BY created_at,id LIMIT ?`, limit).Scan(&ids).Error
	return ids, err
}
