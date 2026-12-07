package modelruntime

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"myai-knowledge/internal/modelegress"
	"myai-knowledge/internal/modelprovider"
	"myai-knowledge/internal/registry"
)

type testGate func(context.Context, Binding, Capability) (string, error)

func TestGraphTimeoutOnlyChangesGraphCalls(t *testing.T) {
	// 1. 从最终出站授权上下文读取时限，覆盖工厂与 HTTP 出站的双重限制。
	for _, tc := range []struct {
		capability Capability
		limit      time.Duration
	}{{Graph, 60 * time.Second}, {Chat, 15 * time.Second}} {
		r, err := NewWithGraphTimeout(testGate(func(ctx context.Context, _ Binding, got Capability) (string, error) {
			deadline, ok := ctx.Deadline()
			if left := time.Until(deadline); !ok || got != tc.capability || left < tc.limit-time.Second || left > tc.limit {
				t.Fatalf("用途 %s 的有效时限为 %s", got, left)
			}
			return "", modelprovider.ErrDenied
		}), 60*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		binding := Binding{SpaceID: "s", EndpointID: "ep", CredentialID: "key", Version: 1,
			Adapter: modelprovider.OpenAIChat, Model: "fixture", BaseURL: "https://fixture.example/v1"}
		if err := r.ProbeCredential(t.Context(), binding, tc.capability); !errors.Is(err, modelprovider.ErrDenied) {
			t.Fatalf("合成测试未经过出站授权：%v", err)
		}
	}
}

func (g testGate) Authorize(ctx context.Context, b Binding, c Capability) (string, error) {
	return g(ctx, b, c)
}

func TestRuntimeReportsSeparatePreflightAndCallOutcomes(t *testing.T) {
	checks := 0
	r, err := New(testGate(func(context.Context, Binding, Capability) (string, error) { checks++; return "fixture-key", nil }))
	if err != nil {
		t.Fatal(err)
	}
	b := Binding{SpaceID: "space", EndpointID: "endpoint", CredentialID: "key", Version: 1, Adapter: modelprovider.OpenAIChat,
		BaseURL: "https://10.9.0.8/v1", InternalNets: []netip.Prefix{netip.MustParsePrefix("10.9.0.0/24")}, Model: "test-model"}
	if err := r.Preflight(t.Context(), b, Chat); err != nil || checks != 1 {
		t.Fatalf("已绑定用途未通过预检：%v", err)
	}
	if _, err := r.Chat(t.Context(), b); err != nil || checks != 1 {
		t.Fatalf("构造 Provider 不应读取授权：%v", err)
	}
	for _, report := range r.Reports() {
		if report.ID == modelprovider.OpenAIChat && report.Capability == string(Chat) {
			if report.Calls.Health.OK != 1 || report.Calls.Work.OK != 0 {
				t.Fatalf("预检混入业务计数：%+v", report.Calls)
			}
			return
		}
	}
	t.Fatal("没有发现 Chat 工厂的运行指标")
}

func TestRuntimeBindsFactoryAndRequiresCapabilityAuthorizationPerRequest(t *testing.T) {
	var seen []Capability
	approved := netip.MustParsePrefix("10.20.0.0/24")
	r, err := New(testGate(func(_ context.Context, b Binding, c Capability) (string, error) {
		if b.SpaceID != "s" || b.KBID != "kb" || b.EndpointID != "ep" || b.Version != 2 || b.CredentialID != "key-id" || b.InternalNets[0] != approved {
			t.Fatal("授权收到的不是构造时的绑定快照")
		}
		b.InternalNets[0] = netip.Prefix{}
		seen = append(seen, c)
		return "", errors.New("敏感授权原因")
	}))
	if err != nil {
		t.Fatal(err)
	}
	b := Binding{SpaceID: "s", KBID: "kb", EndpointID: "ep", Version: 2, CredentialID: "key-id", Adapter: modelprovider.OpenAIChat,
		BaseURL: "https://fixture.example/v1", InternalNets: []netip.Prefix{approved}, Model: "fixture"}
	graph, err := r.GraphExtractor(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := r.Chat(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reranker(t.Context(), b); !errors.Is(err, registry.ErrUnknownFactory) || len(seen) != 0 {
		t.Fatalf("错误能力被构造或构造器提前读取了授权：%v", err)
	}
	b.InternalNets[0] = netip.Prefix{}
	for range 2 {
		if _, err := graph.Extract(t.Context(), "fixture evidence"); err != modelprovider.ErrDenied {
			t.Fatalf("拒绝未转为安全错误：%v", err)
		}
	}
	if _, err := chat.Complete(t.Context(), "fixture instruction", "fixture prompt"); err != modelprovider.ErrDenied {
		t.Fatalf("未拒绝无权限聊天请求：%v", err)
	}
	if !slices.Equal(seen, []Capability{Graph, Graph, Chat}) {
		t.Fatalf("未逐次校验用途或用途混用：%v", seen)
	}
	if _, err := New(nil); !errors.Is(err, modelegress.ErrConfig) {
		t.Fatal("无治理授权门时不应构造模型运行时")
	}
}
