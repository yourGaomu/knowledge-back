package governance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"myai-knowledge/internal/ingest"
)

var ErrPDFPreviewUnavailable = errors.New("pdf_preview_unavailable")

// PreviewPDF 以目标库内容访问权生成 PDF 页数或单页 PNG，不授予原件下载权。
// 入参为会话、空间/库/版本 UUID 和页号，0 代表读取总页数。出参为已授权版本 UUID 及派生产物。
// 页号超出总页数返回 ErrNotFound，原件不支持或渲染失败返回 ErrPDFPreviewUnavailable。
func (s *DocumentService) PreviewPDF(ctx context.Context, secret string, scope DocumentScope, id string, page uint32) (string, ingest.PDFPreview, error) {
	if !kbUUID(id) {
		return "", ingest.PDFPreview{}, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 38*time.Second)
	defer cancel()
	// 1. 复用正式版本的授权与归属检查，失败时不接触对象存储或解析器。
	version, _, err := s.Version(ctx, secret, scope, id, false)
	if err != nil {
		return "", ingest.PDFPreview{}, err
	}
	if s.PDFRenderer == nil || version.Format() != "pdf" || version.Size <= 0 || version.Size > ingest.MaxFileBytes {
		return "", ingest.PDFPreview{}, ErrPDFPreviewUnavailable
	}
	// 2. 按已登记的不可变原件键读取有界字节；重解析版本复用其原件。
	raw, err := s.readPreviewOriginal(ctx, version)
	if err != nil {
		return "", ingest.PDFPreview{}, fmt.Errorf("%w: %w", ErrPDFPreviewUnavailable, err)
	}
	if _, _, err := s.Version(ctx, secret, scope, id, false); err != nil {
		return "", ingest.PDFPreview{}, err
	}
	// 3. 在数据库事务外渲染；返回派生内容前再次校验授权及版本仍存在。
	result, err := s.PDFRenderer.PreviewPDF(ctx, raw, page)
	if err != nil {
		return "", ingest.PDFPreview{}, fmt.Errorf("%w: %w", ErrPDFPreviewUnavailable, err)
	}
	if _, _, err := s.Version(ctx, secret, scope, id, false); err != nil {
		return "", ingest.PDFPreview{}, err
	}
	if page > result.PageCount {
		return "", ingest.PDFPreview{}, ErrNotFound
	}
	return version.ID, result, nil
}

func (s *DocumentService) readPreviewOriginal(ctx context.Context, version DocumentVersion) ([]byte, error) {
	file, size, err := s.Objects.Open(ctx, version.ObjectKey())
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if size != version.Size {
		return nil, errors.New("PDF 原件长度与登记不符")
	}
	content := make([]byte, version.Size)
	if _, err := io.ReadFull(file, content); err != nil {
		return nil, err
	}
	return content, nil
}
