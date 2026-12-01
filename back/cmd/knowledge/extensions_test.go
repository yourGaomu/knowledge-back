package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"myai-knowledge/internal/ingest"
	"myai-knowledge/internal/logfactory"
	"myai-knowledge/internal/registry"
	parserv1 "myai-knowledge/parser/v1"
)

type parserProbeFixture struct {
	parserv1.UnimplementedParserServer
}

func (parserProbeFixture) Status(context.Context, *parserv1.StatusRequest) (*parserv1.StatusResponse, error) {
	return &parserv1.StatusResponse{Ready: true, Engines: []*parserv1.EngineStatus{
		{EngineId: "fixture_v1", Extensions: []string{"secret-metadata"}, Ok: 2}, {EngineId: "hidden/fixture-key"},
	}}, nil
}

func TestFactorySnapshotUsesOnlySafeFieldsInLog(t *testing.T) {
	listener := bufconn.Listen(32 << 10)
	server := grpc.NewServer()
	parserv1.RegisterParserServer(server, parserProbeFixture{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///fixture", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	dir := t.TempDir()
	logs, err := logfactory.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	chunkers, err := ingest.NewChunkerRegistry()
	if err != nil {
		t.Fatal(err)
	}
	worker, err := chunkers.Build(t.Context(), ingest.StructuredV1, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Split([]ingest.Block{{Text: "合成保密正文"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	observeFactoryTick(ctx, logs.Logger("extensions"), nil, ingest.GRPCParser{Client: parserv1.NewParserClient(conn), Token: "fixture-key"}, []func() []registry.Report{chunkers.Reports})
	data, err := os.ReadFile(filepath.Join(dir, "log", "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{`"event":"extensions.go_stats"`, `"id":"structured_v1"`, `"event":"extensions.parser_stats"`, `"ok":2`} {
		if !strings.Contains(string(data), marker) {
			t.Errorf("工厂日志缺少字段 %s", marker)
		}
	}
	for _, secret := range []string{"fixture-key", "合成保密正文", "secret-metadata"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("工厂快照包含未允许的值")
		}
	}
}
