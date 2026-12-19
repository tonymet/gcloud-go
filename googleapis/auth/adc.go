package auth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	defaultTokenURI           = "https://oauth2.googleapis.com/token"
	defaultMetadataURL        = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	defaultCloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"
)

// TokenSource returns a valid OAuth2 access token.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type cachedTokenSource struct {
	mu     sync.Mutex
	token  string
	expiry time.Time
	fetch  func(ctx context.Context) (string, time.Time, error)
}

func (c *cachedTokenSource) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Add(30*time.Second).Before(c.expiry) {
		return c.token, nil
	}
	tok, exp, err := c.fetch(ctx)
	if err != nil {
		return "", err
	}
	c.token = tok
	c.expiry = exp
	return tok, nil
}

type transport struct {
	base http.RoundTripper
	ts   TokenSource
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := t.ts.Token(req.Context())
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+tok)
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

// NewClientWithTokenSource returns an *http.Client that attaches Bearer tokens from ts.
func NewClientWithTokenSource(ts TokenSource) *http.Client {
	return &http.Client{
		Transport: &transport{
			base: http.DefaultTransport,
			ts:   ts,
		},
	}
}

// NewHTTPClient detects Application Default Credentials and returns an authorized *http.Client.
func NewHTTPClient(ctx context.Context, scopes ...string) (*http.Client, error) {
	ts, err := DetectDefault(ctx, scopes...)
	if err != nil {
		return nil, err
	}
	return NewClientWithTokenSource(ts), nil
}

// DetectDefault locates Application Default Credentials in standard order:
// 1. GOOGLE_APPLICATION_CREDENTIALS
// 2. ~/.config/gcloud/application_default_credentials.json
// 3. GCE / Cloud Run Metadata Server
func DetectDefault(ctx context.Context, scopes ...string) (TokenSource, error) {
	if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
		return tokenSourceFromFile(p, scopes)
	}
	if home, err := os.UserHomeDir(); err == nil {
		wellKnown := filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
		if _, err := os.Stat(wellKnown); err == nil {
			return tokenSourceFromFile(wellKnown, scopes)
		}
	}
	return newMetadataTokenSource(defaultMetadataURL, http.DefaultClient), nil
}

type adcFile struct {
	Type                           string   `json:"type"`
	ClientEmail                    string   `json:"client_email"`
	PrivateKey                     string   `json:"private_key"`
	PrivateKeyID                   string   `json:"private_key_id"`
	TokenURI                       string   `json:"token_uri"`
	ClientID                       string   `json:"client_id"`
	ClientSecret                   string   `json:"client_secret"`
	RefreshToken                   string   `json:"refresh_token"`
	ServiceAccountImpersonationURL string   `json:"service_account_impersonation_url"`
	SourceCredentials              *adcFile `json:"source_credentials"`
	Delegates                      []string `json:"delegates"`
}

func tokenSourceFromFile(path string, scopes []string) (TokenSource, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read credentials %s: %w", path, err)
	}
	var cfg adcFile
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse credentials %s: %w", path, err)
	}
	return tokenSourceFromConfig(cfg, scopes, http.DefaultClient)
}

func tokenSourceFromConfig(cfg adcFile, scopes []string, client *http.Client) (TokenSource, error) {
	switch cfg.Type {
	case "service_account":
		return newServiceAccountTokenSource(cfg, scopes, client)
	case "authorized_user":
		return newAuthorizedUserTokenSource(cfg, client), nil
	case "impersonated_service_account":
		return newImpersonatedServiceAccountTokenSource(cfg, scopes, client)
	default:
		return nil, fmt.Errorf("unsupported credential type %q", cfg.Type)
	}
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

func newServiceAccountTokenSource(cfg adcFile, scopes []string, client *http.Client) (TokenSource, error) {
	block, _ := pem.Decode([]byte(cfg.PrivateKey))
	if block == nil {
		return nil, fmt.Errorf("invalid PEM private key")
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	rsaKey, ok := keyAny.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("private key is not RSA")
	}
	tokenURI := cfg.TokenURI
	if tokenURI == "" {
		tokenURI = defaultTokenURI
	}
	scopeStr := strings.Join(scopes, " ")

	return &cachedTokenSource{
		fetch: func(ctx context.Context) (string, time.Time, error) {
			now := time.Now()
			header, _ := json.Marshal(map[string]string{
				"alg": "RS256",
				"typ": "JWT",
				"kid": cfg.PrivateKeyID,
			})
			claims, _ := json.Marshal(map[string]any{
				"iss":   cfg.ClientEmail,
				"scope": scopeStr,
				"aud":   tokenURI,
				"iat":   now.Unix(),
				"exp":   now.Add(time.Hour).Unix(),
			})
			unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
			sum := sha256.Sum256([]byte(unsigned))
			sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:])
			if err != nil {
				return "", time.Time{}, fmt.Errorf("sign JWT: %w", err)
			}
			assertion := unsigned + "." + base64.RawURLEncoding.EncodeToString(sig)

			form := url.Values{
				"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
				"assertion":  {assertion},
			}
			return exchangeToken(ctx, client, tokenURI, form)
		},
	}, nil
}

