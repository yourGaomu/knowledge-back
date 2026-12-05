package httpapi

import (
	"encoding/json"
	"testing"

	"myai-knowledge/internal/governance"
)

func TestModelEndpointHTTPContractMapsNestedScopeAndNetworks(t *testing.T) {
	// 1. 创建接口使用前端共享的嵌套空间范围契约。
	var request modelEndpointCreateRequest
	if err := json.Unmarshal([]byte(`{"name":"内网模型","adapter":"openai_chat","base_url":"https://model.corp.test/v1","category":"internal","capabilities":["chat"],"status":"active","allowed_spaces":{"mode":"selected","space_ids":["11111111-1111-4111-8111-111111111111"]},"internal_cidrs":["10.20.0.0/16"]}`), &request); err != nil {
		t.Fatal(err)
	}
	input := request.governanceInput()
	if input.AllowedSpacesMode != "selected" || len(input.AllowedSpaceIDs) != 1 || input.AllowedSpaceIDs[0] != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("创建请求的嵌套空间范围未映射：%+v", input)
	}
	if len(input.InternalCIDRs) != 1 || input.InternalCIDRs[0] != "10.20.0.0/16" {
		t.Fatalf("创建请求的私网白名单未映射：%+v", input.InternalCIDRs)
	}

	// 2. PATCH 省略空间字段时保留 nil，提供嵌套对象时则整体替换范围。
	var patchRequest modelEndpointPatchRequest
	if err := json.Unmarshal([]byte(`{"allowed_spaces":{"mode":"all","space_ids":[]},"internal_cidrs":[]}`), &patchRequest); err != nil {
		t.Fatal(err)
	}
	patch := patchRequest.governancePatch()
	if patch.AllowedSpacesMode == nil || *patch.AllowedSpacesMode != "all" || patch.AllowedSpaceIDs == nil || len(*patch.AllowedSpaceIDs) != 0 {
		t.Fatalf("PATCH 的嵌套空间范围未映射：%+v", patch)
	}
	if patch.InternalCIDRs == nil || len(*patch.InternalCIDRs) != 0 {
		t.Fatalf("PATCH 的空 CIDR 列表未映射为清空操作：%+v", patch.InternalCIDRs)
	}
	if (modelEndpointPatchRequest{}).governancePatch().AllowedSpacesMode != nil {
		t.Fatal("PATCH 缺失空间范围时应保留原值")
	}
}

func TestModelEndpointResponseNeverSerializesCredentials(t *testing.T) {
	// 1. 列表响应只暴露端点白名单和私网段，不包含凭证字段。
	response := modelEndpointDTO(governance.ModelEndpoint{ID: "11111111-1111-4111-8111-111111111111", Name: "安全模型",
		AllowedSpaces: governance.EndpointSpaceScope{Mode: "all", SpaceIDs: []string{}}, InternalCIDRs: []string{}})
	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(encoded) {
		t.Fatalf("响应不是有效 JSON：%s", encoded)
	}
	if containsJSONCredentialFields(string(encoded)) {
		t.Fatalf("端点响应不应包含任何凭证字段：%s", encoded)
	}
}

func containsJSONCredentialFields(encoded string) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &fields); err != nil {
		return true
	}
	_, key := fields["shared_credential"]
	_, rawKey := fields["api_key"]
	return key || rawKey
}
