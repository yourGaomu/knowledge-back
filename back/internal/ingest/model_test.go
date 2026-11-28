package ingest

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"myai-knowledge/internal/httpserver"
)

func TestSplitKeepsUnicodeAndSource(t *testing.T) {
	blocks := []Block{
		{Text: strings.Repeat("知", 900), Source: Source{Page: 2}},
		{Text: "下一页", Source: Source{Page: 3}},
	}
	chunks, err := Split(blocks)
	if err != nil || len(chunks) != 3 {
		t.Fatalf("wanted 3 chunks, got %d", len(chunks))
	}
	sizes := []int{800, 100, 3}
	pages := []uint32{2, 2, 3}
	for index, chunk := range chunks {
		if !utf8.ValidString(chunk.Text) || utf8.RuneCountInString(chunk.Text) != sizes[index] ||
			chunk.Ordinal != index+1 || chunk.Source.Page != pages[index] {
			t.Fatalf("unexpected chunk %d: %d runes, ordinal %d, page %d", index, utf8.RuneCountInString(chunk.Text), chunk.Ordinal, chunk.Source.Page)
		}
	}
}

func TestMissingCredentialNeverReachesRepository(t *testing.T) {
	api := httpserver.New(slog.New(slog.DiscardHandler))
	API{Token: "local-test-token-should-not-be-returned"}.Register(api)
	response := httptest.NewRecorder()
	api.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/versions", nil))
	if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "local-test-token") {
		t.Fatalf("unexpected response: status %d, body %q", response.Code, response.Body.String())
	}
}
