package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

type parserStrategyFixture struct{}

func (parserStrategyFixture) Parse(context.Context, string, []byte) ([]Block, error) {
	return []Block{{Text: "ready"}}, nil
}

type parserSettingsFixture struct {
	settings ParserSettings
}

func (f *parserSettingsFixture) ParserSettings(context.Context) (ParserSettings, error) {
	return f.settings, nil
}

func (f *parserSettingsFixture) SetParserSettings(_ context.Context, expected int64, strategyID, actorID string) (ParserSettings, error) {
	if expected != f.settings.Version {
		return ParserSettings{}, ErrParserStrategyConflict
	}
	f.settings.ActiveStrategyID = strategyID
	f.settings.Version++
	f.settings.UpdatedBy = actorID
	return f.settings, nil
}

func TestParserRouterDoesNotFallbackWhenStrategyUnavailable(t *testing.T) {
	router, err := NewParserRouter(parserStrategyFixture{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := router.Resolve(context.Background(), ParserStrategyOpenSandboxV1); !errors.Is(err, ErrParserStrategyUnavailable) {
		t.Fatalf("expected unavailable strategy, got %v", err)
	}
	modes := router.Strategies()
	if len(modes) != 2 || modes[1].Status != "unconfigured" {
		t.Fatalf("unexpected strategy snapshot: %#v", modes)
	}
}

func TestParserControllerSwitchesOnlyWithExpectedVersion(t *testing.T) {
	store := &parserSettingsFixture{settings: ParserSettings{ActiveStrategyID: ParserStrategyGRPCV1, Version: 1}}
	router, err := NewParserRouter(parserStrategyFixture{}, parserStrategyFixture{})
	if err != nil {
		t.Fatal(err)
	}
	controller, err := NewParserController(store, router)
	if err != nil {
		t.Fatal(err)
	}
	view, err := controller.Switch(context.Background(), 1, ParserStrategyOpenSandboxV1, "actor-1")
	if err != nil || view.Settings.ActiveStrategyID != ParserStrategyOpenSandboxV1 || view.Settings.Version != 2 {
		t.Fatalf("unexpected switch result: %#v, %v", view, err)
	}
	if _, err := controller.Switch(context.Background(), 1, ParserStrategyGRPCV1, "actor-2"); !errors.Is(err, ErrParserStrategyConflict) {
		t.Fatalf("expected optimistic conflict, got %v", err)
	}
}

func TestOpenSandboxConfigSkipsIncompleteConfiguration(t *testing.T) {
	keys := []string{"KNOWLEDGE_OPENSANDBOX_ENDPOINT", "KNOWLEDGE_OPENSANDBOX_PROTOCOL", "KNOWLEDGE_OPENSANDBOX_API_KEY", "KNOWLEDGE_OPENSANDBOX_IMAGE", "KNOWLEDGE_OPENSANDBOX_IMAGE_USERNAME", "KNOWLEDGE_OPENSANDBOX_IMAGE_PASSWORD", "KNOWLEDGE_OPENSANDBOX_TASK", "KNOWLEDGE_OPENSANDBOX_TIMEOUT_SECONDS", "KNOWLEDGE_OPENSANDBOX_MEMORY_MB", "KNOWLEDGE_OPENSANDBOX_CPU_COUNT"}
	original := make(map[string]string, len(keys))
	for _, key := range keys {
		original[key] = os.Getenv(key)
		_ = os.Unsetenv(key)
	}
	t.Cleanup(func() {
		for _, key := range keys {
			if original[key] == "" {
				_ = os.Unsetenv(key)
			} else {
				_ = os.Setenv(key, original[key])
			}
		}
	})
	_ = os.Setenv("KNOWLEDGE_OPENSANDBOX_ENDPOINT", "sandbox.local:8080")
	config, configured, err := OpenSandboxConfigFromEnv()
	if err != nil || configured || config.Endpoint == "" {
		t.Fatalf("incomplete sandbox configuration should be skipped: %#v, %v, %v", config, configured, err)
	}
}

func TestParserSandboxUsesDefaultDenyEgress(t *testing.T) {
	// 1. 解析任务仅处理已上传文件；OpenSandbox 请求不得允许沙盒主动连接外部地址。
	policy := parserSandboxNetworkPolicy()
	if policy == nil || policy.DefaultAction != "deny" || len(policy.Egress) != 0 {
		t.Fatalf("解析沙盒必须默认拒绝所有出站连接：%+v", policy)
	}
	encoded, err := json.Marshal(policy)
	if err != nil || string(encoded) != `{"defaultAction":"deny"}` {
		t.Fatalf("拒绝策略未以 OpenSandbox API 契约编码：%s / %v", encoded, err)
	}
}
