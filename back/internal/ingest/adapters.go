package ingest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/minio/minio-go/v7"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	parserv1 "myai-knowledge/parser/v1"
)

type S3 struct {
	Client *minio.Client
	Bucket string
}

// Open 校验对象存在并返回读取流和长度；调用方关闭流。
func (s S3) Open(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	obj, err := s.Client.GetObject(ctx, s.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, err
	}
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, 0, err
	}
	return obj, info.Size, nil
}

// Remove 删除指定键的未引用对象，返回存储服务错误。
func (s S3) Remove(ctx context.Context, key string) error {
	return s.Client.RemoveObject(ctx, s.Bucket, key, minio.RemoveObjectOptions{})
}

func (s S3) Put(ctx context.Context, key string, content []byte) error {
	_, err := s.Client.PutObject(ctx, s.Bucket, key, bytes.NewReader(content), int64(len(content)),
		minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return err
}

func (s S3) Get(ctx context.Context, key string) ([]byte, error) {
	object, err := s.Client.GetObject(ctx, s.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer object.Close()
	content, err := io.ReadAll(io.LimitReader(object, MaxFileBytes+1))
	if len(content) > MaxFileBytes {
		return nil, errors.New("stored object exceeds limit")
	}
	return content, err
}

type GRPCParser struct {
	Client parserv1.ParserClient // 内部 gRPC 客户端。
	Token  string                // 私有解析服务令牌。
}

// ParserTimeout 是正式和开发 Worker 共用的单次解析期限。
const ParserTimeout = 65 * time.Second

// Status 只查询内部 Worker 的注册状态和计数，不发送原件或路径。
func (p GRPCParser) Status(ctx context.Context) (*parserv1.StatusResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+p.Token)
	return p.Client.Status(ctx, &parserv1.StatusRequest{}, grpc.MaxCallRecvMsgSize(32<<10))
}

// Parse 将原件交给 Python gRPC 解析器，返回有序 IR 及来源或调用错误。
func (p GRPCParser) Parse(ctx context.Context, name string, content []byte) ([]Block, error) {
	ctx, cancel := context.WithTimeout(ctx, ParserTimeout)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+p.Token)
	response, err := p.Client.Parse(ctx, &parserv1.ParseRequest{Filename: name, Content: content},
		grpc.MaxCallSendMsgSize(MaxFileBytes+4096), grpc.MaxCallRecvMsgSize(16<<20))
	if err != nil {
		return nil, err
	}
	blocks := make([]Block, 0, len(response.Blocks))
	// 1. 将协议类型映射成领域结构，Go 切片不依赖生成类型。
	kinds := map[parserv1.BlockKind]string{
		parserv1.BlockKind_BLOCK_KIND_HEADING: "heading", parserv1.BlockKind_BLOCK_KIND_PARAGRAPH: "paragraph",
		parserv1.BlockKind_BLOCK_KIND_TABLE_ROW: "table_row", parserv1.BlockKind_BLOCK_KIND_CODE: "code",
	}
	for _, block := range response.Blocks {
		source := block.GetSource()
		blocks = append(blocks, Block{Text: block.GetText(), Source: Source{
			Page: source.GetPage(), Heading: source.GetHeading(), HeadingPath: source.GetHeadingPath(), Line: source.GetLine(),
			Sheet: source.GetSheet(), Row: source.GetRow(), Paragraph: source.GetParagraph(),
		}, Structure: BlockStructure{
			Kind: kinds[block.GetKind()], HeadingLevel: block.GetHeadingLevel(), TableID: block.GetTableId(),
			TableHeader: block.GetTableHeader(), ColumnCount: block.GetColumnCount(),
		}})
	}
	return blocks, nil
}
