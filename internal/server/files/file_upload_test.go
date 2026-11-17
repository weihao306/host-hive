package files

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func uploadInput(t *testing.T, router http.Handler, input FileUploadInput, want int) FileUploadResult {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	r := fileConsoleRequest(t, router, "POST", "/api/nodes/local/files/uploads", data)
	if r.Code != want {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	var result FileUploadResult
	if want == 201 {
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func uploadRequest(t *testing.T, router http.Handler, method, id, suffix, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := fileConsoleRequest(t, router, method, "/api/nodes/local/files/uploads/"+id+suffix, []byte(body))
	if r.Code != want {
		t.Fatalf("%s %s: %d %s", method, suffix, r.Code, r.Body)
	}
	return r
}

func cleanupUploads(t *testing.T, s *Handler) {
	t.Helper()
	t.Cleanup(func() {
		s.uploadMu.Lock()
		defer s.uploadMu.Unlock()
		for id := range s.uploads {
			s.removeUpload(id)
		}
	})
}

func TestFileUploadChunkResumeAndMetadata(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	content := strings.Repeat("a", uploadChunkSize) + "\x00binary\xff"
	modified := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "folder/archive.bin", Size: int64(len(content)), Policy: "keep_both", ModifiedMS: modified.UnixMilli(), Mode: "0640"}, 201)
	if created.ChunkSize != uploadChunkSize {
		t.Fatal(created)
	}
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 409)
	uploadRequest(t, router, "PUT", created.ID, "?offset=0", content[:uploadChunkSize], 200)
	uploadRequest(t, router, "PUT", created.ID, "?offset=0", "duplicate", 409)
	progress := uploadRequest(t, router, "GET", created.ID, "", "", 200)
	var resumed FileUploadResult
	json.Unmarshal(progress.Body.Bytes(), &resumed)
	if resumed.Offset != uploadChunkSize {
		t.Fatal(resumed)
	}
	if _, err := os.Stat(filepath.Join(root, "folder/archive.bin")); !os.IsNotExist(err) {
		t.Fatal("partial file published", err)
	}
	uploadRequest(t, router, "PUT", created.ID, fmt.Sprintf("?offset=%d", uploadChunkSize), content[uploadChunkSize:], 200)
	finished := uploadRequest(t, router, "POST", created.ID, "/complete", "", 200)
	repeated := uploadRequest(t, router, "POST", created.ID, "/complete", "", 200)
	if repeated.Body.String() != finished.Body.String() {
		t.Fatal("completion retry changed result")
	}
	var result FileUploadResult
	json.Unmarshal(finished.Body.Bytes(), &result)
	digest := sha256.Sum256([]byte(content))
	if result.SHA256 != hex.EncodeToString(digest[:]) || result.Status != "completed" {
		t.Fatal(result)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil || string(data) != content {
		t.Fatal("content mismatch", err)
	}
	info, err := os.Stat(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 || !info.ModTime().Equal(modified) {
		t.Fatal(info.Mode(), info.ModTime(), modified)
	}
	entries, _ := os.ReadDir(filepath.Dir(result.Path))
	if len(entries) != 1 {
		t.Fatal("temporary files remain", entries)
	}
	// A late cancellation can only discard the receipt, never the published file.
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
	data, err = os.ReadFile(result.Path)
	if err != nil || string(data) != content {
		t.Fatal("late cancellation removed published file", err)
	}
}

func TestFileUploadConflictPolicies(t *testing.T) {
	for _, policy := range []string{"keep_both", "overwrite", "skip"} {
		t.Run(policy, func(t *testing.T) {
			s, router, root := newFileTestRouter(t)
			cleanupUploads(t, s)
			path := filepath.Join(root, "test.txt")
			writeTestFile(t, path, "old")
			if policy == "keep_both" {
				writeTestFile(t, filepath.Join(root, "test-1.txt"), "existing")
			}
			created := uploadInput(t, router, FileUploadInput{Path: root, Name: "test.txt", Size: 3, Policy: policy}, 201)
			uploadRequest(t, router, "PUT", created.ID, "?offset=0", "new", 200)
			response := uploadRequest(t, router, "POST", created.ID, "/complete", "", 200)
			var result FileUploadResult
			json.Unmarshal(response.Body.Bytes(), &result)
			wantPath, wantContent := path, "new"
			if policy == "keep_both" {
				wantPath = filepath.Join(root, "test-2.txt")
			}
			if policy == "skip" {
				wantContent = "old"
				if result.Status != "skipped" {
					t.Fatal(result)
				}
			}
			data, err := os.ReadFile(wantPath)
			if err != nil || string(data) != wantContent || result.Path != wantPath {
				t.Fatal(result, string(data), err)
			}
		})
	}
}

func TestFileUploadValidationAndCleanup(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	for _, name := range []string{"../escape", "/absolute", "a/../escape", "a//b", "a\\b", "nul\x00", "."} {
		uploadInput(t, router, FileUploadInput{Path: root, Name: name, Policy: "keep_both"}, 400)
	}
	uploadInput(t, router, FileUploadInput{Path: root, Name: "large", Size: uploadMaxSize + 1, Policy: "skip"}, 413)
	uploadInput(t, router, FileUploadInput{Path: filepath.Join(root, "missing"), Name: "a", Policy: "skip"}, 404)
	uploadInput(t, router, FileUploadInput{Path: filepath.Dir(root), Name: "a", Policy: "skip"}, 403)
	uploadInput(t, router, FileUploadInput{Path: root, Name: "a", Policy: "bad"}, 400)
	uploadInput(t, router, FileUploadInput{Path: root, Name: "a", Policy: "skip", Mode: "4777"}, 400)
	uploadInput(t, router, FileUploadInput{Path: root, Name: "a", Policy: "skip", Size: -1}, 400)
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "a", Size: 1, Policy: "skip"}, 201)
	uploadRequest(t, router, "PUT", created.ID, "?offset=0", "too long", 400)
	uploadRequest(t, router, "PUT", created.ID, "?offset=0", strings.Repeat("x", uploadChunkSize+1), 413)
	progress := uploadRequest(t, router, "GET", created.ID, "", "", 200)
	var result FileUploadResult
	json.Unmarshal(progress.Body.Bytes(), &result)
	if result.Offset != 0 {
		t.Fatal(result)
	}
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
	uploadRequest(t, router, "GET", created.ID, "", "", 404)
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
	// Empty files complete without a chunk request.
	created = uploadInput(t, router, FileUploadInput{Path: root, Name: "empty", Policy: "skip"}, 201)
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 200)
}

