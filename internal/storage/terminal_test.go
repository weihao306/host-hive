package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTerminalMetadataAndRestart(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "terminal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	session := TerminalSession{ID: "first", NodeID: "node", Owner: "admin", UserID: "root", Status: "running", StartedAt: time.Now(), Columns: 80, Rows: 24}
	if err := store.CreateTerminalSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishTerminalSession(t.Context(), session.ID, "pty_exit", 7, 9); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishTerminalSession(t.Context(), session.ID, "wrong", 0, 0); err != nil {
		t.Fatal(err)
	}
	var row TerminalSession
	if err := store.db.First(&row, "id = ?", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.TerminationReason != "pty_exit" || row.InputBytes != 7 || row.OutputBytes != 9 || row.FinishedAt == nil {
		t.Fatalf("metadata=%+v", row)
	}
	session.ID = "interrupted"
	if err := store.CreateTerminalSession(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	if err := store.CloseInterruptedTerminals(t.Context()); err != nil {
		t.Fatal(err)
	}
	var interrupted TerminalSession
	if err := store.db.First(&interrupted, "id = ?", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	if interrupted.TerminationReason != "server_restarted" || interrupted.Status != "closed" {
		t.Fatalf("restart=%+v", interrupted)
	}
}
