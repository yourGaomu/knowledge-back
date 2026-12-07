package modelruntime

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math"

	"myai-knowledge/internal/modelprovider"
)

// ProbeCredential 在同一批准端点和能力上发送固定合成样例。
// 入参来自权威配置，Model 可由调用方显式选择。出参只返回脱敏错误，不返回供应商正文。
func (r *Runtime) ProbeCredential(ctx context.Context, binding Binding, capability Capability) error {
	// 1. 通过模型工厂确定协议及用途，实际出站仍按当前授权由 Gate 提供密钥。
	if binding.Model == "" {
		binding.Model = probeModel(capability, binding.Adapter)
	}
	const sample = "Model credential connection check."
	const instruction = "Reply with the single word OK."
	switch capability {
	case Embed:
		// 1.1 凭证验证阶段尚未选择库向量维度，只校验返回单个有限向量。
		port, err := r.endpoint(binding, capability, r.factories.Embedding.Instrumentation(binding.Adapter))
		if err != nil {
			return err
		}
		return probeEmbedding(ctx, port, binding.Model, sample)
	case Rank:
		provider, err := r.Reranker(ctx, binding)
		if err != nil {
			return err
		}
		_, err = provider.Rerank(ctx, sample, []string{"Connection check only."}, 1)
		return err
	case Chat:
		provider, err := r.Chat(ctx, binding)
		if err != nil {
			return err
		}
		_, err = provider.Complete(ctx, instruction, sample)
		return err
	case Vision:
		provider, err := r.Vision(ctx, binding)
		if err != nil {
			return err
		}
		var pngData bytes.Buffer
		if err := png.Encode(&pngData, image.NewGray(image.Rect(0, 0, 32, 32))); err != nil {
			return modelprovider.ErrConfig
		}
		_, err = provider.ReadPage(ctx, instruction, modelprovider.ImagePage{MediaType: "image/png", Bytes: pngData.Bytes()})
		return err
	case Graph:
		provider, err := r.GraphExtractor(ctx, binding)
		if err != nil {
			return err
		}
		// 2. 使用含明确关系的中文合成样例，空数组不能证明模型能完成抽取。
		result, err := provider.Extract(ctx, "北辰公司总部位于海棠市。")
		if err != nil {
			return err
		}
		for _, fact := range result.Facts {
			if fact.Subject == "北辰公司" && fact.Object == "海棠市" {
				return nil
			}
		}
		return modelprovider.ErrGraphEvidence
	default:
		return modelprovider.ErrConfig
	}
}

func probeModel(capability Capability, adapter string) string {
	switch capability {
	case Embed:
		return "text-embedding-3-small"
	case Rank:
		if adapter == modelprovider.BailianRerank {
			return "gte-rerank-v2"
		}
		return "rerank-v3.5"
	default:
		return "gpt-4o-mini"
	}
}

type embeddingProbeInput struct {
	Model string   `json:"model"` // 受信配置选定的测试模型。
	Input []string `json:"input"` // 仅包含一个合成文本，不携带业务数据。
}

type embeddingProbeOutput struct {
	Data []struct {
		Index  *int       `json:"index"`     // 合成输入的零基位置，预期为 0。
		Vector []*float64 `json:"embedding"` // 合成向量，组件必须为有限数值。
	} `json:"data"` // 供应商返回的单条合成样例结果。
}

func probeEmbedding(ctx context.Context, port gatedEndpoint, model, sample string) error {
	// 1. 复用按能力批准的出站路径和配额，响应仅用于验证。
	var response embeddingProbeOutput
	if err := port.PostJSON(ctx, modelprovider.EmbeddingsOperation, embeddingProbeInput{Model: model, Input: []string{sample}}, &response); err != nil {
		return err
	}
	if len(response.Data) != 1 || response.Data[0].Index == nil || *response.Data[0].Index != 0 ||
		len(response.Data[0].Vector) < 1 || len(response.Data[0].Vector) > 4096 {
		return modelprovider.ErrResponse
	}
	for _, value := range response.Data[0].Vector {
		if value == nil || math.IsInf(*value, 0) || math.IsNaN(*value) {
			return modelprovider.ErrResponse
		}
	}
	return nil
}
