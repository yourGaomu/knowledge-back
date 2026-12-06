package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"myai-knowledge/internal/governance"
)

// ReadKB 将会话、成员、库与授权读取放入同一个 PostgreSQL 快照。
func (s Store) ReadKB(ctx context.Context, fn func(governance.KBReader) error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return fn(txStore{tx}) }, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

const kbColumns = `k.id,k.space_id,k.name,k.description,k.tags,k.status,k.visibility,k.bm25,k.vector,
    EXISTS(SELECT 1 FROM knowledge_kb_graph_settings g WHERE (g.space_id,g.kb_id)=(k.space_id,k.id) AND g.enabled) AS graph,
    k.created_by,u.display_name,k.created_at,k.updated_at,k.published_seq,COALESCE(k.publication_target,'') AS publication_target,COALESCE(k.vector_profile_hash,'') AS vector_profile_hash,COALESCE(k.vector_publication_target,'') AS vector_publication_target,
    EXISTS(SELECT 1 FROM knowledge_kb_embedding_settings e JOIN knowledge_kb_embedding_rebuilds j ON j.id=e.pending_rebuild_id
        WHERE e.space_id=k.space_id AND e.kb_id=k.id AND j.status IN ('pending','running','ready')) AS reindexing`

// KB 按空间和 ID 读取未删除的知识库。
func (t txStore) KB(ctx context.Context, space, id string) (governance.KnowledgeBase, error) {
	row := t.db.WithContext(ctx).Raw(`SELECT `+kbColumns+` FROM knowledge_bases k JOIN knowledge_accounts u ON u.id=k.created_by
	    WHERE k.space_id=? AND k.id=? AND k.status<>'deleting'`, space, id).Row()
	kb, _, err := scanKB(row, false)
	return kb, notFound(err)
}

// KBs 按入参筛选当前成员可见的库，返回有序结果及下一页探测项。
func (t txStore) KBs(ctx context.Context, space, user, role string, f governance.KBFilter) ([]governance.KnowledgeBase, error) {
	// 1. 使用白名单选择排序表达式，管理视图不使用正文侧统计。
	key, order, op := "k.updated_at", "DESC", "<"
	if strings.HasPrefix(f.Sort, "name") {
		key = "lower(k.name)"
	}
	if strings.HasPrefix(f.Sort, "documents") {
		key = "(SELECT count(*) FROM knowledge_documents d WHERE d.space_id=k.space_id AND d.kb_id=k.id AND d.deleted_at IS NULL)"
	}
	if f.Sort == "name" || strings.HasSuffix(f.Sort, ":asc") {
		order, op = "ASC", ">"
	}
	// 2. 游标只从当前授权且匹配过滤条件的结果中定位，不使用其他空间或不可读库的排序值。
	rows, err := t.db.WithContext(ctx).Raw(`WITH eligible AS (
	    SELECT `+kbColumns+`,COALESCE(g.content_access,false),COALESCE(g.download_original,false),`+key+` AS sort_key
	    FROM knowledge_bases k JOIN knowledge_accounts u ON u.id=k.created_by
	    LEFT JOIN knowledge_base_grants g ON (g.space_id,g.kb_id,g.user_id)=(k.space_id,k.id,?::uuid)
	    WHERE k.space_id=? AND k.status<>'deleting' AND (?='' OR k.status=?)
	      AND (? OR k.visibility='space_members' OR g.content_access)
	      AND (strpos(lower(k.name),lower(?))>0 OR strpos(lower(k.description),lower(?))>0 OR strpos(k.id::text,lower(?))>0)
	) SELECT * FROM eligible e
	    WHERE NULLIF(?,'') IS NULL OR (e.sort_key,e.id) `+op+` (SELECT c.sort_key,c.id FROM eligible c WHERE c.id=NULLIF(?,'')::uuid)
	    ORDER BY e.sort_key `+order+`,e.id `+order+` LIMIT ?`, user, space, f.Status, f.Status, f.Management, f.Query, f.Query, f.Query, f.After, f.After, f.Limit+1).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.KnowledgeBase, 0, f.Limit+1)
	for rows.Next() {
		kb, grant, err := scanKB(rows, true)
		if err != nil {
			return nil, err
		}
		kb.Access = governance.EffectiveKBAccess(role, kb.Visibility, grant)
		items = append(items, kb)
	}
	return items, rows.Err()
}

