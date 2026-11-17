package files

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func fileMutationBody(t *testing.T, input any) []byte {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCreateFileMutationCreatesDirectoryFileAndSymlink(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	owner := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())

	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "dir", Path: root, Name: "assets", Mode: "0700", Owner: owner,
	}))
	if response.Code != http.StatusCreated {
		t.Fatalf("directory status=%d body=%s", response.Code, response.Body)
	}
	var created types.FileMutation
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Entry.Path != filepath.Join(root, "assets") || created.Entry.Type != "dir" {
		t.Fatalf("created directory=%+v", created.Entry)
	}
	info, err := os.Stat(filepath.Join(root, "assets"))
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory on disk=%v mode=%v", info, info.Mode().Perm())
	}

	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "file", Path: filepath.Join(root, "assets"), Name: "app.conf", Mode: "0640", Owner: owner,
	}))
	if response.Code != http.StatusCreated {
		t.Fatalf("file status=%d body=%s", response.Code, response.Body)
	}
	info, err = os.Stat(filepath.Join(root, "assets", "app.conf"))
	if err != nil || info.Size() != 0 || info.Mode().Perm() != 0o640 {
		t.Fatalf("file on disk=%v mode=%v", info, info.Mode().Perm())
	}

	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "symlink", Path: root, Name: "current", Target: "assets", Relative: true,
	}))
	if response.Code != http.StatusCreated {
		t.Fatalf("symlink status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Entry.Type != "symlink" || created.Entry.Symlink != "assets" {
		t.Fatalf("created symlink=%+v", created.Entry)
	}
	target, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || target != "assets" {
		t.Fatalf("readlink=%q err=%v", target, err)
	}
}