func TestFileUploadSecurityAndSettingsChanges(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	uploadInput(t, router, FileUploadInput{Path: root, Name: "link/escape", Policy: "keep_both"}, 400)
	path := filepath.Join(root, "readonly")
	writeTestFile(t, path, "old")
	os.Chmod(path, 0444)
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "readonly", Policy: "overwrite"}, 201)
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 403)
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "destination")); err != nil {
		t.Fatal(err)
	}
	created = uploadInput(t, router, FileUploadInput{Path: root, Name: "destination", Policy: "overwrite"}, 201)
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 403)
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
	created = uploadInput(t, router, FileUploadInput{Path: root, Name: "safe", Size: 1, Policy: "keep_both"}, 201)
	getRequest := httptest.NewRequest("GET", "/api/nodes/local/files/uploads/"+created.ID, nil)
	getRequest.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	getResponse := httptest.NewRecorder()
	router.ServeHTTP(getResponse, getRequest)
	if getResponse.Code != 200 {
		t.Fatal("GET progress without Origin", getResponse.Code, getResponse.Body)
	}
	request := httptest.NewRequest("PUT", "/api/nodes/local/files/uploads/"+created.ID+"?offset=0", strings.NewReader("x"))
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatal(response.Code)
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: localNodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root, ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	uploadRequest(t, router, "PUT", created.ID, "?offset=0", "x", 403)
	// Cancelling still works after settings revoke write access.
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
	uploadInput(t, router, FileUploadInput{Path: root, Name: "safe", Policy: "skip"}, 403)
}

func TestFileUploadGeneratedNameReadOnly(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	writeTestFile(t, filepath.Join(root, "same.txt"), "old")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: localNodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}, {Path: filepath.Join(root, "same-1.txt"), ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "same.txt", Policy: "keep_both"}, 201)
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 403)
}

func TestFileUploadMovedDirectory(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	dir := filepath.Join(root, "dir")
	os.Mkdir(dir, 0700)
	created := uploadInput(t, router, FileUploadInput{Path: dir, Name: "test", Policy: "skip"}, 201)
	if err := os.Rename(dir, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(dir, 0700)
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 409)
	uploadRequest(t, router, "DELETE", created.ID, "", "", 204)
}

func TestFileUploadDirectoryAndNodeErrors(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	body, _ := json.Marshal(FileDirectoryInput{Path: filepath.Join(root, "new")})
	for _, want := range []int{201, 409} {
		response := fileConsoleRequest(t, router, "POST", "/api/nodes/local/files/directories", body)
		if response.Code != want {
			t.Fatal(response.Code, response.Body)
		}
	}
	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{ID: "agent-upload", ConnectionType: "agent", Name: "remote"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		status int
	}{{"missing", 404}, {"agent-upload", 503}} {
		body, _ := json.Marshal(FileUploadInput{Path: root, Name: "a", Policy: "skip"})
		r := fileConsoleRequest(t, router, "POST", "/api/nodes/"+tc.id+"/files/uploads", body)
		if r.Code != tc.status {
			t.Fatal(r.Code, r.Body)
		}
	}
	request := httptest.NewRequest("POST", "/api/nodes/local/files/uploads", strings.NewReader(`{}`))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 401 {
		t.Fatal(response.Code)
	}
}

