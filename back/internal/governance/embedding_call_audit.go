package governance

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/modelruntime"
)

type embeddingUsageAuditKey struct{}

type embeddingUsageAudit struct {
	auth        *Service
	actor       *string
	space       string
	kbIDs       []string
	binding     modelruntime.Binding
	profileHash string
	flow        string
	ledger      *modelprovider.EmbeddingUsageLedger
}

// withEmbeddingUsageAudit 为单次受信 Embedding 业务操作绑定用量账本和审计范围。
func withEmbeddingUsageAudit(ctx context.Context, auth *Service, actor *string, space string, kbIDs []string, binding modelruntime.Binding, profileHash, flow string) (context.Context, *embeddingUsageAudit) {
	ledger := modelprovider.NewEmbeddingUsageLedger()
	call := &embeddingUsageAudit{auth: auth, actor: actor, space: space, kbIDs: slices.Clone(kbIDs), binding: binding,
		profileHash: profileHash, flow: flow, ledger: ledger}
	ctx = modelprovider.WithEmbeddingUsageRecorder(ctx, ledger)
	return context.WithValue(ctx, embeddingUsageAuditKey{}, call), call
}

// recordEmbeddingUsageAudit 在 Provider 至少被调用一次后持久化脱敏用量及操作结果。
func recordEmbeddingUsageAudit(ctx context.Context, operationErr error) error {
	call, _ := ctx.Value(embeddingUsageAuditKey{}).(*embeddingUsageAudit)
	if call == nil || call.auth == nil || call.ledger == nil {
		return nil
	}
	summary := call.ledger.Snapshot()
	if summary.Calls == 0 {
		return nil
	}
	requestID := AuditMetadataFromContext(ctx).RequestID
	outcome, details := embeddingAuditDetails(call, summary, operationErr)
	actor := ""
	if call.actor != nil {
		actor = *call.actor
	}
	// 1. 网络请求已结束；即使请求方断开，也要独立完成用量和结果审计。
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return call.auth.store.InWrite(auditCtx, func(tx Tx) error {
		return tx.AuditEmbeddingCall(auditCtx, actor, call.space, requestID, outcome, call.kbIDs, details)
	})
}

// embeddingAuditDetails 只导出聚合用量、覆盖数和调用身份，不包含文本、查询或向量内容。
func embeddingAuditDetails(call *embeddingUsageAudit, summary modelprovider.EmbeddingUsageSnapshot, operationErr error) (string, map[string]any) {
	outcome := "success"
	if summary.FailedCalls > 0 {
		outcome = "failed"
	}
	if summary.DeniedCalls > 0 {
		outcome = "denied"
	}
	details := map[string]any{"call_id": uuid.NewString(), "flow": call.flow, "kb_ids": slices.Clone(call.kbIDs),
		"adapter": call.binding.Adapter, "model_id": call.binding.Model, "profile_hash": call.profileHash,
		"embedding_calls": summary.Calls, "usage_reported_calls": summary.ReportedCalls,
		"usage_unknown_calls":    summary.Calls - summary.ReportedCalls,
		"failed_embedding_calls": summary.FailedCalls, "denied_embedding_calls": summary.DeniedCalls,
		"operation_failed":            operationErr != nil,
		"input_tokens_reported_calls": summary.InputReportedCalls, "total_tokens_reported_calls": summary.TotalReportedCalls}
	if call.binding.EndpointID != "" {
		details["endpoint_id"] = call.binding.EndpointID
	}
	if call.binding.Version > 0 {
		details["endpoint_version"] = call.binding.Version
	}
	if summary.InputReportedCalls > 0 {
		details["input_tokens"] = summary.InputTokens
	}
	if summary.TotalReportedCalls > 0 {
		details["total_tokens"] = summary.TotalTokens
	}
	return outcome, details
}
