package governance

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

const MaxTextImportChars = 200_000

// TextImportRequest 描述用户粘贴并提交入库的文本资料。
type TextImportRequest struct {
	Title    string         // 必填文档标题，最多 255 个 Unicode 字符。
	Format   string         // 必填正文格式，只允许 markdown 或 text。
	Content  string         // 必填正文，最多 MaxTextImportChars 个 Unicode 字符，不记录到日志。
	Tags     []string       // 可选文档标签，沿用知识库标签数量和长度限制。
	Builtin  map[string]any // 可选内置元数据；按文档事实及固定字段类型校验。
	Metadata map[string]any // 可选自定义元数据；按知识库 Schema 校验。
	Key      string         // 可选幂等 UUID，按当前空间、知识库和创建账号隔离。
}

// ImportText 将粘贴文本作为 UTF-8 原件保存，并登记解析尝试及来源类型。
// 参数为已认证会话、目标空间/知识库、请求关联 UUID 及文本请求；返回文档和首版，错误使用治理错误码。
func (s *DocumentService) ImportText(ctx context.Context, secret string, scope DocumentScope, request string, in TextImportRequest) (Document, DocumentVersion, error) {
	// 1. 校验标题、正文格式、文本字符数和标签，避免不受限内容进入对象存储。
	scope.Space, scope.KB = strings.ToLower(scope.Space), strings.ToLower(scope.KB)
	in.Title = strings.TrimSpace(in.Title)
	if !kbText(in.Title, 255) || !utf8.ValidString(in.Title) ||
		(in.Format != "markdown" && in.Format != "text") ||
		!utf8.ValidString(in.Content) || strings.ContainsRune(in.Content, '\x00') || strings.TrimSpace(in.Content) == "" ||
		utf8.RuneCountInString(in.Content) > MaxTextImportChars ||
		(in.Key != "" && !kbUUID(in.Key)) {
		return Document{}, DocumentVersion{}, ErrValidation
	}
	meta := KnowledgeBase{Tags: []string{}}
	if err := applyKBMutation(&meta, KBMutation{Tags: &in.Tags}); err != nil {
		return Document{}, DocumentVersion{}, err
	}
	suffix := ".md"
	if in.Format == "text" {
		suffix = ".txt"
	}
	source := DocumentImportSource{Type: "text", Key: in.Key}
	if source.Key != "" {
		source.Fingerprint = batchFingerprint([]any{in.Title, in.Format, in.Content, meta.Tags, in.Builtin, in.Metadata})
	}

	// 2. 先验证知识库写权限；相同幂等键和请求内容直接返回已登记的首版。
	var prior Document
	var priorVersion DocumentVersion
	err := s.readWithActor(ctx, secret, scope, "write", func(r KBReader, actor User) error {
		if source.Key == "" {
			return nil
		}
		var err error
		prior, priorVersion, err = lookupDocumentImport(ctx, r, scope, actor.ID, source)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil || prior.ID != "" {
		return prior, priorVersion, err
	}

	// 3. 复用正式上传的对象校验、内容去重、权限复核、事务登记和解析队列。
	return s.upload(ctx, secret, scope, request, DocumentUpload{
		Filename: "pasted-content" + suffix, Title: in.Title, Tags: meta.Tags, Builtin: in.Builtin, Metadata: in.Metadata, Data: []byte(in.Content),
	}, &source)
}

// lookupDocumentImport 按已校验的来源类型读取文本或 URL 导入的幂等结果。
func lookupDocumentImport(ctx context.Context, r DocumentReader, scope DocumentScope, actorID string, source DocumentImportSource) (Document, DocumentVersion, error) {
	var prior Document
	var version DocumentVersion
	var fingerprint string
	var err error
	switch source.Type {
	case "url":
		prior, version, fingerprint, err = r.FindURLImport(ctx, scope, actorID, source.Key)
	case "text":
		prior, version, fingerprint, err = r.FindTextImport(ctx, scope, actorID, source.Key)
	default:
		return Document{}, DocumentVersion{}, ErrValidation
	}
	if err != nil {
		return Document{}, DocumentVersion{}, err
	}
	if fingerprint != source.Fingerprint {
		return Document{}, DocumentVersion{}, ErrOperationKey
	}
	return prior, version, nil
}