// CountReadableKBs 以空库内容授权规则统计空间总览可见的知识库。
func (t txStore) CountReadableKBs(ctx context.Context, space, user string) (int, error) {
	var count int
	err := t.db.WithContext(ctx).Raw(`SELECT count(*) FROM knowledge_bases k
	    LEFT JOIN knowledge_base_grants g ON (g.space_id,g.kb_id,g.user_id)=(k.space_id,k.id,?::uuid)
	    WHERE k.space_id=? AND k.status<>'deleting' AND (k.visibility='space_members' OR g.content_access)`, user, space).Row().Scan(&count)
	return count, err
}

func scanKB(row scanner, withGrant bool) (governance.KnowledgeBase, governance.KBGrant, error) {
	var kb governance.KnowledgeBase
	var grant governance.KBGrant
	var tags []byte
	var key any
	cols := []any{&kb.ID, &kb.SpaceID, &kb.Name, &kb.Description, &tags, &kb.Status, &kb.Visibility, &kb.Channels.BM25, &kb.Channels.Vector, &kb.Channels.Graph, &kb.Creator.ID, &kb.Creator.DisplayName, &kb.CreatedAt, &kb.UpdatedAt, &kb.PublishedSeq, &kb.PublicationTarget, &kb.VectorProfileHash, &kb.VectorTarget, &kb.Reindexing}
	if withGrant {
		cols = append(cols, &grant.ContentAccess, &grant.DownloadOriginal, &key)
	}
	if err := row.Scan(cols...); err != nil {
		return kb, grant, err
	}
	return kb, grant, json.Unmarshal(tags, &kb.Tags)
}

