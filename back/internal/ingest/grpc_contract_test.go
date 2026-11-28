package ingest

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	parserv1 "myai-knowledge/parser/v1"
)

// TestParserChunkContract 用独立 Python Worker 验证本期协议和 Go 切片使用的是同一份结构。
func TestParserChunkContract(t *testing.T) {
	address := os.Getenv("KNOWLEDGE_PARSER_TEST_ADDR")
	if address == "" {
		t.Skip("未配置独立的 Python 解析测试服务")
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parser := GRPCParser{Client: parserv1.NewParserClient(conn), Token: os.Getenv("KNOWLEDGE_PARSER_TEST_TOKEN")}
	initial, err := parser.Status(ctx)
	if err != nil || !initial.GetReady() || initial.GetMaxBlocks() != maxChunkBlocks || initial.GetMaxTextBytes() != maxChunkInputBytes || len(initial.GetEngines()) != 5 {
		t.Fatalf("Python 工厂状态或 IR 预算与 Go 契约不一致：%v", err)
	}
	blocks, err := parser.Parse(ctx, "制度.md", []byte("# 财务\n## 报销\n超过三千。\n经理审批。\n## 报销\n例外。"))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 6 || blocks[1].Structure.Kind != "heading" || blocks[1].Structure.HeadingLevel != 2 ||
		!reflect.DeepEqual(blocks[3].Source.HeadingPath, []string{"财务", "报销"}) || blocks[3].Source.Line != 4 {
		t.Fatal("Python IR 结构与 Go 契约不一致")
	}
	chunks, err := Split(blocks)
	if err != nil || len(chunks) != 3 || chunks[1].Text != "## 报销\n超过三千。\n经理审批。" || len(chunks[1].Spans) != 3 {
		t.Fatalf("解析结果未按章节及来源切片: %v", err)
	}
	final, err := parser.Status(ctx)
	if err != nil || markdownCalls(final) <= markdownCalls(initial) {
		t.Fatalf("解析调用未计入对应工厂：%v", err)
	}
}

func markdownCalls(status *parserv1.StatusResponse) uint64 {
	for _, engine := range status.GetEngines() {
		if engine.GetEngineId() == "markdown_v1" && engine.GetIrVersion() == 1 {
			return engine.GetOk()
		}
	}
	return 0
}
