package httpapi

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"myai-knowledge/internal/healthcheck"
)

func TestHealthStateLogsOnlyTransitionsAndDoesNotIncludeDetails(t *testing.T) {
	// 1. 使用内存日志器模拟健康页按固定周期重复轮询。
	var output bytes.Buffer
	h := &handler{logger: slog.New(slog.NewJSONHandler(&output, nil))}
	degraded := healthcheck.Report{Status: "degraded", Components: []healthcheck.Component{{Name: "neo4j", Status: "unknown", Message: "private endpoint"}}}

	// 2. 同一状态只记录一次，且不写入组件详情或连接信息。
	h.logHealthState(degraded, "request-1")
	h.logHealthState(degraded, "request-2")
	if got := strings.Count(output.String(), "health.degraded"); got != 1 {
		t.Fatalf("重复状态告警数 = %d，期望 1：%s", got, output.String())
	}
	if strings.Contains(output.String(), "private endpoint") {
		t.Fatal("健康详情不应进入运行日志")
	}

	// 3. 状态恢复时只写入一条恢复事件，供运维关联处理结果。
	h.logHealthState(healthcheck.Report{Status: "ok"}, "request-3")
	if !strings.Contains(output.String(), "health.recovered") {
		t.Fatalf("缺少恢复日志：%s", output.String())
	}
}
