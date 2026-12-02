package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"myai-knowledge/internal/ingest"
)

// ParserSettings 读取 PostgreSQL 中唯一的当前解析策略配置。
func (s Store) ParserSettings(ctx context.Context) (ingest.ParserSettings, error) {
	var settings ingest.ParserSettings
	err := s.DB.WithContext(ctx).Raw(`SELECT active_strategy_id,version,COALESCE(updated_by::text,''),updated_at FROM knowledge_parser_settings WHERE singleton=true`).Row().Scan(&settings.ActiveStrategyID, &settings.Version, &settings.UpdatedBy, &settings.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, ingest.ErrParserStrategyUnavailable
	}
	return settings, err
}

// SetParserSettings 按配置版本原子切换策略，避免两个管理员互相覆盖。
func (s Store) SetParserSettings(ctx context.Context, expectedVersion int64, strategyID, actorID string) (ingest.ParserSettings, error) {
	var settings ingest.ParserSettings
	at := time.Now().UTC()
	row := s.DB.WithContext(ctx).Raw(`UPDATE knowledge_parser_settings SET active_strategy_id=?,version=version+1,updated_by=NULLIF(?,'')::uuid,updated_at=? WHERE singleton=true AND version=? RETURNING active_strategy_id,version,COALESCE(updated_by::text,''),updated_at`, strategyID, actorID, at, expectedVersion).Row()
	if err := row.Scan(&settings.ActiveStrategyID, &settings.Version, &settings.UpdatedBy, &settings.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return settings, ingest.ErrParserStrategyConflict
		}
		return settings, err
	}
	return settings, nil
}
