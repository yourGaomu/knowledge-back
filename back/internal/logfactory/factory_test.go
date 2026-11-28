package logfactory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFactoryAppendsAndRotatesStructuredEvents(t *testing.T) {
	dir := t.TempDir()
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	logger := f.Logger("governance")
	logger.Info("test.first", "request_id", "test-id")
	logger.Error("test.second", "request_id", "test-id")
	path := filepath.Join(dir, "log", "log.txt")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if len(lines) != 2 {
		t.Fatal("expected two appended lines")
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatal("log event is not structured JSON")
		}
	}
	f.file.limit = 1
	logger.Info("test.rotated")
	backup, err := os.ReadFile(path + ".1")
	if err != nil || string(backup) != string(content) {
		t.Fatal("rotation did not retain the previous log")
	}
	active, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(active), "test.rotated") {
		t.Fatal("new active file does not contain the new event")
	}
}
