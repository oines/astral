package persistence

import (
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestProcessOutputSummaryKeepsEmbeddedNUL(t *testing.T) {
	RunStoreContract(t, checkProcessOutputSummaryKeepsEmbeddedNUL)
}

func checkProcessOutputSummaryKeepsEmbeddedNUL(t *testing.T, store *Store) {
	record := struct {
		domain.Meta
		SessionID   string `json:"session_id"`
		ExecutionID string `json:"execution_id"`
		Output      string `json:"output"`
		Error       string `json:"error"`
	}{Meta: domain.Meta{ID: "execution"}, SessionID: "session", ExecutionID: "execution", Output: "\x00", Error: "error\x00detail"}
	if err := store.Save(t.Context(), "process_outputs", &record.Meta, &record); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ProcessOutputSummaries(t.Context(), record.SessionID)
	if err != nil || len(rows) != 1 || !rows[0].HasOutput || rows[0].Error != record.Error {
		t.Fatalf("process summary: %+v, %v", rows, err)
	}
}

func TestPurgeSessionProcessesIncludesLegacyHandles(t *testing.T) {
	RunStoreContract(t, checkPurgeSessionProcessesIncludesLegacyHandles)
}

func checkPurgeSessionProcessesIncludesLegacyHandles(t *testing.T, store *Store) {
	for _, id := range []string{"removed", "kept"} {
		legacy := struct {
			domain.Meta
			SessionID string `json:"session_id"`
		}{Meta: domain.Meta{ID: id}, SessionID: id}
		if err := store.Save(t.Context(), "process_handles", &legacy.Meta, &legacy); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Update(t.Context(), func(tx *Tx) error { return tx.PurgeSessionProcesses(t.Context(), "removed") }); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Retained(t.Context(), "process_handles")
	if err != nil || len(rows) != 1 || rows[0].ID != "kept" {
		t.Fatalf("unexpected retained handles: %+v, %v", rows, err)
	}
}
