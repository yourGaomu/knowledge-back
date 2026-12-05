package governance

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

var (
	ErrURLBlocked  = errors.New("url_blocked")
	ErrURLFetch    = errors.New("url_fetch_failed")
	ErrURLEmpty    = errors.New("url_empty_content")
	ErrURLHTMLSize = errors.New("url_html_too_large")
)

const MaxImportURLLength = 2048

type URLImportRequest struct {
	URL      string         // 必填。公开 HTTP/HTTPS 地址，查询参数仅用于抓取。
	Title    string         // 可选。文档标题，留空时从网页或文件名推导。
	Tags     []string       // 可选。与原件上传规则相同的文档标签。
	Builtin  map[string]any // 可选内置元数据；由正式入库链路按文档事实校验。
	Metadata map[string]any // 可选自定义元数据；按知识库 Schema 校验。
	Key      string         // 可选。调用方生成的幂等 UUID。
}

// URLImportSource 保留 URL 导入用的类型名称，并共享正式文档来源登记结构。
type URLImportSource = DocumentImportSource

type URLFetchedContent struct {
	Filename string // 支持解析的原件文件名，网页使用 Markdown 后缀。
	Title    string // 网页自动提取的标题，文件直链为空。
	Source   string // 提交地址去除查询参数和片段后的展示值。
	Data     []byte // 原始文件或转换为 UTF-8 的 Markdown 快照。
}

type URLFetcher interface {
	// Fetch 按 ctx 期限抓取指定公网 URL；返回有界内容或稳定的地址、抓取、格式错误。
	Fetch(ctx context.Context, rawURL string) (URLFetchedContent, error)
}

// ImportURL 使用会话、知识库、请求关联 UUID 和导入参数抓取网页或文件，返回已登记文档。
// 地址或参数无效时拒绝，抓取失败时不登记，解析失败可用版本重试接口重试同一快照。
func (s *DocumentService) ImportURL(ctx context.Context, secret string, scope DocumentScope, request string, in URLImportRequest) (Document, DocumentVersion, error) {
	// 1. 校验参数和知识库写权限。同键重试可直接读取已登记的首版，无需重复访问远端。
	if s.URLFetcher == nil {
		return Document{}, DocumentVersion{}, ErrNotFound
	}
	in.URL, in.Title = strings.TrimSpace(in.URL), strings.TrimSpace(in.Title)
	if in.URL == "" || !kbText(in.Title, 255) || !utf8.ValidString(in.Title) || (in.Key != "" && !kbUUID(in.Key)) {
		return Document{}, DocumentVersion{}, ErrValidation
	}
	if len(in.URL) > MaxImportURLLength {
		return Document{}, DocumentVersion{}, ErrURLBlocked
	}
	meta := KnowledgeBase{Tags: []string{}}
	if err := applyKBMutation(&meta, KBMutation{Tags: &in.Tags}); err != nil {
		return Document{}, DocumentVersion{}, err
	}
	source := URLImportSource{Type: "url", Key: in.Key}
	if in.Key != "" {
		source.Fingerprint = batchFingerprint([]any{in.URL, in.Title, meta.Tags, in.Builtin, in.Metadata})
	}
	var prior Document
	var version DocumentVersion
	err := s.readWithActor(ctx, secret, scope, "write", func(r KBReader, actor User) error {
		if in.Key == "" {
			return nil
		}
		var err error
		prior, version, err = lookupURLImport(ctx, r, scope, actor.ID, in.Key, source.Fingerprint)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil || prior.ID != "" {
		return prior, version, err
	}

	// 2. 在事务外完成抓取，然后复用对象存储、去重、鉴权复核与解析登记。
	content, err := s.URLFetcher.Fetch(ctx, in.URL)
	if err != nil {
		return Document{}, DocumentVersion{}, err
	}
	if in.Title == "" {
		in.Title = content.Title
	}
	source.URL = content.Source
	return s.upload(ctx, secret, scope, request, DocumentUpload{
		Filename: content.Filename, Title: in.Title, Tags: meta.Tags, Builtin: in.Builtin, Metadata: in.Metadata, Data: content.Data,
	}, &source)
}

func lookupURLImport(ctx context.Context, r KBReader, scope DocumentScope, actorID, key, fingerprint string) (Document, DocumentVersion, error) {
	prior, version, savedFingerprint, err := r.FindURLImport(ctx, scope, actorID, key)
	if err != nil {
		return Document{}, DocumentVersion{}, err
	}
	if savedFingerprint != fingerprint {
		return Document{}, DocumentVersion{}, ErrOperationKey
	}
	return prior, version, nil
}
