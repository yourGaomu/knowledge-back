package ingest

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	parserv1 "myai-knowledge/parser/v1"
)

const (
	pdfPreviewImageSide = 1800     // 与 Python 的单页渲染上限一致。
	pdfPreviewImageSize = 12 << 20 // 单页 PNG 字节上限及沙盒预览响应的预算依据。
)

// PDFPreview 是解析策略返回的原件页数及可选派生页。
type PDFPreview struct {
	PageCount uint32 // PDF 总页数，包含无文本页和空白页。
	PNG       []byte // 指定页的有界 PNG；仅查询页数或超出页范围时为空。
}

// PDFPreviewer 是解析策略可以提供的按页预览能力。
type PDFPreviewer interface {
	// PreviewPDF 接收有界 PDF 原件和页号（0 表示只读取页数），返回页数及可选派生 PNG。
	PreviewPDF(ctx context.Context, content []byte, page uint32) (PDFPreview, error)
}

// PreviewPDF 使用当前 PostgreSQL 记录的解析策略生成 PDF 预览。
// 入参为原件和页号。出参为页数及可选 PNG，缺少对应能力时返回策略不可用。
func (c *ParserController) PreviewPDF(ctx context.Context, content []byte, page uint32) (PDFPreview, error) {
	// 1. 每个新请求读取当前部署策略；指定策略失败时由前端切换到已存 IR。
	settings, err := c.store.ParserSettings(ctx)
	if err != nil {
		return PDFPreview{}, err
	}
	parser, err := c.router.Resolve(ctx, settings.ActiveStrategyID)
	if err != nil {
		return PDFPreview{}, err
	}
	renderer, ok := parser.(PDFPreviewer)
	if !ok {
		return PDFPreview{}, ErrParserStrategyUnavailable
	}
	return renderer.PreviewPDF(ctx, content, page)
}

// PreviewPDF 通过内部 gRPC 渲染页面。入参为有界原件及页号，出参为页数及可选 PNG。
func (p GRPCParser) PreviewPDF(ctx context.Context, content []byte, page uint32) (PDFPreview, error) {
	// 1. 使用解析器现有认证，限制本次调用时长和传输大小。
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+p.Token)
	result, err := p.Client.PreviewPDF(ctx, &parserv1.PDFPreviewRequest{Content: content, Page: page},
		grpc.MaxCallSendMsgSize(MaxFileBytes+4096), grpc.MaxCallRecvMsgSize(pdfPreviewImageSize+4096))
	if err != nil {
		return PDFPreview{}, err
	}
	return pdfPreviewFromProto(result, page)
}

// PreviewPDF 在一次性 OpenSandbox 渲染页面。入参为有界原件及页号，出参为页数及可选 PNG。
func (p *OpenSandboxParser) PreviewPDF(ctx context.Context, content []byte, page uint32) (PDFPreview, error) {
	// 1. 复用解析的默认拒绝出站及清理流程，只追加固定参数和经过类型约束的页号。
	payload, err := p.runTask(ctx, "preview.pdf", content, pdfPreviewImageSize+4096,
		"--preview-page", strconv.FormatUint(uint64(page), 10))
	if err != nil {
		return PDFPreview{}, err
	}
	result := &parserv1.PDFPreviewResponse{}
	if err := proto.Unmarshal(payload, result); err != nil {
		return PDFPreview{}, errors.New("沙盒 PDF 预览结果格式无效")
	}
	return pdfPreviewFromProto(result, page)
}

func pdfPreviewFromProto(result *parserv1.PDFPreviewResponse, page uint32) (PDFPreview, error) {
	// 1. 验证派生内容类型及像素边界后才允许传到 HTTP 层。
	count, image := result.GetPageCount(), result.GetPng()
	if count == 0 || len(image) > pdfPreviewImageSize {
		return PDFPreview{}, errors.New("PDF 预览响应超出允许范围")
	}
	if page == 0 || page > count {
		if len(image) != 0 {
			return PDFPreview{}, errors.New("PDF 预览返回了非请求页面")
		}
	} else {
		cfg, err := png.DecodeConfig(bytes.NewReader(image))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > pdfPreviewImageSide || cfg.Height > pdfPreviewImageSide {
			return PDFPreview{}, errors.New("PDF 派生 PNG 格式或尺寸无效")
		}
	}
	return PDFPreview{PageCount: count, PNG: image}, nil
}
