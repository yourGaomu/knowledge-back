// 使用已配置的图谱数据库执行，每个语句单独提交。
CREATE CONSTRAINT knowledge_graph_scope_id IF NOT EXISTS FOR (n:KnowledgeGraphScope) REQUIRE n.id IS UNIQUE;
CREATE CONSTRAINT knowledge_graph_source_id IF NOT EXISTS FOR (n:KnowledgeGraphSource) REQUIRE n.id IS UNIQUE;
CREATE CONSTRAINT knowledge_entity_id IF NOT EXISTS FOR (n:KnowledgeEntity) REQUIRE n.id IS UNIQUE;
CREATE CONSTRAINT knowledge_fact_id IF NOT EXISTS FOR (n:KnowledgeFact) REQUIRE n.id IS UNIQUE;
CREATE CONSTRAINT knowledge_graph_evidence_id IF NOT EXISTS FOR (n:KnowledgeGraphEvidence) REQUIRE n.id IS UNIQUE;
CREATE INDEX knowledge_graph_evidence_scope_cursor IF NOT EXISTS FOR (n:KnowledgeGraphEvidence) ON (n.space_id,n.kb_id,n.settings_version,n.id);
CREATE INDEX knowledge_graph_evidence_version_cursor IF NOT EXISTS FOR (n:KnowledgeGraphEvidence) ON (n.space_id,n.kb_id,n.settings_version,n.version_id,n.id);
CREATE INDEX knowledge_graph_entity_scope_cursor IF NOT EXISTS FOR (n:KnowledgeEntity) ON (n.space_id,n.kb_id,n.id);
