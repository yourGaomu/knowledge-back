package governance

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const ChunkEditLimit = 4000 // 单次人工正文的字符上限。

var (
	ErrChunkRevision = errors.New("stale_chunk_revision")
	ErrChunkReadOnly = errors.New("read_only_version")
	ErrManualChanges = errors.New("manual_changes_unacknowledged")
)

type Chunk struct {
	DerivedBlock                 // 权威正文及不变的来源定位。
	Version      DocumentVersion // 所属文档版本。
	Revision     int             // 当前修订号，原始解析为 1。
	Edited       bool            // 是否存在人工正文。
	Editable     bool            // 该版本状态是否允许修订，操作者另需写权限。
	Disabled     *ChunkDisabled  // 启用时为空。
	UpdatedAt    time.Time       // 最近一次修改时间。
	UpdatedBy    User            // 最近一次修改的操作者，可为空。
	BM25         string          // 当前投影状态：n/a、pending 或 synced。
}

type ChunkDisabled struct {
	Code   string    // 受控的停用原因分类。
	Reason string    // 可选的停用原因备注。
	By     User      // 停用操作者。
	At     time.Time // 停用时间。
}

type ChunkChange struct {
	Kind     string // edit / disable / enable。
	Text     string // 人工正文，仅 edit 使用。
	Expected int    // edit 对应的预期修订号。
	Code     string // disable 对应的原因分类。
	Reason   string // 人工备注，不写运行日志。
}

type ChunkRevision struct {
	Number int       // 单调修订号。
	Kind   string    // original / edit / disable / enable。
	Text   *string   // 原始或人工修订的正文快照。
	Reason string    // 记录时的原因。
	Actor  User      // 对应操作者。
	At     time.Time // 修订时间。
}

type ChunkContext struct {
	Target    Chunk   // 调用者请求的当前有效切片。
	Before    []Chunk // 排序后的较早邻块，不包含停用块。
	After     []Chunk // 排序后的较晚邻块，不包含停用块。
	Truncated bool    // 是否因正文预算省略部分邻块。
}

type ChunkFilter struct {
	After  int    // 版本内序号游标。
	Limit  int    // 读取上限。
	Query  string // 权威正文内关键字。
	Status string // 启用状态，可为空。
	Edited bool   // 是否只返回人工正文。
}

type ManualChangeCounts struct {
	Edited   int `json:"edited_chunks"`   // 有人工正文的切片数。
	Disabled int `json:"disabled_chunks"` // 当前停用的切片数。
}

type ManualChangeDocument struct {
	ID     string             `json:"id"`             // 需确认的文档 UUID。
	Title  string             `json:"title"`          // 已授权库内的文档标题。
	Counts ManualChangeCounts `json:"manual_changes"` // 对应版本的修改数量。
}

type ManualChangeError struct {
	Documents []ManualChangeDocument // 此次受理范围内的受影响文档。
}

func (e ManualChangeError) Error() string { return ErrManualChanges.Error() }
func (e ManualChangeError) Unwrap() error { return ErrManualChanges }

func manualChangeOf(d Document) *ManualChangeDocument {
	v := d.Current
	if v == nil {
		v = &d.Latest
	}
	if v.Manual.Edited+v.Manual.Disabled == 0 {
		return nil
	}
	return &ManualChangeDocument{ID: d.ID, Title: d.Title, Counts: v.Manual}
}

func requireManualAck(d Document, ack bool) error {
	if m := manualChangeOf(d); !ack && m != nil {
		return ManualChangeError{Documents: []ManualChangeDocument{*m}}
	}
	return nil
}

