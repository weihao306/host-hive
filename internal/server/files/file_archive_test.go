package files

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func createArchiveRequest(t *testing.T, router http.Handler, nodeID, path, format string, keep bool) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(types.FileArchiveInput{Path: path, Format: format, Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	return fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/files/archives", body)
}

func waitArchiveReady(t *testing.T, router http.Handler, nodeID, archiveID string) types.FileArchive {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/files/archives/"+archiveID, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", response.Code, response.Body)
		}
		var archive types.FileArchive
		if err := json.Unmarshal(response.Body.Bytes(), &archive); err != nil {
			t.Fatalf("decode status: %v body=%s", err, response.Body)
		}
		switch archive.Status {
		case archiveStatusReady:
			return archive
		case archiveStatusFailed:
			t.Fatalf("pack failed: %s", archive.Error)
		case archiveStatusCanceled:
			t.Fatalf("pack canceled unexpectedly")
		}
		if time.Now().After(deadline) {
			t.Fatalf("archive did not become ready: %+v", archive)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func archiveEntries(t *testing.T, data []byte, format string) map[string]string {
	t.Helper()
	entries := make(map[string]string)
	switch format {
	case "tgz":
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		tarReader := tar.NewReader(reader)
		for {
			header, err := tarReader.Next()
			if errors.Is(err, io.EOF) {
				return entries
			}
			if err != nil {
				t.Fatal(err)
			}
			entries[header.Name] = ""
			if header.Typeflag == tar.TypeReg {
				content, err := io.ReadAll(tarReader)
				if err != nil {
					t.Fatal(err)
				}
				entries[header.Name] = string(content)
			}
		}
	case "zip":
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range reader.File {
			entries[file.Name] = ""
			if file.FileInfo().IsDir() {
				continue
			}
			opened, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(opened)
			opened.Close()
			if err != nil {
				t.Fatal(err)
			}
			entries[file.Name] = string(content)
		}
	}
	return entries
}

func TestLocalDirectoryArchiveDownload(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "shop")
	writeTestFile(t, filepath.Join(source, "index.html"), "<h1>shop</h1>")
	writeTestFile(t, filepath.Join(source, "conf", "app.ini"), "app=1")

	response := createArchiveRequest(t, router, localNodeID, source, "tgz", true)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Status != archiveStatusPacking || created.Name != "shop.tgz" || created.Source != source || !created.Keep {
		t.Fatalf("created=%+v", created)
	}

	ready := waitArchiveReady(t, router, localNodeID, created.ID)
	if ready.Size <= 0 || ready.Files != 2 || ready.Dirs != 2 {
		t.Fatalf("ready=%+v", ready)
	}
	if ready.ExpiresAt == "" {
		t.Fatal("ready archive must carry expires_at")
	}

	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", download.Code, download.Body)
	}
	if got := download.Header().Get("Content-Length"); got != strconv.FormatInt(ready.Size, 10) {
		t.Fatalf("content-length=%q want %d", got, ready.Size)
	}
	entries := archiveEntries(t, download.Body.Bytes(), "tgz")
	if entries["shop/index.html"] != "<h1>shop</h1>" || entries["shop/conf/app.ini"] != "app=1" {
		t.Fatalf("entries=%v", entries)
	}

	// Keep=true 的压缩包在有效期内可以再次下载。
	again := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if again.Code != http.StatusOK {
		t.Fatalf("second download status=%d body=%s", again.Code, again.Body)
	}
	if err := os.MkdirAll(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	deleteResponse := fileConsoleRequest(t, router, http.MethodDelete, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID, nil)
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", deleteResponse.Code, deleteResponse.Body)
	}
	status := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID, nil)
	if status.Code != http.StatusNotFound {
		t.Fatalf("status after delete=%d body=%s", status.Code, status.Body)
	}
}

func TestLocalArchiveInvalidatedWhenWhitelistChanges(t *testing.T) {
	handler, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "policy")
	writeTestFile(t, filepath.Join(source, "one.txt"), "one")
	response := createArchiveRequest(t, router, localNodeID, source, "tgz", true)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	waitArchiveReady(t, router, localNodeID, created.ID)
	if err := handler.store.SaveFileSetting(t.Context(), types.FileSettings{NodeID: localNodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root, ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusForbidden {
		t.Fatalf("download after whitelist change=%d body=%s", download.Code, download.Body)
	}
	status := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID, nil)
	if status.Code != http.StatusNotFound {
		t.Fatalf("status after invalidation=%d", status.Code)
	}
}

