package governance

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/hibiken/asynq"
	"myai-knowledge/internal/embeddingprofile"
	"myai-knowledge/internal/modelruntime"
)

const EmbeddingActivationTask = "knowledge:embedding-activation"

// Activate 接收 ready 重建的 UUID，先校验远程物理索引，再在治理事务中切换。
// 源数据仍在变化时保留待应用状态，下次调度重新确认。
func (w *EmbeddingBackfillWorker) Activate(ctx context.Context, task *asynq.Task) error {
	var payload documentJob
	if json.Unmarshal(task.Payload(), &payload) != nil || !kbUUID(payload.ID) {
		return asynq.SkipRetry
	}
	// 1. 获取可切换配置，在事务外检查物理映射和 UUID。
	var work EmbeddingBackfill
	err := w.auth.store.ReadKB(ctx, func(r KBReader) (err error) {
		work, err = r.LoadEmbeddingBackfill(ctx, payload.ID)
		return err
	})
	if errors.Is(err, ErrNotFound) || err == nil && (work.Job.Status != "ready" || !work.BaseDone || now().Before(work.Due)) {
		return nil
	}
	if err != nil {
		return w.activationFailure(ctx, work, payload.ID, "read_failed", err)
	}
	job := work.Job
	hash, err := job.Profile.Hash()
	if err != nil || hash != job.ProfileHash || work.ShadowTarget == "" {
		return w.activationFailure(ctx, work, payload.ID, "profile_mismatch", ErrVectorUnavailable)
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	name := embeddingprofile.ShadowIndexName(hash, job.ID)
	index, err := w.indexes.OpenShadow(bounded, name, work.ShadowTarget, job.Profile, nil)
	if err == nil {
		if index == nil || index.Destination() != work.ShadowTarget || index.ProfileHash() != hash {
			err = ErrVectorUnavailable
		} else {
			err = index.Check(bounded)
		}
	}
	cancel()
	if err != nil {
		return w.activationFailure(ctx, work, payload.ID, "shadow_unavailable", err)
	}
	// 2. 复核当前端点和外发授权。切换、任务改派与审计在同一个治理事务完成。
	err = w.auth.store.InWrite(ctx, func(tx Tx) error {
		current, err := tx.LoadEmbeddingBackfill(ctx, payload.ID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.Job.Status != "ready" || !current.BaseDone || current.Scope != work.Scope ||
			!current.Due.Equal(work.Due) || !samePublicationBinding(&current.Job, &work.Job) {
			return nil
		}
		endpoint, _, err := resolveKBModel(ctx, tx, work.Scope.Space, job.Binding, string(modelruntime.Embed), true, false)
		if err != nil {
			return err
		}
		if endpoint.Adapter != job.Profile.Provider {
			return ErrEgressNotAuthorized
		}
		applied, err := tx.ActivateEmbeddingRebuild(ctx, work, now())
		if err != nil || !applied {
			return err
		}
		return tx.AuditKB(ctx, job.RequestedBy, work.Scope.Space, work.Scope.KB, job.RequestID, "kb.embedding.rebuild.activate", work.Scope.KB,
			map[string]any{"rebuild_id": job.ID, "profile_hash": hash})
	})
	if err != nil {
		code := "activation_failed"
		if errors.Is(err, ErrEgressNotAuthorized) || errors.Is(err, ErrEndpointNotApproved) || errors.Is(err, ErrModelCredentialStale) || errors.Is(err, ErrCredentialInvalid) {
			code = "authorization_or_source_changed"
		}
		return w.activationFailure(ctx, work, payload.ID, code, err)
	}
	return nil
}

func (w *EmbeddingBackfillWorker) activationFailure(ctx context.Context, work EmbeddingBackfill, id, code string, err error) error {
	w.log("向量索引切换未确认", id, work.Job.RequestID, code, err)
	if work.Job.Status == "ready" && ctx.Err() == nil {
		// 1. 故障任务暂缓，让后续知识库可以进入队列；并发重放的新状态不受旧故障影响。
		if saveErr := w.auth.store.InWrite(ctx, func(tx Tx) error {
			return tx.DeferEmbeddingActivation(ctx, work, code, now().Add(30*time.Second))
		}); saveErr != nil {
			w.log("向量索引切换重试时间未保存", id, work.Job.RequestID, "retry_schedule_failed", saveErr)
		}
	}
	return errors.New("向量索引切换未确认")
}