type ChunkReader interface {
	// LoadChunkProjection 按尝试 UUID、BM25 物理目标和可领取时间读取仍有权投影的切片。
	LoadChunkProjection(context.Context, string, string, time.Time) (ChunkProjection, error)
	// Chunk 按空间及库定位指定切片，连同当前文档版本状态返回。
	Chunk(context.Context, DocumentScope, string) (Chunk, error)
	// Chunks 查询同库指定版本中的切片，保留原始定位。
	Chunks(context.Context, DocumentVersion, ChunkFilter) ([]Chunk, error)
	// ChunkHistory 返回已授权切片的修订记录及原始解析正文。
	ChunkHistory(context.Context, Chunk) ([]ChunkRevision, error)
	// ChunkNeighbors 读取同版本并已启用的前后有限邻块。
	ChunkNeighbors(context.Context, Chunk, int, int) ([]Chunk, []Chunk, error)
	// ManualChunks 返回指定版本当前有人工修改的切片清单。
	ManualChunks(context.Context, DocumentVersion, int) ([]Chunk, error)
}

type ChunkWriter interface {
	// ApplyChunkChange 在治理事务内原子更新权威正文、启停状态与历史。
	ApplyChunkChange(context.Context, Chunk, ChunkChange, User, time.Time) error
	// ScheduleChunkProjection 为当前生效版本登记最新修订的异步投影。
	ScheduleChunkProjection(context.Context, Chunk, string, string, string, string, time.Time) error
}

// ChangeChunk 验证会话、库归属、版本可编辑性及乐观并发，返回更新后的切片。
func (s *DocumentService) ChangeChunk(ctx context.Context, secret string, scope DocumentScope, id, request string, change ChunkChange) (out Chunk, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	if !kbText(change.Reason, 500) {
		return out, ErrValidation
	}
	change.Reason = strings.TrimSpace(change.Reason)
	switch change.Kind {
	case "edit":
		if change.Expected < 1 || strings.TrimSpace(change.Text) == "" || !utf8.ValidString(change.Text) || !kbText(change.Text, ChunkEditLimit) {
			return out, ErrValidation
		}
	case "disable":
		if change.Code == "" || !allowedBatchValue(change.Code, "header_footer", "disclaimer", "ocr_noise", "duplicate", "other") {
			return out, ErrValidation
		}
	case "enable":
	default:
		return out, ErrValidation
	}
	err = s.write(ctx, secret, scope, false, func(tx Tx, actor User) error {
		// 1. 与换版、发布、撤下共用治理写锁；已开始发布的版本不接受修改。
		out, err = tx.Chunk(ctx, scope, id)
		if err != nil {
			return err
		}
		if !out.Editable {
			return ErrChunkReadOnly
		}
		if change.Kind == "edit" && change.Expected != out.Revision {
			return ErrChunkRevision
		}
		if (change.Kind == "edit" && change.Text == out.Text) || (change.Kind == "enable" && out.Disabled == nil) || (change.Kind == "disable" && out.Disabled != nil && out.Disabled.Code == change.Code && out.Disabled.Reason == change.Reason) {
			return nil
		}
		at := now()
		// 2. 权威状态、历史、审计及同步任务同事务提交。网络写入在后台执行。
		if err := tx.ApplyChunkChange(ctx, out, change, actor, at); err != nil {
			return err
		}
		if out.Version.PublishedSeq > 0 {
			kb, err := tx.KB(ctx, scope.Space, scope.KB)
			if err != nil {
				return err
			}
			if kb.Channels.BM25 && kb.PublicationTarget != "" {
				out.Revision++
				if err := tx.ScheduleChunkProjection(ctx, out, kb.PublicationTarget, kb.VectorTarget, kb.VectorProfileHash, request, at); err != nil {
					return err
				}
			}
		}
		if err := tx.AuditKB(ctx, actor.ID, scope.Space, scope.KB, request, "chunk."+change.Kind, id, map[string]any{"version_id": out.Version.ID}); err != nil {
			return err
		}
		out, err = tx.Chunk(ctx, scope, id)
		return err
	})
	return
}