func TestLocalDirectoryArchiveDeletedAfterDownloadWhenNotKept(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "drop")
	writeTestFile(t, filepath.Join(source, "one.txt"), "one")

	response := createArchiveRequest(t, router, localNodeID, source, "zip", false)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "drop.zip" {
		t.Fatalf("name=%q", created.Name)
	}
	ready := waitArchiveReady(t, router, localNodeID, created.ID)
	if ready.Keep {
		t.Fatalf("keep=%v want false", ready.Keep)
	}
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", download.Code, download.Body)
	}
	entries := archiveEntries(t, download.Body.Bytes(), "zip")
	if entries["drop/one.txt"] != "one" {
		t.Fatalf("entries=%v", entries)
	}
	again := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if again.Code != http.StatusNotFound {
		t.Fatalf("download after delete status=%d body=%s", again.Code, again.Body)
	}
}

func TestExpiredKeptArchiveIsSwept(t *testing.T) {
	handler, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "kept")
	writeTestFile(t, filepath.Join(source, "one.txt"), "one")

	response := createArchiveRequest(t, router, localNodeID, source, "tgz", true)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	ready := waitArchiveReady(t, router, localNodeID, created.ID)
	if !ready.Keep {
		t.Fatalf("keep=%v want true", ready.Keep)
	}
	record := handler.archives.get(ready.ID)
	if record == nil {
		t.Fatalf("archive %s not registered", ready.ID)
	}
	record.mu.Lock()
	dir := record.dir
	record.expiresAt = time.Now().Add(-time.Second)
	record.mu.Unlock()
	if dir == "" {
		t.Fatal("archive temp dir not recorded")
	}

	handler.sweepArchives()

	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temp dir %s still present: %v", dir, err)
	}
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusNotFound {
		t.Fatalf("download after sweep status=%d body=%s", download.Code, download.Body)
	}
}

func TestArchiveRootRebuiltAfterRemoval(t *testing.T) {
	handler, router, root := newFileTestRouter(t)
	source := filepath.Join(root, "again")
	writeTestFile(t, filepath.Join(source, "one.txt"), "one")

	response := createArchiveRequest(t, router, localNodeID, source, "tgz", false)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if ready := waitArchiveReady(t, router, localNodeID, created.ID); ready.Size == 0 {
		t.Fatalf("archive size=%d", ready.Size)
	}
	handler.archiveRootMu.Lock()
	stale := handler.archiveRoot
	handler.archiveRootMu.Unlock()
	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}

	again := createArchiveRequest(t, router, localNodeID, source, "tgz", false)
	if again.Code != http.StatusAccepted {
		t.Fatalf("create after root removal status=%d body=%s", again.Code, again.Body)
	}
	if err := json.Unmarshal(again.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	waitArchiveReady(t, router, localNodeID, created.ID)
	handler.archiveRootMu.Lock()
	rebuilt := handler.archiveRoot
	handler.archiveRootMu.Unlock()
	if rebuilt == stale {
		t.Fatalf("archive root not rebuilt: %s", rebuilt)
	}
}

func TestCreateDirectoryArchiveValidation(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	file := filepath.Join(root, "plain.txt")
	writeTestFile(t, file, "text")

	cases := []struct {
		name   string
		path   string
		format string
		status int
	}{
		{"file target", file, "tgz", http.StatusBadRequest},
		{"unknown format", root, "rar", http.StatusBadRequest},
		{"missing path", filepath.Join(root, "missing"), "tgz", http.StatusNotFound},
		{"outside whitelist", "/etc", "tgz", http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			response := createArchiveRequest(t, router, localNodeID, c.path, c.format, false)
			if response.Code != c.status {
				t.Fatalf("status=%d want %d body=%s", response.Code, c.status, response.Body)
			}
		})
	}
}

func TestDeleteArchiveCancelsPacking(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	s.ensureArchiveRoot()
	canceled := make(chan struct{})
	var once sync.Once
	record := &fileArchive{
		id: "cancel-me", nodeID: localNodeID, name: "archive.tgz",
		source: root, format: "tgz", status: archiveStatusPacking,
		cancel: func() { once.Do(func() { close(canceled) }) },
	}
	if err := s.archives.start(record.id, record, func() {}); err != nil {
		t.Fatalf("register archive: %v", err)
	}

	response := fileConsoleRequest(t, router, http.MethodDelete, "/api/nodes/"+localNodeID+"/files/archives/"+record.id, nil)
	if response.Code != http.StatusAccepted {
		t.Fatalf("cancel status=%d body=%s", response.Code, response.Body)
	}
	var snapshot types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != archiveStatusCanceling {
		t.Fatalf("status=%q want canceling", snapshot.Status)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("cancel function was not called")
	}
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+localNodeID+"/files/archives/"+record.id+"/download", nil)
	if download.Code != http.StatusConflict {
		t.Fatalf("download while canceling status=%d body=%s", download.Code, download.Body)
	}
}

