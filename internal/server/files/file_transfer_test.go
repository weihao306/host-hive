package files

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestFileTransferCopyRecursiveHiddenAndSymlink(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "source")
	if err := os.MkdirAll(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(source, ".hidden"), "secret")
	if err := os.Symlink("missing", filepath.Join(source, "dangling")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "destination")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(types.FileTransferInput{Action: "copy", Paths: []string{source}, Destination: dest, Conflict: "keep_both"})
	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files/transfers/preflight", body)
	if response.Code != 200 {
		t.Fatalf("preflight status=%d body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files/transfers", body)
	if response.Code != 202 {
		t.Fatalf("start status=%d body=%s", response.Code, response.Body)
	}
	var job types.FileTransfer
	if err := json.Unmarshal(response.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	jobRef := s.transferByID(localNodeID, job.ID)
	if jobRef == nil {
		t.Fatal("transfer job missing")
	}
	job = waitForTransfer(t, jobRef)
	if job.Status != "done" || job.EntriesDone != 4 || job.EntriesTotal != 4 || job.Bytes != 6 {
		t.Fatalf("status=%s error=%s", job.Status, job.Error)
	}
	copyRoot := filepath.Join(dest, "source")
	if data, err := os.ReadFile(filepath.Join(copyRoot, ".hidden")); err != nil || string(data) != "secret" {
		t.Fatalf("hidden copy=%q err=%v", data, err)
	}
	if info, err := os.Stat(filepath.Join(copyRoot, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty dir missing: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(copyRoot, "dangling")); err != nil || target != "missing" {
		t.Fatalf("symlink=%q err=%v", target, err)
	}
}

func TestFileTransferSkipExistingFile(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "item.txt")
	writeTestFile(t, source, "source")
	dest := filepath.Join(root, "dest")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dest, "item.txt"), "existing")
	body, _ := json.Marshal(types.FileTransferInput{Action: "copy", Paths: []string{source}, Destination: dest, Conflict: "skip"})
	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files/transfers", body)
	if response.Code != 202 {
		t.Fatalf("skip start status=%d body=%s", response.Code, response.Body)
	}
	var job types.FileTransfer
	_ = json.Unmarshal(response.Body.Bytes(), &job)
	jobRef := s.transferByID(localNodeID, job.ID)
	if jobRef == nil {
		t.Fatal("transfer job missing")
	}
	job = waitForTransfer(t, jobRef)
	if job.Status != "done" || len(job.Skipped) != 1 {
		t.Fatalf("status=%s skipped=%v", job.Status, job.Skipped)
	}
	content, err := os.ReadFile(filepath.Join(dest, "item.txt"))
	if err != nil || string(content) != "existing" {
		t.Fatalf("destination content=%q err=%v", content, err)
	}
}

func TestFileTransferAgentMoveThroughChannel(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	store := s.store.(*storage.Store)
	if err := store.CreateEnrollment(t.Context(), "transfer-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential, err := store.EnrollAgent(t.Context(), "transfer-token", types.Node{Name: "transfer-agent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveFileSetting(t.Context(), types.FileSettings{NodeID: nodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "source")
	dest := filepath.Join(root, "destination")
	writeTestFile(t, filepath.Join(source, "a.txt"), "source")
	writeTestFile(t, filepath.Join(dest, "source", "existing.txt"), "existing")
	server := httptest.NewServer(router)
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	agent := NewAgentFileHandler()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer agent.Close()
		for {
			var request types.FileChannelRequest
			if conn.ReadJSON(&request) != nil || conn.WriteJSON(agent.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { conn.Close(); <-finished }()
	base := "/api/nodes/" + nodeID + "/files/transfers"
	body := fileMutationBody(t, types.FileTransferInput{Action: "move", Paths: []string{source}, Destination: dest})
	preview := fileConsoleRequest(t, router, http.MethodPost, base+"/preflight", body)
	if preview.Code != http.StatusOK {
		t.Fatalf("preflight status=%d body=%s", preview.Code, preview.Body)
	}
	start := fileConsoleRequest(t, router, http.MethodPost, base, body)
	var job types.FileTransfer
	if start.Code != http.StatusAccepted || json.Unmarshal(start.Body.Bytes(), &job) != nil || job.ID == "" {
		t.Fatalf("start status=%d body=%s", start.Code, start.Body)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		status := fileConsoleRequest(t, router, http.MethodGet, base+"/"+job.ID, nil)
		if status.Code != http.StatusOK || json.Unmarshal(status.Body.Bytes(), &job) != nil {
			t.Fatalf("poll status=%d body=%s", status.Code, status.Body)
		}
		if job.Status != "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job.Status != "done" || len(job.Completed) != 1 || job.Completed[0] != source {
		t.Fatalf("unexpected result: %+v", job)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source still exists: %v", err)
	}
	for path, want := range map[string]string{"source (2)/a.txt": "source", "source/existing.txt": "existing"} {
		if data, err := os.ReadFile(filepath.Join(dest, path)); err != nil || string(data) != want {
			t.Fatalf("%s = %q, err=%v", path, data, err)
		}
	}
}

func waitForTransfer(t *testing.T, job *fileTransferJob) types.FileTransfer {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state := job.snapshot()
		if state.Status != "running" {
			return state
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("transfer job did not finish")
	return types.FileTransfer{}
}
