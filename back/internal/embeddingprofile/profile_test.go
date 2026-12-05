package embeddingprofile

import (
	"math"
	"slices"
	"testing"
)

func TestPrepareVectorPreservesUnitNormAcrossFloat32Range(t *testing.T) {
	profile := Profile{Dimensions: 2, Normalization: "unit_l2"}
	// 1. 原始向量长度可能超出 float32，极小向量的长度也不能先舍入成 float32。
	for _, scale := range []float32{1, math.MaxFloat32, math.SmallestNonzeroFloat32} {
		input := []float32{scale, -scale}
		output, err := profile.PrepareVector(input)
		if err != nil {
			t.Fatalf("归一化失败：%v", err)
		}
		if err := profile.ValidateVector(output); err != nil {
			t.Fatalf("预处理结果不能用于查询：%v", err)
		}
		if output[0] <= 0 || output[1] != -output[0] || !slices.Equal(input, []float32{scale, -scale}) {
			t.Fatal("向量方向或原始输入被改变")
		}
	}
	// 2. 无效模型响应必须在入库和检索共用的校验阶段拒绝。
	for _, input := range [][]float32{{1}, {0, 0}, {1, float32(math.Inf(1))}, {1, float32(math.NaN())}} {
		if _, err := profile.PrepareVector(input); err == nil {
			t.Fatal("接受了无效模型向量")
		}
		if err := profile.ValidateVector(input); err == nil {
			t.Fatal("接受了无效查询向量")
		}
	}
}
