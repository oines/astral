package persistence

import (
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestProcessOutputSummaryKeepsEmbeddedNUL(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	record := struct {
		domain.Meta
		SessionID   string `json:"session_id"`
		ExecutionID string `json:"execution_id"`
		Output      string `json:"output"`
		Error       string `json:"error"`
	}{Meta: domain.Meta{ID: "execution"}, SessionID: "session", ExecutionID: "execution", Output: "\x00", Error: "error\x00detail"}
	if err = store.Save(t.Context(), "process_outputs", &record.Meta, &record); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ProcessOutputSummaries(t.Context(), record.SessionID)
	if err != nil || len(rows) != 1 || !rows[0].HasOutput || rows[0].Error != record.Error {
		t.Fatalf("process summary: %+v, %v", rows, err)
	}
}
