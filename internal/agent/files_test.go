package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	fileapi "host-hive/internal/server/files"
	"host-hive/pkg/types"
)

// Exercise the production Agent connection against the production destination
// handlers, including multi-chunk resume and cleanup on disconnect.
func TestAgentFileConnectionUpload(t *testing.T) {
	root := t.TempDir()
	settings := types.FileSettings{Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	peers := make(chan *websocket.Conn, 1)
	finished := make(chan struct{})
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		peers <- conn
		<-finished
	}))
	defer httpServer.Close()
	defer close(finished)
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	defer peer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exited := make(chan struct{})
	go func() { runAgentFileConnection(ctx, agent); close(exited) }()
	request := func(method, path string, data []byte, want int) types.FileChannelResponse {
		t.Helper()
		peer.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := peer.WriteJSON(types.FileChannelRequest{Method: method, Path: "/api/nodes/local/files" + path, Settings: settings, Data: data}); err != nil {
			t.Fatal(err)
		}
		peer.SetReadDeadline(time.Now().Add(5 * time.Second))
		var result types.FileChannelResponse
		if err := peer.ReadJSON(&result); err != nil {
			t.Fatal(err)
		}
		if result.Status != want {
			t.Fatalf("%s %s = %d %s; want %d", method, path, result.Status, result.Data, want)
		}
		return result
	}
	payload := append(bytes.Repeat([]byte{0x91}, 4<<20), []byte("tail")...)
	metadata, _ := json.Marshal(fileapi.FileUploadInput{Path: root, Name: "folder/data.bin", Size: int64(len(payload)), Policy: "keep_both", Mode: "0640"})
	response := request("POST", "/uploads", metadata, 201)
	var created fileapi.FileUploadResult
	if err := json.Unmarshal(response.Data, &created); err != nil {
		t.Fatal(err)
	}
	path := "/uploads/" + created.ID
	request("PUT", path+"?offset=0", payload[:4<<20], 200)
	request("PUT", path+"?offset=0", []byte("repeat"), 409)
	response = request("GET", path, nil, 200)
	var progress fileapi.FileUploadResult
	json.Unmarshal(response.Data, &progress)
	if progress.Offset != 4<<20 {
		t.Fatal(progress)
	}
	// Latest settings are enforced by the destination, with cancellation still allowed.
	settings.Whitelist[0].ReadOnly = true
	request("PUT", path+fmt.Sprintf("?offset=%d", progress.Offset), []byte("tail"), 403)
	settings.Whitelist[0].ReadOnly = false
	request("PUT", path+fmt.Sprintf("?offset=%d", progress.Offset), []byte("tail"), 200)
	response = request("POST", path+"/complete", nil, 200)
	repeated := request("POST", path+"/complete", nil, 200)
	if !bytes.Equal(response.Data, repeated.Data) {
		t.Fatal("completion is not idempotent")
	}
	var result fileapi.FileUploadResult
	json.Unmarshal(response.Data, &result)
	data, err := os.ReadFile(filepath.Join(root, "folder/data.bin"))
	digest := sha256.Sum256(payload)
	if err != nil || !bytes.Equal(data, payload) || result.SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("content/digest mismatch", err)
	}
	info, _ := os.Stat(result.Path)
	if info.Mode().Perm() != 0640 {
		t.Fatal(info.Mode())
	}
	request("GET", "?path="+root+"/folder", nil, 200)
	directory, _ := json.Marshal(fileapi.FileDirectoryInput{Path: filepath.Join(root, "new")})
	request("POST", "/directories", directory, 201)
	request("POST", "/directories", directory, 409)
	// Rejected metadata never writes beyond the whitelist.
	outside, _ := json.Marshal(fileapi.FileUploadInput{Path: filepath.Dir(root), Name: "outside", Policy: "skip"})
	request("POST", "/uploads", outside, 403)
	response = request("POST", "/uploads", metadata, 201)
	json.Unmarshal(response.Data, &created)
	settings.Enabled = false
	request("DELETE", "/uploads/"+created.ID, nil, 204)
	settings.Enabled = true
	request("POST", "/uploads", metadata, 201)
	cancel()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not shut down")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "folder"))
	if len(entries) != 1 || entries[0].Name() != "data.bin" {
		t.Fatal("disconnect left unfinished files", entries)
	}
}

func TestAgentFileHandlerRejectsUnknownOperations(t *testing.T) {
	handler := fileapi.NewAgentFileHandler()
	defer handler.Close()
	for _, path := range []string{"/api/nodes/other/files", "/api/nodes/local/files/content", "/api/nodes/local/filesXYZ"} {
		result := handler.Execute(t.Context(), types.FileChannelRequest{Method: "GET", Path: path})
		if result.Status != 400 && result.Status != 404 {
			t.Fatal(result)
		}
	}
}