// SaveKB 保存业务校验后的库基础信息，映射同空间重名约束。
func (t txStore) SaveKB(ctx context.Context, kb governance.KnowledgeBase, create bool) error {
	tags, err := json.Marshal(kb.Tags)
	if err != nil {
		return err
	}
	db := t.db.WithContext(ctx)
	if create {
		err = db.Exec(`INSERT INTO knowledge_bases(space_id,id,name,description,tags,status,visibility,bm25,vector,graph,created_by,created_at,updated_at,vector_profile_hash)
		    VALUES(?,?,?,?,?::jsonb,?,?,?,?,?,?,?,?,NULLIF(?,'') )`, kb.SpaceID, kb.ID, kb.Name, kb.Description, string(tags), kb.Status, kb.Visibility, kb.Channels.BM25, kb.Channels.Vector, kb.Channels.Graph, kb.Creator.ID, kb.CreatedAt, kb.UpdatedAt, kb.VectorProfileHash).Error
	} else {
		err = db.Exec(`UPDATE knowledge_bases SET name=?,description=?,tags=?::jsonb,visibility=?,updated_at=? WHERE space_id=? AND id=?`, kb.Name, kb.Description, string(tags), kb.Visibility, kb.UpdatedAt, kb.SpaceID, kb.ID).Error
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "knowledge_bases_space_name" {
		return governance.ErrNameTaken
	}
	return err
}

// Grant 返回指定用户的两项授权；未授权时返回空授权。
func (t txStore) Grant(ctx context.Context, space, kb, user string) (governance.KBGrant, error) {
	var grant governance.KBGrant
	err := t.db.WithContext(ctx).Raw(`SELECT g.content_access,g.download_original,u.id,u.display_name,g.granted_at
	    FROM knowledge_base_grants g JOIN knowledge_accounts u ON u.id=g.granted_by
	    WHERE g.space_id=? AND g.kb_id=? AND g.user_id=?`, space, kb, user).Row().
		Scan(&grant.ContentAccess, &grant.DownloadOriginal, &grant.GrantedBy.ID, &grant.GrantedBy.DisplayName, &grant.GrantedAt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return grant, err
}

// Grants 返回该库中的有效成员显式授权及授权人摘要，不包含正文信息。
func (t txStore) Grants(ctx context.Context, space, kb string) ([]governance.KBGrant, error) {
	rows, err := t.db.WithContext(ctx).Raw(`SELECT u.id,u.display_name,u.email,m.role,g.content_access,g.download_original,actor.id,actor.display_name,g.granted_at
	    FROM knowledge_base_grants g JOIN knowledge_memberships m ON (m.space_id,m.user_id)=(g.space_id,g.user_id)
	    JOIN knowledge_accounts u ON u.id=g.user_id AND u.status='active'
	    JOIN knowledge_accounts actor ON actor.id=g.granted_by
	    WHERE g.space_id=? AND g.kb_id=? ORDER BY u.id`, space, kb).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.KBGrant, 0)
	for rows.Next() {
		var g governance.KBGrant
		if err := rows.Scan(&g.Member.User.ID, &g.Member.User.DisplayName, &g.Member.User.Email, &g.Member.Role, &g.ContentAccess, &g.DownloadOriginal, &g.GrantedBy.ID, &g.GrantedBy.DisplayName, &g.GrantedAt); err != nil {
			return nil, err
		}
		items = append(items, g)
	}
	return items, rows.Err()
}

// ListTags 接收已授权的空间/知识库 UUID、可选子串 query 和 limit，读取非删除库内非撤下文档标签；返回计数降序、名称稳定排序的结果。
func (t txStore) ListTags(ctx context.Context, space, kb, query string, limit int) ([]governance.TagCount, error) {
	// 1. 以 PostgreSQL 文档标签为权威来源；归档库仍可只读筛选，删除中知识库和已撤下文档不参与统计。
	rows, err := t.db.WithContext(ctx).Raw(`SELECT tag, count(DISTINCT document_id)::int
	    FROM (
        SELECT d.id AS document_id, jsonb_array_elements_text(d.tags) AS tag
	        FROM knowledge_documents d
	        JOIN knowledge_bases k ON (k.space_id,k.id)=(d.space_id,d.kb_id)
        WHERE d.space_id=? AND d.kb_id=? AND k.status<>'deleting' AND d.withdrawn_at IS NULL AND d.deleted_at IS NULL
	    ) scoped_tags
	    WHERE (?='' OR strpos(lower(tag),lower(?))>0)
	    GROUP BY tag ORDER BY count(DISTINCT document_id) DESC,tag LIMIT ?`, space, kb, query, query, limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]governance.TagCount, 0)
	// 2. 扫描受限候选并传播数据库错误；空结果返回非空切片，方便 JSON 序列化为 []。
	for rows.Next() {
		var item governance.TagCount
		if err := rows.Scan(&item.Name, &item.Count); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// SaveGrant 替换显式授权；两项均取消时删除行，成员移除由复合外键级联清理。
func (t txStore) SaveGrant(ctx context.Context, space, kb string, g governance.KBGrant) error {
	db := t.db.WithContext(ctx)
	if !g.ContentAccess && !g.DownloadOriginal {
		return db.Exec(`DELETE FROM knowledge_base_grants WHERE space_id=? AND kb_id=? AND user_id=?`, space, kb, g.Member.User.ID).Error
	}
	return db.Exec(`INSERT INTO knowledge_base_grants(space_id,kb_id,user_id,content_access,download_original,granted_by,granted_at)
	    VALUES(?,?,?,?,?,?,?) ON CONFLICT (space_id,kb_id,user_id) DO UPDATE SET content_access=excluded.content_access,
	    download_original=excluded.download_original,granted_by=excluded.granted_by,granted_at=excluded.granted_at`, space, kb, g.Member.User.ID, g.ContentAccess, g.DownloadOriginal, g.GrantedBy.ID, g.GrantedAt).Error
}

// AuditKB 将一次成功变更连同前后值写入治理事务；失败时返回数据库错误。
func (t txStore) AuditKB(ctx context.Context, actor, space, kb, requestID, action, target string, changes map[string]any) error {
	return t.AuditKBResult(ctx, actor, space, kb, requestID, action, target, "success", changes)
}

// AuditKBResult 保存调用结果和关联标识，changes 仅含脱敏元数据。
func (t txStore) AuditKBResult(ctx context.Context, actor, space, kb, requestID, action, target, result string, changes map[string]any) error {
	metadata := governance.AuditMetadataFromContext(ctx)
	body, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	ref, actorType, actorName := auditActor(metadata, actor)
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit(actor_id,actor_ref,actor_type,actor_name,space_id,kb_id,request_id,action,target_id,resource_type,result,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),?,?,?,?,?,?,?,NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`, actor, ref, actorType, actorName, space, kb,
		requestID, action, target, governance.AuditResourceType(action), result, metadata.IP, metadata.UserAgent, string(body)).Error
}

// AuditEmbeddingCall 以空间范围写入向量模型调用及用量，知识库范围存入脱敏数组。
func (t txStore) AuditEmbeddingCall(ctx context.Context, actor, space, requestID, outcome string, kbIDs []string, details map[string]any) error {
	metadata := governance.AuditMetadataFromContext(ctx)
	if requestID == "" {
		requestID = metadata.RequestID
	}
	changes := make(map[string]any, len(details)+1)
	for key, value := range details {
		changes[key] = value
	}
	changes["kb_ids"] = slices.Clone(kbIDs)
	body, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	var actorID any
	actorType, actorRef, actorName := "system", "embedding_worker", ""
	if actor != "" {
		actorID = actor
		actorRef, actorType, actorName = auditActor(metadata, actor)
	}
	return t.db.WithContext(ctx).Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,kb_id,request_id,action,target_id,resource_type,result,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),?,NULLIF(?,'')::uuid,NULLIF(?,'')::uuid,'kb.embedding.call',NULL,'knowledge_base',?,NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`,
		actorID, actorRef, actorType, actorName, space, "", requestID, outcome, metadata.IP, metadata.UserAgent, string(body)).Error
}

// AuditHTTPFailure 保存已认证 REST 失败/拒绝，仅写入路由模板和响应状态等脱敏摘要。
func (t txStore) AuditHTTPFailure(ctx context.Context, actor, requestID, action, method, route string, status int, outcome string, scope governance.AuditRequestMetadata) error {
	ref, actorType, actorName := auditActor(scope, actor)
	body, err := json.Marshal(map[string]any{"method": method, "route": route, "status": status})
	if err != nil {
		return err
	}
	db := t.db.WithContext(ctx)
	return db.Exec(`INSERT INTO knowledge_governance_audit
	    (actor_id,actor_ref,actor_type,actor_name,space_id,kb_id,request_id,action,target_id,resource_type,result,ip,user_agent,changes)
	    VALUES(?,?,?,NULLIF(?,''),
	      (SELECT id FROM knowledge_spaces WHERE id=NULLIF(?,'')::uuid),
	      (SELECT id FROM knowledge_bases WHERE space_id=NULLIF(?,'')::uuid AND id=NULLIF(?,'')::uuid),
	      NULLIF(?,'')::uuid,?,NULL,'api_request',?,NULLIF(?,'')::inet,NULLIF(?,''),?::jsonb)`,
		actor, ref, actorType, actorName, scope.SpaceID, scope.SpaceID, scope.KBID, requestID, action, outcome,
		scope.IP, scope.UserAgent, string(body)).Error
}