func TestAgentDirectoryArchiveThroughChannel(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	store := s.store.(*storage.Store)
	if err := store.CreateEnrollment(t.Context(), "archive-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := store.EnrollAgent(t.Context(), "archive-token", types.Node{Name: "archive-agent", Hostname: "archive-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := store.SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: node, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}},
	}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "site")
	writeTestFile(t, filepath.Join(source, "index.html"), "agent site")
	writeTestFile(t, filepath.Join(source, "data", "value.txt"), "value")

	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	handler := NewAgentFileHandler()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()

	response := createArchiveRequest(t, router, node, source, "tgz", false)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	ready := waitArchiveReady(t, router, node, created.ID)
	if ready.Status != archiveStatusReady || ready.Files != 2 || ready.Dirs != 2 {
		t.Fatalf("ready=%+v", ready)
	}
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", download.Code, download.Body)
	}
	entries := archiveEntries(t, download.Body.Bytes(), "tgz")
	if entries["site/index.html"] != "agent site" || entries["site/data/value.txt"] != "value" {
		t.Fatalf("entries=%v", entries)
	}
	// Keep=false：控制中心在完整转发后通知 Agent 删除临时压缩包。
	status := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/archives/"+created.ID, nil)
	if status.Code != http.StatusNotFound {
		t.Fatalf("status after download=%d body=%s", status.Code, status.Body)
	}
}

func TestAgentArchiveSettingsChangeStopsTransfer(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	store := s.store.(*storage.Store)
	if err := store.CreateEnrollment(t.Context(), "archive-policy-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := store.EnrollAgent(t.Context(), "archive-policy-token", types.Node{Name: "archive-policy-agent", Hostname: "archive-policy-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := store.SaveFileSetting(t.Context(), types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "site")
	writeTestFile(t, filepath.Join(source, "one.txt"), strings.Repeat("x", 2*agentDownloadChunkSize))
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	handler := NewAgentFileHandler()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			if request.Download != nil && request.Download.ArchiveTransfer != "" && request.Download.Offset == 0 && !request.Download.ReleaseArchive {
				if err := store.SaveFileSetting(t.Context(), types.FileSettings{NodeID: node, Enabled: false, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}); err != nil {
					t.Errorf("disable file access: %v", err)
				}
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()
	createdResponse := createArchiveRequest(t, router, node, source, "zip", true)
	if createdResponse.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", createdResponse.Code, createdResponse.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(createdResponse.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	waitArchiveReady(t, router, node, created.ID)
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusForbidden {
		t.Fatalf("download after settings change=%d body=%s", download.Code, download.Body)
	}
}

func TestAgentDirectoryArchiveUsesChunks(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	store := s.store.(*storage.Store)
	if err := store.CreateEnrollment(t.Context(), "archive-chunk-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := store.EnrollAgent(t.Context(), "archive-chunk-token", types.Node{Name: "archive-chunk-agent", Hostname: "archive-chunk-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := store.SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: node, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}},
	}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "big")
	large := make([]byte, 2*agentDownloadChunkSize+4096)
	for i := range large {
		large[i] = byte((i*2654435761 + i*i*40503) >> 13)
	}
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "big.bin"), large, 0o600); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	handler := NewAgentFileHandler()
	offsets := make(chan int64, 64)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			if request.Download != nil {
				select {
				case offsets <- request.Download.Offset:
				default:
				}
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()

	response := createArchiveRequest(t, router, node, source, "zip", false)
	if response.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileArchive
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	waitArchiveReady(t, router, node, created.ID)
	download := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/archives/"+created.ID+"/download", nil)
	if download.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", download.Code, download.Body)
	}
	var seen []int64
	for {
		select {
		case offset := <-offsets:
			seen = append(seen, offset)
			continue
		default:
		}
		break
	}
	if len(seen) < 2 {
		t.Fatalf("archive download used %d chunks, want at least 2: %v", len(seen), seen)
	}
	if seen[0] != 0 {
		t.Fatalf("first chunk offset=%d", seen[0])
	}
}

func TestGetArchiveUnknownNode(t *testing.T) {
	_, router, _ := newFileTestRouter(t)
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/missing/files/archives/abc", nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}
