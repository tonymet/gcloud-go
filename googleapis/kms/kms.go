package kms

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"strconv"
)

const (
	Scope          = "https://www.googleapis.com/auth/cloudkms"
	defaultBaseURL = "https://cloudkms.googleapis.com/v1"
)

// Client is a lightweight stdlib Cloud KMS REST API v1 client.
type Client struct {
	httpClient *http.Client
	baseURL    string
}

// NewClient creates a KMS client using the provided authorized *http.Client.
func NewClient(httpClient *http.Client) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    defaultBaseURL,
	}
}

type asymmetricSignRequest struct {
	Digest       digestPayload `json:"digest"`
	DigestCrc32c string        `json:"digestCrc32c"`
}

type digestPayload struct {
	Sha256 string `json:"sha256"`
}

type asymmetricSignResponse struct {
	Name                 string `json:"name"`
	Signature            string `json:"signature"`
	SignatureCrc32c      string `json:"signatureCrc32c"`
	VerifiedDigestCrc32c bool   `json:"verifiedDigestCrc32c"`
}

func crc32c(data []byte) uint32 {
	return crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli))
}

// AsymmetricSignSHA256 signs a raw SHA-256 digest using the specified KMS key version name
// and verifies CRC32C checksums on both the digest and returned signature.
func (c *Client) AsymmetricSignSHA256(ctx context.Context, name string, sha256Digest []byte) ([]byte, error) {
	reqBody := asymmetricSignRequest{
		Digest: digestPayload{
			Sha256: base64.StdEncoding.EncodeToString(sha256Digest),
		},
		DigestCrc32c: strconv.FormatInt(int64(crc32c(sha256Digest)), 10),
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	u := fmt.Sprintf("%s/%s:asymmetricSign", c.baseURL, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to sign digest: %w", err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("kms asymmetricSign %d: %s", res.StatusCode, string(body))
	}

	var resp asymmetricSignResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(resp.Signature)
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}
	sigCRC, err := strconv.ParseInt(resp.SignatureCrc32c, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse signatureCrc32c: %w", err)
	}
	if !resp.VerifiedDigestCrc32c || resp.Name != name || int64(crc32c(sig)) != sigCRC {
		return nil, fmt.Errorf("AsymmetricSign: request corrupted in-transit")
	}
	return sig, nil
}
