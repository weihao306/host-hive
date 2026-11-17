package files

import (
	"context"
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

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func deleteRequest(t *testing.T, router http.Handler, method, path string, input types.FileDeleteInput) *httptest.ResponseRecorder {
	t.Helper()
	return fileConsoleRequest(t, router, method, path, fileMutationBody(t, input))
}

func TestFileDeletePreviewRequiresReferenceConfirmation(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	selected := filepath.Join(root, "site")
	writeTestFile(t, filepath.Join(selected, "index.html"), "hello")
	writeTestFile(t, filepath.Join(root, "ordinary.txt"), "ordinary")
	if err := s.store.(*storage.Store).CreateWebsite(t.Context(), types.Website{
		ID: "delete-site", NodeID: localNodeID, Domain: "delete.test", Target: selected,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSSLCertificate(t.Context(), types.SSLCertificate{
		ID: "delete-cert", NodeID: localNodeID, Domain: "delete.test", Status: "active", Webroot: selected,
	}); err != nil {
		t.Fatal(err)
	}
	input := types.FileDeleteInput{Paths: []string{selected, filepath.Join(root, "ordinary.txt")}}
	response := deleteRequest(t, router, http.MethodPost, "/api/nodes/local/files/delete/preflight", input)
	if response.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", response.Code, response.Body)
	}
	var preview types.FileDeletePreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.RequiresConfirmation || len(preview.Items) != 2 || !preview.Items[0].Sensitive || preview.Items[1].Sensitive {
		t.Fatalf("preview sensitivity=%+v", preview)
	}
	if len(preview.AffectedWebsites) != 1 || len(preview.AffectedCertificates) != 1 {
		t.Fatalf("preview references=%+v", preview)
	}
	if len(preview.Items[0].SensitiveReasons) != 2 {
		t.Fatalf("sensitive reasons=%+v", preview.Items[0].SensitiveReasons)
	}
	response = deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", input)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed status=%d want 400 body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(selected); err != nil {
		t.Fatal("unconfirmed delete removed path", err)
	}
	input.Confirm = "DELETE"
	response = deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", input)
	if response.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body)
	}
	var result types.FileDeleteResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Deleted) != 2 || result.FailedPath != "" || len(result.Remaining) != 0 || result.Error != "" {
		t.Fatalf("delete result=%+v", result)
	}
	if len(result.AffectedWebsites) != 1 || len(result.AffectedCertificates) != 1 {
		t.Fatalf("delete references=%+v", result)
	}
	for _, path := range input.Paths {
		if _, err := os.Lstat(path); !errorsIsNotExist(err) {
			t.Fatalf("path still exists %s: %v", path, err)
		}
	}
}

func errorsIsNotExist(err error) bool {
	return err != nil && os.IsNotExist(err)
}

func TestFileDeleteRecursesButDoesNotFollowFinalSymlink(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	directory := filepath.Join(root, "directory")
	target := filepath.Join(root, "target")
	link := filepath.Join(root, "link")
	writeTestFile(t, filepath.Join(directory, "nested", "file.txt"), "nested")
	writeTestFile(t, filepath.Join(target, "keep.txt"), "keep")
	if err := os.Symlink(target, filepath.Join(directory, "nested-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	response := deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", types.FileDeleteInput{Paths: []string{directory, link}})
	if response.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body)
	}
	var result types.FileDeleteResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Deleted) != 2 || result.FailedPath != "" {
		t.Fatalf("delete result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(target, "keep.txt")); err != nil {
		t.Fatal("symlink target was removed", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("symlink itself still exists", err)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatal("directory still exists", err)
	}
}

func TestFileDeletePreflightsWholeBatchBeforeRemoving(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	first := filepath.Join(root, "first")
	writeTestFile(t, first, "first")
	response := deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", types.FileDeleteInput{
		Paths: []string{first, filepath.Join(root, "missing")},
	})
	if response.Code != http.StatusNotFound {
		t.Fatalf("preflight status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatal("an invalid later path allowed an earlier deletion", err)
	}
}

func TestFileDeleteRejectsMoreThan64Paths(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	paths := make([]string, maxFileDeleteEntries+1)
	for index := range paths {
		paths[index] = filepath.Join(root, fmt.Sprintf("entry-%d", index))
	}
	response := deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", types.FileDeleteInput{Paths: paths})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("oversized batch status=%d body=%s", response.Code, response.Body)
	}
}

func TestFileDeleteRejectsInvalidNestedAndReadOnlyPaths(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "dir", "file.txt"), "x")
	for _, input := range []types.FileDeleteInput{
		{},
		{Paths: []string{"/"}},
		{Paths: []string{"relative"}},
		{Paths: []string{filepath.Join(root, "dir"), filepath.Join(root, "dir")}},
		{Paths: []string{filepath.Join(root, "dir"), filepath.Join(root, "dir", "file.txt")}},
	} {
		response := deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", input)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid input=%+v status=%d body=%s", input, response.Code, response.Body)
		}
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	response := deleteRequest(t, router, http.MethodDelete, "/api/nodes/local/files", types.FileDeleteInput{Paths: []string{filepath.Join(root, "dir")}})
	if response.Code != http.StatusForbidden {
		t.Fatalf("read-only status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(filepath.Join(root, "dir", "file.txt")); err != nil {
		t.Fatal("rejected delete removed file", err)
	}
}

