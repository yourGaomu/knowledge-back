-- 1. 平台共享密钥独立归属端点；空间 BYOK 表仍只存租户自有凭证。
CREATE TABLE knowledge_platform_model_credentials (
    id uuid PRIMARY KEY,
    endpoint_id uuid NOT NULL UNIQUE REFERENCES knowledge_model_endpoints(id) ON DELETE CASCADE,
    endpoint_version integer NOT NULL CHECK (endpoint_version > 0),
    revision bigint NOT NULL CHECK (revision > 0),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    masked_key text NOT NULL,
    envelope jsonb,
    status text NOT NULL CHECK (status IN ('active','invalid','revoked')),
    last_verify jsonb,
    created_by uuid NOT NULL REFERENCES knowledge_accounts(id),
    created_at timestamptz NOT NULL,
    rotated_at timestamptz,
    CHECK ((status='revoked' AND envelope IS NULL) OR
           (status<>'revoked' AND envelope IS NOT NULL AND jsonb_typeof(envelope)='object'))
);

-- 2. 凭证引用由 Go 在同一授权事务核验：必须属于当前空间或该空间可用的共享端点。
--    复合外键不能表达两种凭证所有者，因此移除单租户外键并由所有写入口执行权威检查。
ALTER TABLE knowledge_kb_rerank_settings
    DROP CONSTRAINT IF EXISTS knowledge_kb_rerank_settings_space_id_credential_id_fkey;
ALTER TABLE knowledge_kb_embedding_rebuilds
    DROP CONSTRAINT IF EXISTS knowledge_kb_embedding_rebuilds_space_id_credential_id_fkey;
ALTER TABLE knowledge_kb_graph_settings
    DROP CONSTRAINT IF EXISTS knowledge_kb_graph_settings_space_id_credential_id_fkey;

CREATE INDEX knowledge_platform_model_credentials_endpoint
    ON knowledge_platform_model_credentials(endpoint_id,status,revision);

-- 3. 恢复数据库层凭证归属约束：每个绑定必须引用同空间 BYOK 或当前获批范围内的活动共享凭证。
CREATE FUNCTION knowledge_validate_model_credential_binding() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    credential record;
BEGIN
    IF NEW.credential_id IS NULL THEN
        RETURN NEW;
    END IF;

    SELECT c.status,c.endpoint_id,c.endpoint_version
      INTO credential
      FROM knowledge_model_credentials c
     WHERE c.space_id=NEW.space_id AND c.id=NEW.credential_id
     FOR UPDATE;

    IF FOUND THEN
        IF credential.status<>'active' OR credential.endpoint_id<>NEW.endpoint_id OR credential.endpoint_version<>NEW.endpoint_version THEN
            RAISE EXCEPTION '空间模型凭证与绑定不匹配' USING ERRCODE='23503';
        END IF;
        RETURN NEW;
    END IF;

    SELECT c.status,c.endpoint_id,c.endpoint_version,e.allowed_spaces_mode,e.allowed_space_ids,e.status AS endpoint_status
      INTO credential
      FROM knowledge_platform_model_credentials c
      JOIN knowledge_model_endpoints e ON e.id=c.endpoint_id
     WHERE c.id=NEW.credential_id
     FOR UPDATE OF c;

    IF NOT FOUND OR credential.status<>'active' OR credential.endpoint_id<>NEW.endpoint_id OR
       credential.endpoint_version<>NEW.endpoint_version OR credential.endpoint_status<>'active' OR
       (credential.allowed_spaces_mode='selected' AND NOT jsonb_exists(credential.allowed_space_ids,NEW.space_id::text)) OR
       credential.allowed_spaces_mode NOT IN ('all','selected') THEN
        RAISE EXCEPTION '平台共享模型凭证不在当前空间授权范围' USING ERRCODE='23503';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER knowledge_kb_rerank_credential_scope
    BEFORE INSERT OR UPDATE OF space_id,endpoint_id,endpoint_version,credential_id ON knowledge_kb_rerank_settings
    FOR EACH ROW EXECUTE FUNCTION knowledge_validate_model_credential_binding();
CREATE TRIGGER knowledge_kb_graph_credential_scope
    BEFORE INSERT OR UPDATE OF space_id,endpoint_id,endpoint_version,credential_id ON knowledge_kb_graph_settings
    FOR EACH ROW EXECUTE FUNCTION knowledge_validate_model_credential_binding();
CREATE TRIGGER knowledge_kb_embedding_credential_scope
    BEFORE INSERT OR UPDATE OF space_id,endpoint_id,endpoint_version,credential_id ON knowledge_kb_embedding_rebuilds
    FOR EACH ROW EXECUTE FUNCTION knowledge_validate_model_credential_binding();

-- 4. 保留数据库级吊销/删除保护，即使未来出现绕过治理服务的写入路径也不允许破坏有效绑定。
CREATE FUNCTION knowledge_prevent_bound_model_credential_revocation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (TG_OP='DELETE' OR NEW.status='revoked') AND EXISTS (
        SELECT 1 FROM knowledge_model_credential_kb_bindings b WHERE b.credential_id=OLD.id
    ) THEN
        RAISE EXCEPTION '模型凭证仍被知识库绑定' USING ERRCODE='23503';
    END IF;
    IF TG_OP='DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER knowledge_space_credential_binding_guard
    BEFORE UPDATE OF status OR DELETE ON knowledge_model_credentials
    FOR EACH ROW EXECUTE FUNCTION knowledge_prevent_bound_model_credential_revocation();
CREATE TRIGGER knowledge_platform_credential_binding_guard
    BEFORE UPDATE OF status OR DELETE ON knowledge_platform_model_credentials
    FOR EACH ROW EXECUTE FUNCTION knowledge_prevent_bound_model_credential_revocation();
