package httpapi_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"myai-knowledge/internal/governance"
	"myai-knowledge/internal/governance/pgstore"
)

// TestPostgresAuditQueryActionsScopeAndBoundCursor 验收真实审计字典、角色范围、筛选及游标绑定。
func TestPostgresAuditQueryActionsScopeAndBoundCursor(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db := isolatedDatabase(t, ctx)
	store := pgstore.Store{DB: db}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	service, err := governance.NewService(store)
	if err != nil {
		t.Fatal("审计验收治理服务初始化失败")
	}
	if err := service.Bootstrap(ctx, "audit-platform@example.test", testPassword); err != nil {
		t.Fatal("审计验收平台账号初始化失败")
	}
	h := governanceRouter(t, service)
	platform := loginAs(t, h, "audit-platform@example.test")
	firstPath, firstOwner, _ := provisionSpace(t, h, &platform, "audit-owner-one@example.test")
	secondPath, secondOwner, _ := provisionSpace(t, h, &platform, "audit-owner-two@example.test")
	firstID := strings.TrimPrefix(firstPath, "/api/v1/spaces/")
	secondID := strings.TrimPrefix(secondPath, "/api/v1/spaces/")

	// 1. 动作字典公开稳定编码，平台审计按重复筛选参数分页且查询游标绑定原筛选。
	dictionary := call(h, http.MethodGet, "/api/v1/audit-actions", "", &platform, "")
	expect(t, dictionary, http.StatusOK, `"action":"space.create"`)
	var actions []struct {
		Action string `json:"action"` // 稳定的审计动作编码。
		Label  string `json:"label"`  // 管理端显示的简体中文名称。
	}
	decodeResponse(t, dictionary, &actions)
	if len(actions) == 0 {
		t.Fatal("审计动作字典为空")
	}
	query := url.Values{}
	query.Add("action", "space.create")
	query.Add("result", "success")
	query.Set("page_size", "1")
	pageURL := "/api/v1/admin/audit-logs?" + query.Encode()
	firstPage := call(h, http.MethodGet, pageURL, "", &platform, "")
	expect(t, firstPage, http.StatusOK, `"next_cursor":"`)
	var page struct {
		Items []struct {
			ID     string `json:"id"`       // 数据库审计事件编号。
			Action string `json:"action"`   // 稳定动作编码。
			Space  string `json:"space_id"` // 事件所属空间 UUID。
			Result string `json:"result"`   // 事件结果分类。
		} `json:"items"` // 当前时间倒序页。
		Next *string `json:"next_cursor"` // 绑定本页筛选的下一页游标。
	}
	decodeResponse(t, firstPage, &page)
	if len(page.Items) != 1 || page.Next == nil || page.Items[0].Action != "space.create" || page.Items[0].Result != "success" {
		t.Fatalf("审计首屏筛选或分页字段不符：%+v", page)
	}
	query.Set("cursor", *page.Next)
	secondPage := call(h, http.MethodGet, "/api/v1/admin/audit-logs?"+query.Encode(), "", &platform, "")
	expect(t, secondPage, http.StatusOK, `"items":[`)
	var next struct {
		Items []struct {
			ID    string `json:"id"`       // 下一页事件编号。
			Space string `json:"space_id"` // 下一页事件范围。
		} `json:"items"` // 游标后的审计事件。
	}
	decodeResponse(t, secondPage, &next)
	if len(next.Items) != 1 || next.Items[0].ID == page.Items[0].ID || next.Items[0].Space == page.Items[0].Space {
		t.Fatalf("审计游标重复事件或没有推进：first=%+v next=%+v", page.Items, next.Items)
	}
	query.Set("result", "failed")
	expect(t, call(h, http.MethodGet, "/api/v1/admin/audit-logs?"+query.Encode(), "", &platform, ""), http.StatusUnprocessableEntity, "审计分页游标")

	// 2. Owner 仅可查看自己空间审计；不能通过查询参数或路径读取另一个空间事件。
	firstName, secondName := "第一空间知识库", "第二空间知识库"
	firstKB, err := service.CreateKB(ctx, firstOwner.cookie.Value, firstID, uuid.NewString(), governance.KBMutation{Name: &firstName}, governance.KBChannels{BM25: true})
	if err != nil {
		t.Fatalf("第一空间审计测试知识库创建失败：%v", err)
	}
	secondKB, err := service.CreateKB(ctx, secondOwner.cookie.Value, secondID, uuid.NewString(), governance.KBMutation{Name: &secondName}, governance.KBChannels{BM25: true})
	if err != nil {
		t.Fatalf("第二空间审计测试知识库创建失败：%v", err)
	}
	firstLogs := call(h, http.MethodGet, firstPath+"/audit-logs?action=kb.create&page_size=20", "", &firstOwner, "")
	expect(t, firstLogs, http.StatusOK, firstKB.ID)
	if strings.Contains(firstLogs.Body.String(), secondKB.ID) {
		t.Fatal("空间 Owner 的审计响应泄露其他空间知识库事件")
	}
	expect(t, call(h, http.MethodGet, secondPath+"/audit-logs", "", &firstOwner, ""), http.StatusNotFound, "not_found")
}
