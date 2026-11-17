package files

import (
	"bytes"
	"context"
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

func TestRemoteFileUploadForwarding(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "file-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "file-token", types.Node{Name: "file-agent", Hostname: "file-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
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
	finished := make(chan struct{})
	chunkWritten := make(chan struct{})
	releaseChunk := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			response := handler.Execute(t.Context(), request)
			if request.Method == http.MethodPut {
				close(chunkWritten)
				select {
				case <-releaseChunk:
				case <-t.Context().Done():
					return
				}
			}
			if agent.WriteJSON(response) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()
	base := "/api/nodes/" + node + "/files"
	request := func(method, path string, data []byte, want int) *httptest.ResponseRecorder {
		t.Helper()
		response := fileConsoleRequest(t, router, method, base+path, data)
		if response.Code != want {
			t.Fatalf("%s %s: %d %s; want %d", method, path, response.Code, response.Body, want)
		}
		return response
	}
	response := request("GET", "", nil, 200)
	var list types.FileList
	json.Unmarshal(response.Body.Bytes(), &list)
	if list.Path != root {
		t.Fatal("directory not read from Agent", list)
	}
	request("GET", "/settings", nil, 200)
	request("GET", "/content?path="+root+"/file", nil, 501)
	content := []byte{0, 255, 1, 2, 3}
	metadata, _ := json.Marshal(FileUploadInput{Path: root, Name: "new/file.bin", Size: int64(len(content)), Policy: "skip"})
	response = request("POST", "/uploads", metadata, 201)
	var created FileUploadResult
	json.Unmarshal(response.Body.Bytes(), &created)
	path := "/uploads/" + created.ID
	// Simulate pause after the Agent accepted a chunk but before its reply.
	// The next progress request must use the same connection and confirmed offset.
	chunkContext, cancelChunk := context.WithCancel(t.Context())
	defer cancelChunk()
	chunk := httptest.NewRequest("PUT", base+path+"?offset=0", bytes.NewReader(content)).WithContext(chunkContext)
	chunk.Header.Set("Origin", "http://example.com")
	chunk.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	chunkFinished := make(chan struct{})
	go func() { router.ServeHTTP(httptest.NewRecorder(), chunk); close(chunkFinished) }()
	select {
	case <-chunkWritten:
	case <-time.After(5 * time.Second):
		t.Fatal("chunk was not forwarded")
	}
	cancelChunk()
	close(releaseChunk)
	select {
	case <-chunkFinished:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled chunk did not finish")
	}
	response = request("GET", path, nil, 200)
	var progress FileUploadResult
	if err := json.Unmarshal(response.Body.Bytes(), &progress); err != nil || progress.Offset != int64(len(content)) {
		t.Fatal("pause lost confirmed chunk", progress, err)
	}
	// IDs are bound to the owning node, even when another node knows the ID.
	other := fileConsoleRequest(t, router, "GET", "/api/nodes/local/files/uploads/"+created.ID, nil)
	if other.Code != 404 {
		t.Fatal(other.Code, other.Body)
	}
	settings.Whitelist[0].ReadOnly = true
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	request("POST", path+"/complete", nil, 403)
	settings.Whitelist[0].ReadOnly = false
	settingBody, _ := json.Marshal(types.FileSettingsInput{Enabled: true, DefaultRoot: root, Whitelist: settings.Whitelist})
	request("PUT", "/settings", settingBody, 200)
	response = request("POST", path+"/complete", nil, 200)
	repeat := request("POST", path+"/complete", nil, 200)
	if response.Body.String() != repeat.Body.String() {
		t.Fatal("lost completion cannot be retried")
	}
	data, err := os.ReadFile(filepath.Join(root, "new/file.bin"))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatal(data, err)
	}
	// An untrusted origin is rejected before any channel operation.
	untrusted := httptest.NewRequest("POST", base+"/uploads", bytes.NewReader(metadata))
	untrusted.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	untrusted.Header.Set("Origin", "http://evil.example")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, untrusted)
	if recorder.Code != 403 {
		t.Fatal(recorder.Code, recorder.Body)
	}
	if err := s.store.(*storage.Store).RevokeAgent(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	request("GET", "", nil, 403)
}

func TestAgentFileChannelPolicy(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	for _, test := range []struct {
		insecure bool
		want     int
	}{{false, 403}, {true, 401}} {
		s.allowInsecure = func() bool { return test.insecure }
		request := httptest.NewRequest("GET", "/api/agent/files", nil)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatal(response.Code, response.Body)
		}
	}
}

func TestRemoteFileSettingsDoNotResolveControlCenterLinks(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(root, "alias")
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	input := types.FileSettingsInput{Enabled: true, DefaultRoot: target, Whitelist: []types.FilePath{{Path: alias}}}
	if _, err := normalizeFileSettings(types.Node{ID: "remote", ConnectionType: "agent"}, input); err == nil {
		t.Fatal("remote default root was accepted using control-center symlink")
	}
	if _, err := normalizeFileSettings(types.Node{ID: localNodeID, ConnectionType: "local"}, input); err != nil {
		t.Fatal("local symlink settings regressed", err)
	}
	input.DefaultRoot = filepath.Join(alias, "child")
	if _, err := normalizeFileSettings(types.Node{ID: "remote", ConnectionType: "agent"}, input); err != nil {
		t.Fatal("lexically valid remote root rejected", err)
	}
}
