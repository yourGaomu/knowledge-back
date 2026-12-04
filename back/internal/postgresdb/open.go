package postgresdb

import (
	"context"
	"database/sql"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Open 使用 dsn 创建 GORM 句柄，并在 ctx 的期限内验证连接。成功后由调用方关闭返回的连接池。
func Open(ctx context.Context, dsn string) (*gorm.DB, *sql.DB, error) {
	// 1. 禁用 GORM 默认 SQL 日志，由调用边界通过日志工厂记录脱敏错误。
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		return nil, nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	// 2. 给共享连接池设置上限并验证可用性，避免在启动阶段无限等待。
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(4)
	pool.SetConnMaxIdleTime(5 * time.Minute)
	if err := pool.PingContext(ctx); err != nil {
		_ = pool.Close()
		return nil, nil, err
	}
	return db, pool, nil
}