func TestFileDeleteRejectsDirectoryContainingReadOnlyRule(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	directory := filepath.Join(root, "directory")
	locked := filepath.Join(directory, "locked")
	writeTestFile(t, filepath.Join(locked, "keep.txt"), "keep")
	writeTestFile(t, filepath.Join(directory, "ordinary.txt"), "ordinary")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: locked, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		route := "/api/nodes/local/files"
		if method == http.MethodPost {
			route += "/delete/preflight"
		}
		response := deleteRequest(t, router, method, route, types.FileDeleteInput{Paths: []string{directory}})
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s status=%d body=%s", method, response.Code, response.Body)
		}
	}
	for _, path := range []string{filepath.Join(locked, "keep.txt"), filepath.Join(directory, "ordinary.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("rejected recursive delete removed %s: %v", path, err)
		}
	}
}

func TestExecuteFileDeleteStopsAndReportsRemaining(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "first"), "first")
	writeTestFile(t, filepath.Join(root, "third"), "third")
	targets := []fileDeleteTarget{
		{path: "/first", name: "first", parent: fileAccess{RealPath: root}},
		{path: "/second", name: "second", parent: fileAccess{RealPath: filepath.Join(root, "missing")}},
		{path: "/third", name: "third", parent: fileAccess{RealPath: root}},
	}
	result := executeFileDelete(context.Background(), targets, types.FileDeletePreview{
		AffectedWebsites: []types.FileReference{}, AffectedCertificates: []types.FileReference{},
	})
	if strings.Join(result.Deleted, ",") != "/first" || result.FailedPath != "/second" || strings.Join(result.Remaining, ",") != "/second,/third" {
		t.Fatalf("partial result=%+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "third")); err != nil {
		t.Fatal("execution continued after failure", err)
	}
}

func TestFileDeleteSystemPathSensitivity(t *testing.T) {
	for _, path := range []string{"/etc/nginx/nginx.conf", "/usr/bin/nginx", "/var/log/app.log", "/boot/vmlinuz"} {
		if len(fileDeleteSystemReasons(path)) != 1 {
			t.Fatalf("path not sensitive: %s", path)
		}
	}
	for _, path := range []string{"/tmp/etc/file", "/home/user/file", "/www/wwwroot/site"} {
		if len(fileDeleteSystemReasons(path)) != 0 {
			t.Fatalf("unexpected sensitive path: %s", path)
		}
	}
	if reasons := fileDeleteSystemReasons("/safe/hosts", "/etc/hosts"); len(reasons) != 1 || reasons[0] != "系统配置目录 /etc" {
		t.Fatalf("resolved system path reasons=%v", reasons)
	}
}

func TestRemoteFileDeleteForwardingAndReferenceEnrichment(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "delete-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "delete-token", types.Node{Name: "delete-agent", Hostname: "delete-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}); err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(root, "selected")
	writeTestFile(t, filepath.Join(selected, "file.txt"), "remote")
	if err := s.store.(*storage.Store).CreateWebsite(t.Context(), types.Website{ID: "remote-delete-site", NodeID: node, Domain: "remote-delete.test", Target: selected}); err != nil {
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
	base := "/api/nodes/" + node + "/files"
	input := types.FileDeleteInput{Paths: []string{selected}}
	response := deleteRequest(t, router, http.MethodPost, base+"/delete/preflight", input)
	if response.Code != http.StatusOK {
		t.Fatalf("remote preview status=%d body=%s", response.Code, response.Body)
	}
	var preview types.FileDeletePreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.RequiresConfirmation || len(preview.AffectedWebsites) != 1 || preview.AffectedWebsites[0].Name != "remote-delete.test" {
		t.Fatalf("remote preview=%+v", preview)
	}
	response = deleteRequest(t, router, http.MethodDelete, base, input)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("remote unconfirmed status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(selected); err != nil {
		t.Fatal("remote unconfirmed delete removed path", err)
	}
	input.Confirm = "DELETE"
	response = deleteRequest(t, router, http.MethodDelete, base, input)
	if response.Code != http.StatusOK {
		t.Fatalf("remote delete status=%d body=%s", response.Code, response.Body)
	}
	var result types.FileDeleteResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Deleted) != 1 || len(result.AffectedWebsites) != 1 || result.AffectedWebsites[0].Name != "remote-delete.test" {
		t.Fatalf("remote result=%+v", result)
	}
	if _, err := os.Stat(selected); !os.IsNotExist(err) {
		t.Fatal("remote path still exists", err)
	}
}
