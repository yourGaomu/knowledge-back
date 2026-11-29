// Package multipartstore 封装 S3 原生分片操作，隐藏对象标识和存储凭证。
package multipartstore

import (
	"bytes"
	"context"

	"github.com/minio/minio-go/v7"
	"myai-knowledge/internal/governance"
)

type S3 struct {
	Client *minio.Client // 主程序初始化的 S3 连接。
	Bucket string        // 私有知识库原件桶。
}

// Start 为指定原件键开启上传，返回私有上传标识或存储异常。
func (s S3) Start(ctx context.Context, key string) (string, error) {
	return (minio.Core{Client: s.Client}).NewMultipartUpload(ctx, s.Bucket, key, minio.PutObjectOptions{ContentType: "application/octet-stream"})
}

// PutPart 使用存储层校验和保存单个已验证分片，成功后可通过 Parts 查询。
func (s S3) PutPart(ctx context.Context, key, id string, number int, data []byte, digest string) error {
	_, err := (minio.Core{Client: s.Client}).PutObjectPart(ctx, s.Bucket, key, id, number, bytes.NewReader(data), int64(len(data)), minio.PutObjectPartOptions{Sha256Hex: digest})
	return storageError(err)
}

// Parts 返回已存分片元数据。对象上限最多包含 16 片，一页即可读完。
func (s S3) Parts(ctx context.Context, key, id string) ([]governance.UploadPart, error) {
	page, err := (minio.Core{Client: s.Client}).ListObjectParts(ctx, s.Bucket, key, id, 0, 100)
	if err != nil {
		return nil, storageError(err)
	}
	if page.IsTruncated {
		return nil, governance.ErrUploadPart
	}
	parts := make([]governance.UploadPart, 0, len(page.ObjectParts))
	for _, part := range page.ObjectParts {
		parts = append(parts, governance.UploadPart{Number: part.PartNumber, Size: part.Size, ETag: part.ETag})
	}
	return parts, nil
}

// Complete 按所提供的分片序号及 ETag 合并原件。调用方需按序传入分片。
func (s S3) Complete(ctx context.Context, key, id string, parts []governance.UploadPart) error {
	ordered := make([]minio.CompletePart, 0, len(parts))
	for _, part := range parts {
		ordered = append(ordered, minio.CompletePart{PartNumber: part.Number, ETag: part.ETag})
	}
	_, err := (minio.Core{Client: s.Client}).CompleteMultipartUpload(ctx, s.Bucket, key, id, ordered, minio.PutObjectOptions{})
	return storageError(err)
}

// Abort 中止指定的未完成上传。已合并或中止时以幂等成功返回。
func (s S3) Abort(ctx context.Context, key, id string) error {
	err := (minio.Core{Client: s.Client}).AbortMultipartUpload(ctx, s.Bucket, key, id)
	if minio.ToErrorResponse(err).Code == "NoSuchUpload" {
		return nil
	}
	return err
}

func storageError(err error) error {
	if minio.ToErrorResponse(err).Code == "NoSuchUpload" {
		return governance.ErrMultipartGone
	}
	return err
}