// ReadChunk 返回已授权同库切片。历史版本允许读取，不允许修改。
func (s *DocumentService) ReadChunk(ctx context.Context, secret string, scope DocumentScope, id string) (out Chunk, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error { out, err = r.Chunk(ctx, scope, id); return err })
	return
}

// ListChunks 返回已解析版本的切片页，多取一条用于下一页游标。
func (s *DocumentService) ListChunks(ctx context.Context, secret string, scope DocumentScope, id string, f ChunkFilter) (out []Chunk, err error) {
	if !kbUUID(id) {
		return nil, ErrNotFound
	}
	if f.After < 0 || f.Limit < 1 || f.Limit > 200 || !kbText(f.Query, 200) || !allowedBatchValue(f.Status, "enabled", "disabled") {
		return nil, ErrValidation
	}
	f.Limit++
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		v, err := r.DocumentVersion(ctx, scope, id)
		if err != nil {
			return err
		}
		if v.Status != "completed" {
			return ErrDocumentState
		}
		out, err = r.Chunks(ctx, v, f)
		return err
	})
	return
}

// ChunkRevisions 返回已授权切片的修订记录，不参与在线检索。
func (s *DocumentService) ChunkRevisions(ctx context.Context, secret string, scope DocumentScope, id string) (out []ChunkRevision, err error) {
	if !kbUUID(id) {
		return nil, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		c, err := r.Chunk(ctx, scope, id)
		if err != nil {
			return err
		}
		out, err = r.ChunkHistory(ctx, c)
		return err
	})
	return
}

// ReadChunkContext 仅返回同一当前生效版本中已启用的切片，超过预算时省略远处邻块。
func (s *DocumentService) ReadChunkContext(ctx context.Context, secret string, scope DocumentScope, id string, before, after int) (out ChunkContext, err error) {
	if !kbUUID(id) {
		return out, ErrNotFound
	}
	if before < 1 || before > 5 || after < 1 || after > 5 {
		return out, ErrValidation
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		c, err := r.Chunk(ctx, scope, id)
		if err != nil {
			return err
		}
		if c.Version.PublishedSeq == 0 || c.Version.SupersededSeq != 0 || c.Version.Withdrawn || c.Disabled != nil {
			return ErrChunkReadOnly
		}
		out.Target = c
		out.Before, out.After, err = r.ChunkNeighbors(ctx, c, before, after)
		return err
	})
	if err != nil {
		return out, err
	}
	// 1. 优先保留离目标最近的邻块，不切割原文定位。
	budget := 32 << 10
	for _, c := range out.Before {
		budget -= len(c.Text)
	}
	for _, c := range out.After {
		budget -= len(c.Text)
	}
	budget -= len(out.Target.Text)
	for budget < 0 && len(out.Before)+len(out.After) > 0 {
		out.Truncated = true
		if len(out.Before) >= len(out.After) {
			budget += len(out.Before[0].Text)
			out.Before = out.Before[1:]
		} else {
			last := len(out.After) - 1
			budget += len(out.After[last].Text)
			out.After = out.After[:last]
		}
	}
	return
}

// ReadManualChanges 返回指定历史版本或默认当前版本的人工修改清单。
func (s *DocumentService) ReadManualChanges(ctx context.Context, secret string, scope DocumentScope, id, version string) (v DocumentVersion, out []Chunk, err error) {
	if !kbUUID(id) || (version != "" && !kbUUID(version)) {
		return v, nil, ErrNotFound
	}
	err = s.read(ctx, secret, scope, "read", func(r KBReader) error {
		d, err := r.Document(ctx, scope, id)
		if err != nil {
			return err
		}
		if version == "" {
			v = d.Latest
			if d.Current != nil {
				v = *d.Current
			}
		} else {
			v, err = r.DocumentVersion(ctx, scope, version)
			if err != nil {
				return err
			}
			if v.DocumentID != d.ID {
				return ErrNotFound
			}
		}
		out, err = r.ManualChunks(ctx, v, 201)
		return err
	})
	return
}
