package httpapi_test

import (
	"bytes"
	"context"
	"image/png"
	"net/http"
	"os"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"myai-knowledge/internal/governance/httpapi"
	"myai-knowledge/internal/httpserver"
	"myai-knowledge/internal/ingest"
	parserv1 "myai-knowledge/parser/v1"
)

// testPDFRenderer 在真实 gRPC 响应回到 Go 后触发测试中的权限变更。
type testPDFRenderer func(context.Context, []byte, uint32) (ingest.PDFPreview, error)

func (render testPDFRenderer) PreviewPDF(ctx context.Context, raw []byte, page uint32) (ingest.PDFPreview, error) {
	return render(ctx, raw, page)
}

func TestPostgresPDFPreviewPermissionsAndRender(t *testing.T) {
	address := os.Getenv("KNOWLEDGE_PARSER_TEST_ADDR")
	if address == "" {
		t.Skip("需要独立 Python gRPC 和 Poppler 测试实例")
	}
	f := newPublicationFixture(t)
	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	parser := ingest.GRPCParser{Client: parserv1.NewParserClient(connection), Token: os.Getenv("KNOWLEDGE_PARSER_TEST_TOKEN")}
	router, err := ingest.NewParserRouter(parser, nil)
	if err != nil {
		t.Fatal(err)
	}
	controller, err := ingest.NewParserController(f.store, router)
	if err != nil {
		t.Fatal(err)
	}
	f.docs.PDFRenderer = controller
	h := httpserver.New(f.logger)
	if err := httpapi.Register(h, f.svc, origin, f.logger, f.docs, nil); err != nil {
		t.Fatal(err)
	}
	expect(t, call(h, http.MethodGet, "/api/v1/system/capabilities", "", nil, ""), 200, `"pdf_preview":true`)

	// 1. 在受限库上传真实两页合成 PDF，Viewer 只有独立授予的内容权。
	kb := f.makeKB(t, "PDF 派生页联调库", false)
	raw, err := os.ReadFile("../../ingest/testdata/two-page-preview.pdf")
	if err != nil {
		t.Fatal(err)
	}
	created := formalUpload(t, h, kb, &f.owner, "两页.pdf", string(raw))
	expect(t, created, http.StatusAccepted, "")
	var result struct {
		Version struct {
			ID string `json:"id"` // 上传返回的版本 UUID。
		} `json:"version"` // 上传版本摘要。
	}
	decodeResponse(t, created, &result)
	version := kb + "/versions/" + result.Version.ID
	path := version + "/preview/pdf"
	viewer, viewerID := acceptNewMember(t, h, issueMember(t, h, f.space, &f.owner, "pdf-viewer@example.test", "viewer").URL, "viewer")
	expect(t, call(h, http.MethodGet, path, "", &viewer, ""), http.StatusNotFound, "not_found")
	grant := kb + "/access-grants/" + viewerID
	expect(t, call(h, http.MethodPut, grant, `{"content_access":true,"download_original":false}`, &f.owner, origin), http.StatusOK, "")
	expect(t, call(h, http.MethodGet, version+"/original", "", &viewer, ""), http.StatusForbidden, "forbidden")

	// 2. 总页数含空白尾页；两页图片均经真实 Python 渲染，越界页按 404 返回。
	expect(t, call(h, http.MethodGet, path, "", &viewer, ""), http.StatusOK, `"page_count":2`)
	first := call(h, http.MethodGet, path+"/pages/1", "", &viewer, "")
	last := call(h, http.MethodGet, path+"/pages/2", "", &viewer, "")
	for _, page := range []*http.Response{first.Result(), last.Result()} {
		if page.StatusCode != http.StatusOK || page.Header.Get("Content-Type") != "image/png" || page.Header.Get("Cache-Control") != "private, no-store" {
			t.Fatalf("派生页响应状态或标头异常：%d", page.StatusCode)
		}
		cfg, err := png.DecodeConfig(page.Body)
		_ = page.Body.Close()
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 1800 || cfg.Height > 1800 {
			t.Fatalf("派生图像尺寸或格式错误：%+v / %v", cfg, err)
		}
	}
	if bytes.Equal(first.Body.Bytes(), last.Body.Bytes()) {
		t.Fatal("内容页与空白尾页返回同一张图片")
	}
	expect(t, call(h, http.MethodGet, path+"/pages/3", "", &viewer, ""), http.StatusNotFound, "not_found")

	// 3. 渲染期间撤销权限，当前响应与后续请求均不得返回图像。
	f.docs.PDFRenderer = testPDFRenderer(func(ctx context.Context, raw []byte, page uint32) (ingest.PDFPreview, error) {
		preview, err := controller.PreviewPDF(ctx, raw, page)
		if err == nil {
			expect(t, call(h, http.MethodPut, grant, `{"content_access":false,"download_original":false}`, &f.owner, origin), http.StatusOK, "")
		}
		return preview, err
	})
	expect(t, call(h, http.MethodGet, path+"/pages/1", "", &viewer, ""), http.StatusNotFound, "not_found")
	expect(t, call(h, http.MethodGet, path, "", &viewer, ""), http.StatusNotFound, "not_found")
}