func newAuthorizedUserTokenSource(cfg adcFile, client *http.Client) TokenSource {
	tokenURI := cfg.TokenURI
	if tokenURI == "" {
		tokenURI = defaultTokenURI
	}
	return &cachedTokenSource{
		fetch: func(ctx context.Context) (string, time.Time, error) {
			form := url.Values{
				"client_id":     {cfg.ClientID},
				"client_secret": {cfg.ClientSecret},
				"refresh_token": {cfg.RefreshToken},
				"grant_type":    {"refresh_token"},
			}
			return exchangeToken(ctx, client, tokenURI, form)
		},
	}
}

func newMetadataTokenSource(metadataURL string, client *http.Client) TokenSource {
	return &cachedTokenSource{
		fetch: func(ctx context.Context) (string, time.Time, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
			if err != nil {
				return "", time.Time{}, err
			}
			req.Header.Set("Metadata-Flavor", "Google")
			res, err := client.Do(req)
			if err != nil {
				return "", time.Time{}, fmt.Errorf("metadata server request: %w", err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				return "", time.Time{}, err
			}
			if res.StatusCode < 200 || res.StatusCode > 299 {
				return "", time.Time{}, fmt.Errorf("metadata server %d: %s", res.StatusCode, string(body))
			}
			var tr tokenResponse
			if err := json.Unmarshal(body, &tr); err != nil {
				return "", time.Time{}, err
			}
			return tr.AccessToken, time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second), nil
		},
	}
}

func exchangeToken(ctx context.Context, client *http.Client, tokenURI string, form url.Values) (string, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", time.Time{}, err
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return "", time.Time{}, fmt.Errorf("decode token response (%d): %w", res.StatusCode, err)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 || tr.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("oauth2 token error (%d): %s %s", res.StatusCode, tr.Error, tr.ErrorDesc)
	}
	return tr.AccessToken, time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second), nil
}

func newImpersonatedServiceAccountTokenSource(cfg adcFile, scopes []string, client *http.Client) (TokenSource, error) {
	if cfg.ServiceAccountImpersonationURL == "" {
		return nil, fmt.Errorf("impersonated_service_account missing service_account_impersonation_url")
	}
	if cfg.SourceCredentials == nil {
		return nil, fmt.Errorf("impersonated_service_account missing source_credentials")
	}
	sourceTS, err := tokenSourceFromConfig(*cfg.SourceCredentials, []string{defaultCloudPlatformScope}, client)
	if err != nil {
		return nil, fmt.Errorf("impersonated_service_account source credentials: %w", err)
	}
	reqScopes := scopes
	if len(reqScopes) == 0 {
		reqScopes = []string{defaultCloudPlatformScope}
	}

	return &cachedTokenSource{
		fetch: func(ctx context.Context) (string, time.Time, error) {
			sourceTok, err := sourceTS.Token(ctx)
			if err != nil {
				return "", time.Time{}, fmt.Errorf("impersonated_service_account source token: %w", err)
			}
			payload, err := json.Marshal(struct {
				Scope     []string `json:"scope"`
				Delegates []string `json:"delegates,omitempty"`
			}{
				Scope:     reqScopes,
				Delegates: cfg.Delegates,
			})
			if err != nil {
				return "", time.Time{}, err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ServiceAccountImpersonationURL, bytes.NewReader(payload))
			if err != nil {
				return "", time.Time{}, err
			}
			req.Header.Set("Authorization", "Bearer "+sourceTok)
			req.Header.Set("Content-Type", "application/json")

			res, err := client.Do(req)
			if err != nil {
				return "", time.Time{}, err
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				return "", time.Time{}, err
			}
			if res.StatusCode < 200 || res.StatusCode > 299 {
				return "", time.Time{}, fmt.Errorf("iamcredentials error (%d): %s", res.StatusCode, string(body))
			}
			var resp struct {
				AccessToken string `json:"accessToken"`
				ExpireTime  string `json:"expireTime"`
			}
			if err := json.Unmarshal(body, &resp); err != nil {
				return "", time.Time{}, fmt.Errorf("decode iamcredentials response: %w", err)
			}
			if resp.AccessToken == "" {
				return "", time.Time{}, fmt.Errorf("iamcredentials response missing accessToken")
			}
			expiry := time.Now().Add(time.Hour)
			if resp.ExpireTime != "" {
				parsed, err := time.Parse(time.RFC3339Nano, resp.ExpireTime)
				if err != nil {
					return "", time.Time{}, fmt.Errorf("parse iamcredentials expireTime %q: %w", resp.ExpireTime, err)
				}
				expiry = parsed
			}
			return resp.AccessToken, expiry, nil
		},
	}, nil
}
