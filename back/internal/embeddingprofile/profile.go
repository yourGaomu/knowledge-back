// Package embeddingprofile 定义入库与检索共用的向量空间契约。
package embeddingprofile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	// MaxDimensions 是当前模型和向量索引支持的维度上限。
	MaxDimensions = 4096
	// ChunkTextV1 标识当前入库切片文本与查询文本使用的输入规则。
	ChunkTextV1 = "index_prefix+chunk_text_v1"
)

// ShadowIndexName 用完整 Profile 摘要与权威重建 UUID 命名物理影子索引。
// 调用方须先校验两项格式，恢复旧数据库快照后新请求仍会使用不同代次。
func ShadowIndexName(hash, rebuildID string) string {
	return "vec_chunks_" + hash + "_r" + strings.ReplaceAll(rebuildID, "-", "")
}

// Profile 描述一个不可混用的完整向量空间，不含 API Key 等凭证。
type Profile struct {
	Provider      string `json:"provider"`      // 实际提供 Embedding 的协议适配器标识。
	Endpoint      string `json:"endpoint"`      // 平台端点身份和版本；迁移到另一端点会改变空间。
	Model         string `json:"model"`         // 远端模型 ID。
	ModelVersion  string `json:"model_version"` // 明确的模型版本或部署代次。
	Preprocessing string `json:"preprocessing"` // 输入预处理版本。
	Dimensions    int    `json:"dimensions"`    // 模型向量长度，1 至 4096。
	Distance      string `json:"distance"`      // 距离定义，cosinesimil 或 l2。
	Normalization string `json:"normalization"` // 归一化策略，none 或 unit_l2。
}

// Hash 校验向量空间的全部字段，返回与 PostgreSQL 和物理索引绑定的 SHA-256 十六进制摘要。
func (p Profile) Hash() (string, error) {
	// 1. 验证所有影响向量空间的字段，禁止只按维度判断是否兼容。
	for _, field := range []string{p.Provider, p.Endpoint, p.Model, p.ModelVersion, p.Preprocessing} {
		if field == "" || field != strings.TrimSpace(field) || len(field) > 256 || !utf8.ValidString(field) || strings.ContainsAny(field, "\x00\r\n\t") {
			return "", errors.New("向量空间配置缺少有效身份")
		}
	}
	if p.Dimensions < 1 || p.Dimensions > MaxDimensions || (p.Distance != "cosinesimil" && p.Distance != "l2") || (p.Normalization != "none" && p.Normalization != "unit_l2") {
		return "", errors.New("向量长度、距离度量或归一化配置无效")
	}
	// 2. 保持已发布 Profile 的编码字段和顺序，以便读取既有物理索引。
	body, err := json.Marshal(p)
	if err != nil {
		return "", errors.New("无法编码向量空间配置")
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:]), nil
}

// PrepareVector 验证模型返回的单条向量，按 Profile 归一化后返回。归一化时不修改传入切片。
func (p Profile) PrepareVector(vector []float32) ([]float32, error) {
	// 1. 拒绝维度不符、非有限数值和零向量。
	norm, err := p.normSquared(vector)
	if err != nil {
		return nil, err
	}
	if p.Normalization == "none" {
		return vector, nil
	}
	if p.Normalization != "unit_l2" {
		return nil, errors.New("向量归一化策略无效")
	}
	// 2. 在 float64 下计算长度及除法，避免大分量溢出或次正规数精度不足。
	length := math.Sqrt(norm)
	prepared := make([]float32, len(vector))
	for i, value := range vector {
		prepared[i] = float32(float64(value) / length)
	}
	return prepared, nil
}

// ValidateVector 校验查询向量是否已按 Profile 预处理，返回维度或归一化错误。
func (p Profile) ValidateVector(vector []float32) error {
	norm, err := p.normSquared(vector)
	if err != nil {
		return err
	}
	if p.Normalization == "unit_l2" && math.Abs(norm-1) > 1e-3 {
		return errors.New("查询向量不符合单位长度约束")
	}
	return nil
}

func (p Profile) normSquared(vector []float32) (float64, error) {
	if len(vector) != p.Dimensions {
		return 0, errors.New("嵌入模型返回的向量维数不符")
	}
	norm := 0.0
	for _, value := range vector {
		n := float64(value)
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, errors.New("嵌入模型返回非有限向量值")
		}
		norm += n * n
	}
	if norm == 0 {
		return 0, errors.New("嵌入模型返回零向量")
	}
	return norm, nil
}
