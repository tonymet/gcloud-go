package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const (
	ScopeReadOnly  = "https://www.googleapis.com/auth/devstorage.read_only"
	ScopeReadWrite = "https://www.googleapis.com/auth/devstorage.read_write"

	defaultBaseURL   = "https://storage.googleapis.com/storage/v1"
	defaultUploadURL = "https://storage.googleapis.com/upload/storage/v1"
)

// ObjectAttrs holds minimal GCS object metadata.
type ObjectAttrs struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
}

// Client is a lightweight stdlib GCS JSON API v1 client.
type Client struct {
	httpClient *http.Client
	baseURL    string
	uploadURL  string
}

// NewClient creates a GCS client using the provided authorized *http.Client.
func NewClient(httpClient *http.Client) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    defaultBaseURL,
		uploadURL:  defaultUploadURL,
	}
}

type listResponse struct {
	Items         []ObjectAttrs `json:"items"`
	NextPageToken string        `json:"nextPageToken"`
}

// ListObjects lists all objects in bucket matching prefix, handling pagination.
func (c *Client) ListObjects(ctx context.Context, bucket, prefix string) ([]ObjectAttrs, error) {
	var all []ObjectAttrs
	pageToken := ""
	for {
		u := fmt.Sprintf("%s/b/%s/o?fields=items(name,contentType),nextPageToken", c.baseURL, url.PathEscape(bucket))
		if prefix != "" {
			u += "&prefix=" + url.QueryEscape(prefix)
		}
		if pageToken != "" {
			u += "&pageToken=" + url.QueryEscape(pageToken)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		res, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return nil, err
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return nil, fmt.Errorf("gcs list %s/%s: %d %s", bucket, prefix, res.StatusCode, string(body))
		}
		var lr listResponse
		if err := json.Unmarshal(body, &lr); err != nil {
			return nil, err
		}
		all = append(all, lr.Items...)
		if lr.NextPageToken == "" {
			break
		}
		pageToken = lr.NextPageToken
	}
	return all, nil
}

// DownloadObject returns a ReadCloser for the object's contents.
func (c *Client) DownloadObject(ctx context.Context, bucket, object string) (io.ReadCloser, error) {
	u := fmt.Sprintf("%s/b/%s/o/%s?alt=media", c.baseURL, url.PathEscape(bucket), url.PathEscape(object))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return nil, fmt.Errorf("gcs download %s/%s: %d %s", bucket, object, res.StatusCode, string(body))
	}
	return res.Body, nil
}

// UploadObject uploads r to bucket/object using simple media upload.
func (c *Client) UploadObject(ctx context.Context, bucket, object, contentType string, r io.Reader) error {
	u := fmt.Sprintf("%s/b/%s/o?uploadType=media&name=%s", c.uploadURL, url.PathEscape(bucket), url.QueryEscape(object))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, r)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		body, _ := io.ReadAll(res.Body)
		return fmt.Errorf("gcs upload %s/%s: %d %s", bucket, object, res.StatusCode, string(body))
	}
	return nil
}