func TestFileUploadExpirationAndLimit(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	first := uploadInput(t, router, FileUploadInput{Path: root, Name: "a", Policy: "keep_both"}, 201)
	// A stale timeout callback must not remove a recently refreshed upload.
	s.expireUpload(first.ID)
	uploadRequest(t, router, "GET", first.ID, "", "", 200)
	s.uploadMu.Lock()
	s.uploads[first.ID].expiresAt = time.Now().Add(-time.Second)
	s.uploadMu.Unlock()
	s.expireUpload(first.ID)
	uploadRequest(t, router, "GET", first.ID, "", "", 404)
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("expired temp remains", entries, err)
	}
	for i := 0; i < 50; i++ {
		uploadInput(t, router, FileUploadInput{Path: root, Name: fmt.Sprintf("file-%d", i), Policy: "keep_both"}, 201)
	}
	uploadInput(t, router, FileUploadInput{Path: root, Name: "excess", Policy: "keep_both"}, 429)
}

func TestFileUploadConcurrentChunkRetries(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "concurrent.bin", Size: 4, Policy: "keep_both"}, 201)
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response := fileConsoleRequest(t, router, "PUT", "/api/nodes/local/files/uploads/"+created.ID+"?offset=0", []byte("data"))
			codes <- response.Code
		}()
	}
	wg.Wait()
	close(codes)
	ok, conflict := 0, 0
	for code := range codes {
		if code == 200 {
			ok++
		}
		if code == 409 {
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", ok, conflict)
	}
	uploadRequest(t, router, "POST", created.ID, "/complete", "", 200)
	data, err := os.ReadFile(filepath.Join(root, "concurrent.bin"))
	if err != nil || string(data) != "data" {
		t.Fatal(string(data), err)
	}
}

func TestFileUploadResolvedReadOnlyDirectory(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(private, alias); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: localNodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}, {Path: private, ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	uploadInput(t, router, FileUploadInput{Path: alias, Name: "hidden.txt", Policy: "keep_both"}, 403)
	body, _ := json.Marshal(FileDirectoryInput{Path: filepath.Join(alias, "new")})
	response := fileConsoleRequest(t, router, "POST", "/api/nodes/local/files/directories", body)
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body)
	}
	entries, _ := os.ReadDir(private)
	if len(entries) != 0 {
		t.Fatal("read-only directory changed", entries)
	}
}

func TestFileUploadReadOnlyChildAndMissingParent(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{NodeID: localNodeID, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}, {Path: private, ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	uploadInput(t, router, FileUploadInput{Path: root, Name: "private/nested/file", Policy: "keep_both"}, 403)
	if _, err := os.Stat(filepath.Join(private, "nested")); !os.IsNotExist(err) {
		t.Fatal("read-only child created", err)
	}
	for _, tc := range []struct {
		path string
		want int
	}{
		{filepath.Join(root, "missing", "child"), 404},
		{filepath.Join(private, "child"), 403},
		{filepath.Join(filepath.Dir(root), "outside"), 403},
		{"relative", 400},
	} {
		body, _ := json.Marshal(FileDirectoryInput{Path: tc.path})
		response := fileConsoleRequest(t, router, "POST", "/api/nodes/local/files/directories", body)
		if response.Code != tc.want {
			t.Fatalf("mkdir %s: %d %s", tc.path, response.Code, response.Body)
		}
	}
}

func TestFileUploadCreateRequiresOrigin(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	for _, path := range []string{"/api/nodes/local/files/uploads", "/api/nodes/local/files/directories"} {
		for _, origin := range []string{"", "https://other.example"} {
			request := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
			request.Header.Set("Origin", origin)
			request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != 403 {
				t.Fatalf("%s origin=%q: %d %s", path, origin, response.Code, response.Body)
			}
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("rejected request changed directory", entries, err)
	}
}

type uploadBlockingReader struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *uploadBlockingReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	return 0, io.EOF
}

func TestFileUploadCancelDuringChunkRead(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	cleanupUploads(t, s)
	created := uploadInput(t, router, FileUploadInput{Path: root, Name: "slow", Size: 1, Policy: "keep_both"}, 201)
	body := &uploadBlockingReader{started: make(chan struct{}), release: make(chan struct{})}
	defer close(body.release)
	request := httptest.NewRequest("PUT", "/api/nodes/local/files/uploads/"+created.ID+"?offset=0", body)
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	done := make(chan int, 1)
	go func() { response := httptest.NewRecorder(); router.ServeHTTP(response, request); done <- response.Code }()
	<-body.started
	// Cancellation must not wait for a slow browser to finish streaming the body.
	cancelled := make(chan int, 1)
	go func() {
		response := fileConsoleRequest(t, router, "DELETE", "/api/nodes/local/files/uploads/"+created.ID, nil)
		cancelled <- response.Code
	}()
	select {
	case code := <-cancelled:
		if code != 204 {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel blocked by chunk body")
	}
	body.release <- struct{}{}
	select {
	case code := <-done:
		if code != 404 {
			t.Fatal(code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("chunk request did not finish")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatal("cancelled temp remains", entries, err)
	}
}
