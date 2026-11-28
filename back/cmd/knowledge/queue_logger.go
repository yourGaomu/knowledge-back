package main

import (
	"log/slog"
	"os"
)

// queueLogger 将 Asynq 的日志级别接入日志工厂，不转发可能含连接信息或任务内容的依赖原文。
type queueLogger struct{ logger *slog.Logger }

func (l queueLogger) Debug(...any) { l.logger.Debug("队列调试事件", "event", "queue.debug") }
func (l queueLogger) Info(...any)  { l.logger.Info("队列运行状态更新", "event", "queue.info") }
func (l queueLogger) Warn(...any)  { l.logger.Warn("队列报告警告", "event", "queue.warn") }
func (l queueLogger) Error(...any) { l.logger.Error("队列报告错误", "event", "queue.error") }
func (l queueLogger) Fatal(...any) {
	l.logger.Error("队列发生不可恢复的错误，进程退出", "event", "queue.fatal")
	os.Exit(1)
}
