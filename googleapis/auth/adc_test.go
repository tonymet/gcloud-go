package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestImpersonatedServiceAccountTokenSource(t *testing.T) {
	var tokenCalls, impersonateCalls int
	expireTime := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Second)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls++
			if r.Method != http.MethodPost {
				t.Fatalf("expected POST /token, got %s", r.Method)
			}
			_ = r.ParseForm()
			if got := r.Form.Get("grant_type"); got != "refresh_token" {
				t.Fatalf("expected grant_type=refresh_token, got %q", got)
			}
			if got := r.Form.Get("refresh_token"); got != "src-refresh" {
				t.Fatalf("expected refresh_token=src-refresh, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "source-access-token",
				"expires_in":   3600,
			})
		case "/impersonate":
			impersonateCalls++
			if r.Method != http.MethodPost {
				t.Fatalf("expected POST /impersonate, got %s", r.Method)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer source-access-token" {
				t.Fatalf("expected Bearer source-access-token, got %q", got)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			var req struct {
				Scope     []string `json:"scope"`
				Delegates []string `json:"delegates"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Fatal(err)
			}
			if len(req.Scope) != 1 || req.Scope[0] != "https://www.googleapis.com/auth/devstorage.read_only" {
				t.Fatalf("unexpected scopes: %v", req.Scope)
			}
			if len(req.Delegates) != 1 || req.Delegates[0] != "projects/-/serviceAccounts/del@example.iam.gserviceaccount.com" {
				t.Fatalf("unexpected delegates: %v", req.Delegates)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken": "impersonated-access-token",
				"expireTime":  expireTime.Format(time.RFC3339),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := adcFile{
		Type:                           "impersonated_service_account",
		ServiceAccountImpersonationURL: srv.URL + "/impersonate",
		Delegates:                      []string{"projects/-/serviceAccounts/del@example.iam.gserviceaccount.com"},
		SourceCredentials: &adcFile{
			Type:         "authorized_user",
			ClientID:     "cid",
			ClientSecret: "csec",
			RefreshToken: "src-refresh",
			TokenURI:     srv.URL + "/token",
		},
	}

	ts, err := tokenSourceFromConfig(cfg, []string{"https://www.googleapis.com/auth/devstorage.read_only"}, srv.Client())
	if err != nil {
		t.Fatalf("tokenSourceFromConfig failed: %v", err)
	}

	tok, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token failed: %v", err)
	}
	if tok != "impersonated-access-token" {
		t.Fatalf("expected impersonated-access-token, got %q", tok)
	}

	// Second call should hit cache.
	tok2, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("second Token failed: %v", err)
	}
	if tok2 != tok {
		t.Fatalf("expected cached token %q, got %q", tok, tok2)
	}
	if tokenCalls != 1 || impersonateCalls != 1 {
		t.Fatalf("expected 1 token call and 1 impersonate call, got %d and %d", tokenCalls, impersonateCalls)
	}
}

func TestImpersonatedServiceAccountDefaultScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "src-tok",
				"expires_in":   3600,
			})
		case "/impersonate":
			var req struct {
				Scope []string `json:"scope"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.Scope) != 1 || req.Scope[0] != defaultCloudPlatformScope {
				t.Fatalf("expected default scope %q, got %v", defaultCloudPlatformScope, req.Scope)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accessToken": "imp-tok",
				"expireTime":  time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
			})
		}
	}))
	defer srv.Close()

	cfg := adcFile{
		Type:                           "impersonated_service_account",
		ServiceAccountImpersonationURL: srv.URL + "/impersonate",
		SourceCredentials: &adcFile{
			Type:         "authorized_user",
			RefreshToken: "r",
			TokenURI:     srv.URL + "/token",
		},
	}

	ts, err := tokenSourceFromConfig(cfg, nil, srv.Client())
	if err != nil {
		t.Fatalf("tokenSourceFromConfig failed: %v", err)
	}
	tok, err := ts.Token(context.Background())
	if err != nil || tok != "imp-tok" {
		t.Fatalf("unexpected result: tok=%q err=%v", tok, err)
	}
}

func TestImpersonatedServiceAccountErrors(t *testing.T) {
	t.Run("missing url", func(t *testing.T) {
		_, err := tokenSourceFromConfig(adcFile{
			Type:              "impersonated_service_account",
			SourceCredentials: &adcFile{Type: "authorized_user"},
		}, nil, http.DefaultClient)
		if err == nil || !strings.Contains(err.Error(), "service_account_impersonation_url") {
			t.Fatalf("expected missing url error, got %v", err)
		}
	})

	t.Run("missing source_credentials", func(t *testing.T) {
		_, err := tokenSourceFromConfig(adcFile{
			Type:                           "impersonated_service_account",
			ServiceAccountImpersonationURL: "https://example.com/impersonate",
		}, nil, http.DefaultClient)
		if err == nil || !strings.Contains(err.Error(), "source_credentials") {
			t.Fatalf("expected missing source_credentials error, got %v", err)
		}
	})

	t.Run("http error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "src", "expires_in": 3600})
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"permission denied"}}`))
		}))
		defer srv.Close()

		ts, err := tokenSourceFromConfig(adcFile{
			Type:                           "impersonated_service_account",
			ServiceAccountImpersonationURL: srv.URL + "/impersonate",
			SourceCredentials: &adcFile{
				Type:         "authorized_user",
				RefreshToken: "r",
				TokenURI:     srv.URL + "/token",
			},
		}, nil, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ts.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("expected 403 error, got %v", err)
		}
	})
}
