package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type rewriteTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (r *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Host, "googleapis.com") {
		clone := req.Clone(req.Context())
		clone.URL.Scheme = r.target.Scheme
		clone.URL.Host = r.target.Host
		return r.base.RoundTrip(clone)
	}
	return r.base.RoundTrip(req)
}

func setupMockGoogleAPIs(t *testing.T, handler http.Handler) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	orig := http.DefaultTransport
	http.DefaultTransport = &rewriteTransport{base: orig, target: target}
	t.Cleanup(func() { http.DefaultTransport = orig })

	credsPath := filepath.Join(t.TempDir(), "adc.json")
	credsJSON := `{"type":"authorized_user","client_id":"cid","client_secret":"csec","refresh_token":"rtok"}`
	if err := os.WriteFile(credsPath, []byte(credsJSON), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", credsPath)
}

func TestE2EDeploy(t *testing.T) {
	var mu sync.Mutex
	uploaded := map[string][]byte{}
	var released bool

	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"e2e-token","expires_in":3600}`))
	})
	mux.HandleFunc("POST /v1beta1/sites/default/versions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"sites/default/versions/v1","status":"CREATED"}`))
	})
	mux.HandleFunc("POST /v1beta1/sites/default/versions/v1:populateFiles", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Files map[string]string `json:"files"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var hashes []string
		for _, h := range body.Files {
			hashes = append(hashes, h)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uploadRequiredHashes": hashes,
			"uploadUrl":            "https://upload-firebasehosting.googleapis.com/upload/sites/default/versions/v1",
		})
	})
	mux.HandleFunc("POST /upload/sites/default/versions/v1/files/", func(w http.ResponseWriter, r *http.Request) {
		hash := strings.TrimPrefix(r.URL.Path, "/upload/sites/default/versions/v1/files/")
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		mu.Lock()
		uploaded[hash] = data
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("PATCH /v1beta1/sites/default/versions/v1", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"sites/default/versions/v1","status":"FINALIZED"}`))
	})
	mux.HandleFunc("POST /v1beta1/sites/default/releases", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		released = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"sites/default/releases/r1"}`))
	})

	setupMockGoogleAPIs(t, mux)

	contentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(contentDir, "index.html"), []byte("<h1>hello e2e</h1>"), 0644); err != nil {
		t.Fatal(err)
	}
	stagingTemp := t.TempDir()

	run(context.Background(), []string{
		"deploy",
		"-source", contentDir,
		"-temp", stagingTemp,
		"-site", "default",
	})

	mu.Lock()
	defer mu.Unlock()
	if len(uploaded) != 1 {
		t.Fatalf("expected 1 uploaded file, got %d", len(uploaded))
	}
	if !released {
		t.Fatal("expected release to be created")
	}
}

func TestE2EStorageUploadAndDownload(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"e2e-token","expires_in":3600}`))
	})
	mux.HandleFunc("POST /upload/storage/v1/b/test-bucket/o", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		mu.Lock()
		objects[name] = data
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"` + name + `"}`))
	})
	mux.HandleFunc("GET /storage/v1/b/test-bucket/o", func(w http.ResponseWriter, r *http.Request) {
		prefix := r.URL.Query().Get("prefix")
		mu.Lock()
		var items []map[string]string
		for name := range objects {
			if strings.HasPrefix(name, prefix) {
				items = append(items, map[string]string{
					"name":        name,
					"contentType": "text/plain",
				})
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	mux.HandleFunc("GET /storage/v1/b/test-bucket/o/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/storage/v1/b/test-bucket/o/")
		mu.Lock()
		data, ok := objects[name]
		mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	})

	setupMockGoogleAPIs(t, mux)

	srcDir := t.TempDir()
	wantContent := "hello from gcs e2e"
	if err := os.WriteFile(filepath.Join(srcDir, "hello.txt"), []byte(wantContent), 0644); err != nil {
		t.Fatal(err)
	}

	run(context.Background(), []string{
		"storage-upload",
		"-bucket", "test-bucket",
		"-prefix", "site",
		"-target", srcDir,
	})

	dstDir := t.TempDir()
	run(context.Background(), []string{
		"storage",
		"-bucket", "test-bucket",
		"-prefix", "site",
		"-target", dstDir,
		"-filter", "all",
	})

	got, err := os.ReadFile(filepath.Join(dstDir, "site", "hello.txt"))
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if string(got) != wantContent {
		t.Fatalf("downloaded content = %q, want %q", string(got), wantContent)
	}
}
