package governance

import "context"

// GraphStatusReader 提供已授权库的投影状态汇总。
type GraphStatusReader interface {
	// GraphStatusSummary 接收空间与知识库 UUID，返回当前各状态文档数及今日已预留的本库用量。
	GraphStatusSummary(context.Context, DocumentScope) (GraphStatusSummary, error)
	// GraphFailure 按已核权的生效版本读取最近的脱敏错误及暂停标记；没有失败时返回空值。
	GraphFailure(context.Context, DocumentScope, string) (GraphFailure, error)
}

// GraphFailure 是图谱证据页可以展示的脱敏任务状态。
type GraphFailure struct {
	Code   string `json:"code"`   // 稳定的脱敏失败码。
	Paused bool   `json:"paused"` // 自动重试已用尽，等待重新排队。
}

// GraphStatusSummary 只统计 PostgreSQL 可确认的文档状态与用量。
type GraphStatusSummary struct {
	Documents          map[string]int // 按前端已知图谱状态列出当前文档数，缺少状态补零。
	Calls              int            // 当日已预留的抽取请求数。
	InputBytes         int64          // 当日已预留的正文 UTF-8 字节数。
	UsageReportedCalls int            // 当日预留且已收到供应商 Token 用量的调用数。
	SettledCalls       int            // 当日预留且已记录调用结果的调用数。
	InputTokens        *int64         // 供应商报告的输入 Token 合计，无报告时为空。
	OutputTokens       *int64         // 供应商报告的输出 Token 合计，无报告时为空。
}

// GraphStatusSummary 确认当前空间成员与库内容授权，返回库级状态与用量。
func (s *SearchService) GraphStatusSummary(ctx context.Context, secret string, scope DocumentScope) (out GraphStatusSummary, err error) {
	err = s.Auth.kbRead(ctx, secret, scope.Space, func(r KBReader, actor User, m Membership) error {
		// 1. 与文档列表使用同一内容授权。
		if _, err := scopedKB(ctx, r, scope.Space, scope.KB, actor.ID, m.Role, false); err != nil {
			return err
		}
		out, err = r.GraphStatusSummary(ctx, scope)
		return err
	})
	return
}
