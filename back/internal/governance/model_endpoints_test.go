package governance

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"myai-knowledge/internal/credentialcrypt"
)

func TestValidateModelEndpointInputAllowsApprovedPublicAndPrivateProfiles(t *testing.T) {
	public := ModelEndpointInput{Name: "外部 Embedding", Adapter: "openai_embeddings", BaseURL: "https://api.example.test/v1",
		Category: ModelEndpointExternal, Capabilities: []string{"embedding"}, Status: ModelEndpointActive,
		AllowedSpacesMode: "all", AllowedSpaceIDs: []string{}, InternalCIDRs: []string{}}
	if err := validateModelEndpointInput(&public); err != nil {
		t.Fatalf("有效公网端点被拒绝：%v", err)
	}

	private := ModelEndpointInput{Name: "企业内网 Chat", Adapter: "openai_chat", BaseURL: "https://models.corp.test:8443/v1",
		Category: ModelEndpointInternal, Capabilities: []string{"chat", "graph_extraction"}, Status: ModelEndpointActive,
		AllowedSpacesMode: "selected", AllowedSpaceIDs: []string{uuid.NewString()}, InternalCIDRs: []string{"10.40.0.0/16"}}
	if err := validateModelEndpointInput(&private); err != nil {
		t.Fatalf("有效内网端点被拒绝：%v", err)
	}
	if private.Capabilities[0] != "chat" || private.InternalCIDRs[0] != "10.40.0.0/16" {
		t.Fatalf("端点集合字段未规范化：capabilities=%v cidrs=%v", private.Capabilities, private.InternalCIDRs)
	}
}

func TestValidateModelEndpointInputAcceptsOnlyBoundedSharedKeys(t *testing.T) {
	valid := ModelEndpointInput{Name: "共享端点", Adapter: "openai_embeddings", BaseURL: "https://api.example.test/v1",
		Category: ModelEndpointExternal, Capabilities: []string{"embedding"}, Status: ModelEndpointActive,
		AllowedSpacesMode: "all", AllowedSpaceIDs: []string{}, InternalCIDRs: []string{}, SharedAPIKey: "synthetic-shared-key"}
	if err := validateModelEndpointInput(&valid); err != nil {
		t.Fatalf("有效平台共享密钥被拒绝：%v", err)
	}
	valid.SharedAPIKey = strings.Repeat("a", credentialcrypt.MaxSecretBytes+1)
	if err := validateModelEndpointInput(&valid); !errors.Is(err, ErrValidation) {
		t.Fatalf("超长平台共享密钥未被拒绝：%v", err)
	}
}

func TestModelKeyBindingSeparatesSpaceAndPlatformOwnership(t *testing.T) {
	space := StoredModelCredential{ModelCredential: ModelCredential{Owner: "space", SpaceID: "space-a", EndpointID: "endpoint-a", ID: "key-a"}}
	shared := StoredModelCredential{ModelCredential: ModelCredential{Owner: "platform_shared", SpaceID: "platform", EndpointID: "endpoint-a", ID: "key-a"}}
	if modelKeyBinding(space).SpaceID != "space-a" || modelKeyBinding(shared).SpaceID != "platform" {
		t.Fatal("空间自有与平台共享凭证必须使用不同的信封加密上下文")
	}
}

func TestValidateModelEndpointInputRejectsUnsafeOrMismatchedProfiles(t *testing.T) {
	valid := func() ModelEndpointInput {
		return ModelEndpointInput{Name: "安全测试", Adapter: "openai_embeddings", BaseURL: "https://api.example.test/v1",
			Category: ModelEndpointExternal, Capabilities: []string{"embedding"}, Status: ModelEndpointActive,
			AllowedSpacesMode: "all", AllowedSpaceIDs: []string{}, InternalCIDRs: []string{}}
	}
	tests := []struct {
		name   string
		mutate func(*ModelEndpointInput)
	}{
		{name: "明文 HTTP", mutate: func(in *ModelEndpointInput) { in.BaseURL = "http://api.example.test/v1" }},
		{name: "外部端点夹带私网例外", mutate: func(in *ModelEndpointInput) { in.InternalCIDRs = []string{"10.0.0.0/8"} }},
		{name: "能力与适配器不匹配", mutate: func(in *ModelEndpointInput) { in.Adapter = "cohere_rerank" }},
		{name: "允许空间 UUID 无效", mutate: func(in *ModelEndpointInput) {
			in.AllowedSpacesMode, in.AllowedSpaceIDs = "selected", []string{"not-a-uuid"}
		}},
		{name: "Base URL 带用户凭证", mutate: func(in *ModelEndpointInput) { in.BaseURL = "https://user:password@api.example.test/v1" }},
		{name: "Base URL 带查询参数", mutate: func(in *ModelEndpointInput) { in.BaseURL = "https://api.example.test/v1?key=secret" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			in := valid()
			test.mutate(&in)
			if err := validateModelEndpointInput(&in); !errors.Is(err, ErrValidation) {
				t.Fatalf("不安全端点配置未被拒绝，错误=%v", err)
			}
		})
	}
}

func TestValidateModelEndpointInputRejectsPrivateCIDRExpansionAndDuplicateCapabilities(t *testing.T) {
	private := ModelEndpointInput{Name: "越界内网", Adapter: "openai_embeddings", BaseURL: "https://models.corp.test/v1",
		Category: ModelEndpointInternal, Capabilities: []string{"embedding"}, Status: ModelEndpointActive,
		AllowedSpacesMode: "all", AllowedSpaceIDs: []string{}, InternalCIDRs: []string{"10.0.0.0/7"}}
	if err := validateModelEndpointInput(&private); !errors.Is(err, ErrValidation) {
		t.Fatalf("覆盖公网地址的 CIDR 未被拒绝：%v", err)
	}
	duplicate := ModelEndpointInput{Name: "重复能力", Adapter: "openai_chat", BaseURL: "https://models.corp.test/v1",
		Category: ModelEndpointInternal, Capabilities: []string{"chat", "chat"}, Status: ModelEndpointActive,
		AllowedSpacesMode: "all", AllowedSpaceIDs: []string{}, InternalCIDRs: []string{"10.0.0.0/8"}}
	if err := validateModelEndpointInput(&duplicate); !errors.Is(err, ErrValidation) {
		t.Fatalf("重复能力未被拒绝：%v", err)
	}
}