func TestCreateFileMutationNestedAndConflicts(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "dir", Path: root, Name: "a/b/c", Parents: true,
	}))
	if response.Code != http.StatusCreated {
		t.Fatalf("nested directory status=%d body=%s", response.Code, response.Body)
	}
	if info, err := os.Stat(filepath.Join(root, "a", "b", "c")); err != nil || !info.IsDir() {
		t.Fatal("nested directories missing", err)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "file", Path: root, Name: "a",
	}))
	if response.Code != http.StatusConflict {
		t.Fatalf("conflict status=%d want 409 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "file", Path: root, Name: "bad/name",
	}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("slash status=%d want 400 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "file", Path: root, Name: strings.Repeat("a", 256),
	}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("long name status=%d want 400 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", []byte(`{"type":"file","path":"/tmp","name":"bad\u0000name"}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("nul status=%d want 400 body=%s", response.Code, response.Body)
	}
}

func TestCreateFileMutationSymlinkPolicy(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	outside := t.TempDir()
	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "symlink", Path: root, Name: "escape", Target: outside,
	}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("outside target status=%d want 403 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "symlink", Path: root, Name: "missing", Target: filepath.Join(root, "missing-target"),
	}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("dangling target status=%d want 400 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{
		Type: "symlink", Path: root, Name: "missing", Target: filepath.Join(root, "missing-target"), AllowDangling: true,
	}))
	if response.Code != http.StatusCreated {
		t.Fatalf("allowed dangling status=%d body=%s", response.Code, response.Body)
	}
	if target, err := os.Readlink(filepath.Join(root, "missing")); err != nil || target != filepath.Join(root, "missing-target") {
		t.Fatalf("dangling link=%q err=%v", target, err)
	}
}

func TestRenameFileMutationReportsReferencesAndRejectsConflict(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	oldPath := filepath.Join(root, "old")
	if err := os.Mkdir(oldPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateWebsite(t.Context(), types.Website{
		ID: "site-1", NodeID: localNodeID, Domain: "site.test", Target: filepath.Join(oldPath, "app"), LogPath: filepath.Join(oldPath, "site.log"),
		CustomConfig: "proxy_pass http://" + oldPath + "/app;",
		SSL:          types.WebsiteSSL{CertPath: filepath.Join(oldPath, "fullchain.cer"), KeyPath: filepath.Join(oldPath, "site.key")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSSLCertificate(t.Context(), types.SSLCertificate{
		ID: "cert-1", NodeID: localNodeID, Domain: "site.test", Status: "active", Webroot: oldPath, CertDir: filepath.Join(oldPath, "certs"),
		Files: []types.SSLCertFile{{Name: "fullchain.cer", Path: filepath.Join(oldPath, "certs", "fullchain.cer")}},
	}); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files", fileMutationBody(t, types.FileRenameInput{Path: oldPath, Name: "new"}))
	if response.Code != http.StatusOK {
		t.Fatalf("rename status=%d body=%s", response.Code, response.Body)
	}
	var mutation types.FileMutation
	if err := json.Unmarshal(response.Body.Bytes(), &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.Entry.Path != filepath.Join(root, "new") {
		t.Fatalf("renamed entry=%+v", mutation.Entry)
	}
	if len(mutation.AffectedWebsites) != 3 || len(mutation.AffectedCertificates) != 3 {
		t.Fatalf("references websites=%+v certificates=%+v", mutation.AffectedWebsites, mutation.AffectedCertificates)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("old path still exists", err)
	}
	if _, err := os.Stat(filepath.Join(root, "new")); err != nil {
		t.Fatal("new path missing", err)
	}

	writeTestFile(t, filepath.Join(root, "source.txt"), "x")
	writeTestFile(t, filepath.Join(root, "destination.txt"), "y")
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files", fileMutationBody(t, types.FileRenameInput{Path: filepath.Join(root, "source.txt"), Name: "destination.txt"}))
	if response.Code != http.StatusConflict {
		t.Fatalf("rename conflict status=%d want 409 body=%s", response.Code, response.Body)
	}
}

func TestFileMutationRejectsReadOnlyPaths(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	readOnly := t.TempDir()
	writeTestFile(t, filepath.Join(readOnly, "source.txt"), "x")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: readOnly, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/files", fileMutationBody(t, types.FileCreateInput{Type: "file", Path: readOnly, Name: "new.txt"}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("read-only create status=%d want 403 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files", fileMutationBody(t, types.FileRenameInput{Path: filepath.Join(readOnly, "source.txt"), Name: "renamed.txt"}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("read-only rename status=%d want 403 body=%s", response.Code, response.Body)
	}
}

func TestRemoteFileMutationForwardingAndReferenceEnrichment(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "mutation-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "mutation-token", types.Node{Name: "mutation-agent", Hostname: "mutation-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(root, "old.txt")
	if err := s.store.(*storage.Store).CreateWebsite(t.Context(), types.Website{ID: "remote-site", NodeID: node, Domain: "remote.test", Target: oldPath}); err != nil {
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

	response := fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileCreateInput{Type: "file", Path: root, Name: "old.txt"}))
	if response.Code != http.StatusCreated {
		t.Fatalf("remote create status=%d body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileRenameInput{Path: oldPath, Name: "new.txt"}))
	if response.Code != http.StatusOK {
		t.Fatalf("remote rename status=%d body=%s", response.Code, response.Body)
	}
	var mutation types.FileMutation
	if err := json.Unmarshal(response.Body.Bytes(), &mutation); err != nil {
		t.Fatal(err)
	}
	if len(mutation.AffectedWebsites) != 1 || mutation.AffectedWebsites[0].Name != "remote.test" {
		t.Fatalf("remote references=%+v", mutation.AffectedWebsites)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Fatal("remote rename did not reach destination", err)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileCreateInput{Type: "symlink", Path: root, Name: "current.txt", Target: "new.txt", Relative: true}))
	if response.Code != http.StatusCreated {
		t.Fatalf("remote symlink status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &mutation); err != nil {
		t.Fatal(err)
	}
	if mutation.Entry.Symlink != "new.txt" {
		t.Fatalf("remote symlink metadata=%+v", mutation.Entry)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileCreateInput{Type: "file", Path: root, Name: "new.txt"}))
	if response.Code != http.StatusConflict {
		t.Fatalf("remote conflict status=%d want 409 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileCreateInput{Type: "file", Path: root, Name: "bad/name"}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("remote validation status=%d want 400 body=%s", response.Code, response.Body)
	}
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root, ReadOnly: true}}}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileCreateInput{Type: "file", Path: root, Name: "readonly.txt"}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("remote read-only create status=%d want 403 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/"+node+"/files", fileMutationBody(t, types.FileRenameInput{Path: filepath.Join(root, "new.txt"), Name: "readonly.txt"}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("remote read-only rename status=%d want 403 body=%s", response.Code, response.Body)
	}
}
