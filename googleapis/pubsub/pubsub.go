package pubsub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

const (
	Scope          = "https://www.googleapis.com/auth/pubsub"
	defaultBaseURL = "https://pubsub.googleapis.com/v1"
)

// Client is a lightweight stdlib Cloud Pub/Sub REST API v1 client.
type Client struct {
	httpClient *http.Client
	baseURL    string
}

// NewClient creates a Pub/Sub client using the provided authorized *http.Client.
func NewClient(httpClient *http.Client) *Client {
	return &Client{
		httpClient: httpClient,
		baseURL:    defaultBaseURL,
	}
}

type publishRequest struct {
	Messages []pubsubMessage `json:"messages"`
}

type pubsubMessage struct {
	Data string `json:"data"`
}

type publishResponse struct {
	MessageIDs []string `json:"messageIds"`
}

// Publish publishes a single message payload to projects/{project}/topics/{topic}
// and returns the server-assigned message ID.
func (c *Client) Publish(ctx context.Context, project, topic string, data []byte) (string, error) {
	reqBody := publishRequest{
		Messages: []pubsubMessage{
			{Data: base64.StdEncoding.EncodeToString(data)},
		},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	u := fmt.Sprintf("%s/projects/%s/topics/%s:publish", c.baseURL, project, topic)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return "", fmt.Errorf("pubsub publish %d: %s", res.StatusCode, string(body))
	}

	var resp publishResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", err
	}
	if len(resp.MessageIDs) == 0 {
		return "", fmt.Errorf("pubsub publish: empty messageIds")
	}
	return resp.MessageIDs[0], nil
}
