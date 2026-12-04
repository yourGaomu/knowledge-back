package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"
	"myai-knowledge/internal/governance"
)

func TestMeDTOPermissionMatrix(t *testing.T) {
	// 1. 按角色核对已实现治理接口对应的权限集合，避免只因前端菜单变化而扩大授权。
	tests := []struct {
		role string
		want []string
	}{
		{role: governance.Owner, want: []string{"space.view", "member.view", "kb.view", "search.debug", "doc.view", "batch.view", "doc.create", "doc.retry", "doc.download", "doc.new_version", "doc.reparse", "batch.manage", "chunk.edit", "chunk.toggle", "member.manage", "kb.create", "kb.manage_access", "audit.view", "doc.withdraw", "doc.restore"}},
		{role: governance.Admin, want: []string{"space.view", "member.view", "kb.view", "search.debug", "doc.view", "batch.view", "doc.create", "doc.retry", "doc.download", "doc.new_version", "doc.reparse", "batch.manage", "chunk.edit", "chunk.toggle", "member.manage", "kb.create", "kb.manage_access", "audit.view", "doc.withdraw", "doc.restore"}},
		{role: governance.Editor, want: []string{"space.view", "member.view", "kb.view", "search.debug", "doc.view", "batch.view", "doc.create", "doc.retry", "doc.download", "doc.new_version", "doc.reparse", "batch.manage", "chunk.edit", "chunk.toggle"}},
		{role: governance.Viewer, want: []string{"space.view", "member.view", "kb.view", "search.debug", "doc.view", "batch.view"}},
	}

	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			// 1.1 使用单一空间身份生成真实登录响应中的权限字段。
			identity := governance.Identity{Memberships: []governance.Membership{{Space: governance.Space{ID: "space-id", Name: "测试空间", Status: governance.Active}, Role: tt.role}}}
			response := meDTO(identity, true, true)
			if len(response.Memberships) != 1 {
				t.Fatalf("成员关系数 = %d，期望 1", len(response.Memberships))
			}

			// 1.2 排序后比较集合，确保新增或遗漏的权限都会触发回归失败。
			got := append([]string(nil), response.Memberships[0].Permissions...)
			want := append([]string(nil), tt.want...)
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("权限集合不符：\n得到 %v\n期望 %v", got, want)
			}
		})
	}
}

func TestMeDTOHidesPermissionsWithoutOptionalServices(t *testing.T) {
	// 1. 服务未装配时，除已存在的空间、成员及知识库只读入口外，不下发功能权限。
	for _, role := range []string{governance.Owner, governance.Admin, governance.Editor, governance.Viewer} {
		identity := governance.Identity{Memberships: []governance.Membership{{Space: governance.Space{ID: "space-id", Name: "测试空间", Status: governance.Active}, Role: role}}}
		got := meDTO(identity, false, false).Memberships[0].Permissions
		want := []string{"space.view", "member.view", "kb.view"}
		if role == governance.Owner || role == governance.Admin {
			want = append(want, "member.manage", "kb.create", "kb.manage_access", "audit.view")
		}
		sort.Strings(got)
		sort.Strings(want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("角色 %s 在可选服务关闭时权限集合不符：得到 %v，期望 %v", role, got, want)
		}
	}
}

func TestCapabilitiesReturnsCompleteAndHonestFeatureMatrix(t *testing.T) {
	// 1. 不依赖外部服务，直接执行能力端点并解析公开 JSON 契约。
	features, status := readCapabilityFeatures(t, &handler{})
	if status != http.StatusOK {
		t.Fatalf("能力接口状态码 = %d，期望 %d", status, http.StatusOK)
	}

	// 2. 所有前端识别的功能键都必须显式存在，未接通项目保持关闭。
	known := []string{"auth", "spaces", "members", "kb_crud", "upload", "text_import", "url_import", "versions", "reparse", "withdraw", "restore", "retry", "cancel", "chunk_edit", "chunk_toggle", "ir_preview", "pdf_preview", "batches", "metadata_schema", "search", "rerank", "graph", "mcp_tokens", "byok", "audit", "platform_admin", "password_reset", "invite_email"}
	for _, key := range known {
		if _, exists := features[key]; !exists {
			t.Errorf("能力矩阵缺少功能键 %q", key)
		}
	}
	for _, key := range []string{"upload", "text_import", "url_import", "versions", "reparse", "withdraw", "restore", "retry", "cancel", "chunk_edit", "chunk_toggle", "ir_preview", "pdf_preview", "batches", "metadata_schema", "search", "rerank", "graph", "mcp_tokens", "byok", "password_reset", "invite_email"} {
		if features[key] {
			t.Errorf("未装配服务时功能 %q 不应启用", key)
		}
	}
	for _, key := range []string{"auth", "spaces", "members", "kb_crud", "audit", "platform_admin"} {
		if !features[key] {
			t.Errorf("基础功能 %q 应保持启用", key)
		}
	}
}

func TestCapabilitiesReflectsInstalledServices(t *testing.T) {
	// 1. 仅装配文档和检索服务，确认能力状态按真实依赖切换。
	documents := &governance.DocumentService{RestoreTarget: "test-index"}
	search := &governance.SearchService{}
	features, status := readCapabilityFeatures(t, &handler{documents: documents, search: search})
	if status != http.StatusOK {
		t.Fatalf("能力接口状态码 = %d，期望 %d", status, http.StatusOK)
	}

	// 2. 当前已装配的文档及搜索功能开启，未装配的独立子系统仍关闭。
	for _, key := range []string{"upload", "versions", "reparse", "withdraw", "restore", "retry", "chunk_edit", "chunk_toggle", "ir_preview", "batches", "search"} {
		if !features[key] {
			t.Errorf("已装配服务的功能 %q 应启用", key)
		}
	}
	for _, key := range []string{"url_import", "text_import", "pdf_preview", "metadata_schema", "rerank", "graph", "mcp_tokens", "byok", "password_reset", "invite_email"} {
		if features[key] {
			t.Errorf("未装配服务的功能 %q 不应启用", key)
		}
	}
}

func readCapabilityFeatures(t *testing.T, h *handler) (map[string]bool, int) {
	t.Helper()
	// 1. 通过 Gin 测试上下文调用与正式路由相同的处理方法。
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/system/capabilities", nil)
	h.capabilities(c)

	// 2. 只读取公开功能位，其他设置字段不影响权限契约断言。
	var response struct {
		Features map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析能力接口响应失败：%v", err)
	}
	return response.Features, w.Code
}
