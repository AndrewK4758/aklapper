package cloudtasks

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	DefaultCloudTasksBaseURL = "https://cloudtasks.googleapis.com/v2"
	DefaultMetadataTokenURL  = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	DefaultEnqueueTimeout    = 1500 * time.Millisecond
	ContactThankYouTaskPath  = "/internal/tasks/contact-thank-you"
)

var taskIDSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// TaskPayload is the strictly PII-free JSON body carried by Cloud Tasks HTTP jobs.
type TaskPayload struct {
	SubmissionID  string `json:"submissionId"`
	CorrelationID string `json:"correlationId"`
}

// Enqueuer dispatches asynchronous contact thank-you delivery jobs.
type Enqueuer interface {
	EnqueueContactThankYou(ctx context.Context, payload TaskPayload) error
}

// Client is a lean stdlib net/http Google Cloud Tasks v2 REST client.
type Client struct {
	QueuePath           string
	ProjectID           string
	Region              string
	TargetURL           string
	ServiceAccountEmail string
	BaseURL             string
	MetadataTokenURL    string
	AccessToken         string
	HTTPClient          *http.Client
	Timeout             time.Duration
}

// ResolveQueuePath normalizes either a full Cloud Tasks queue resource path or a short queue name.
func ResolveQueuePath(queue, projectID, region string) (string, error) {
	q := strings.Trim(strings.TrimSpace(queue), "/")
	if q == "" {
		return "", errors.New("cloud tasks queue is required")
	}
	if strings.HasPrefix(q, "projects/") {
		parts := strings.Split(q, "/")
		if len(parts) != 6 || parts[2] != "locations" || parts[4] != "queues" || parts[1] == "" || parts[3] == "" || parts[5] == "" {
			return "", fmt.Errorf("invalid cloud tasks queue resource path %q", q)
		}
		return q, nil
	}
	p := strings.TrimSpace(projectID)
	r := strings.TrimSpace(region)
	if p == "" || r == "" {
		return "", errors.New("GCP_PROJECT_ID and GCP_REGION are required when CLOUD_TASKS_QUEUE is a short queue name")
	}
	return fmt.Sprintf("projects/%s/locations/%s/queues/%s", p, r, q), nil
}

// CanonicalOIDCAudience normalizes the target service URL to its trimmed root scheme://host.
func CanonicalOIDCAudience(targetURL string) (string, error) {
	raw := strings.TrimSpace(targetURL)
	if raw == "" {
		return "", errors.New("target URL is required for OIDC audience")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid target URL %q", raw)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host, "/"), nil
}

func (c *Client) timeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return DefaultEnqueueTimeout
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: c.timeout()}
}

func (c *Client) baseURL() string {
	if c != nil && strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	}
	return DefaultCloudTasksBaseURL
}

func (c *Client) resolveAccessToken(ctx context.Context) (string, error) {
	if tok := strings.TrimSpace(c.AccessToken); tok != "" {
		return tok, nil
	}
	if tok := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN")); tok != "" {
		return tok, nil
	}
	metaURL := strings.TrimSpace(c.MetadataTokenURL)
	if metaURL == "" {
		metaURL = strings.TrimSpace(os.Getenv("GCP_METADATA_TOKEN_URL"))
	}
	if metaURL == "" {
		metaURL = DefaultMetadataTokenURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return "", fmt.Errorf("build metadata token request: %w", err)
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch metadata oauth token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("metadata server returned status %d", resp.StatusCode)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", fmt.Errorf("decode metadata oauth token: %w", err)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return "", errors.New("metadata server returned empty access_token")
	}
	return strings.TrimSpace(parsed.AccessToken), nil
}

// EnqueueContactThankYou creates a deduplicated Cloud Tasks HTTP job with canonical OIDC audience.
// HTTP 409 ALREADY_EXISTS is treated as idempotent success.
func (c *Client) EnqueueContactThankYou(ctx context.Context, payload TaskPayload) error {
	if c == nil {
		return errors.New("cloudtasks client is nil")
	}
	subID := strings.TrimSpace(payload.SubmissionID)
	if subID == "" {
		return errors.New("submissionId is required")
	}
	queuePath, err := ResolveQueuePath(c.QueuePath, c.ProjectID, c.Region)
	if err != nil {
		return err
	}
	audience, err := CanonicalOIDCAudience(c.TargetURL)
	if err != nil {
		return err
	}
	saEmail := strings.TrimSpace(c.ServiceAccountEmail)
	if saEmail == "" {
		return errors.New("cloudtasks serviceAccountEmail is required")
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, c.timeout())
		defer cancel()
	}

	bodyJSON, err := json.Marshal(TaskPayload{
		SubmissionID:  subID,
		CorrelationID: strings.TrimSpace(payload.CorrelationID),
	})
	if err != nil {
		return fmt.Errorf("marshal task payload: %w", err)
	}

	safeTaskID := "contact-thank-you-" + taskIDSanitizeRe.ReplaceAllString(subID, "-")
	taskReq := map[string]any{
		"task": map[string]any{
			"name": fmt.Sprintf("%s/tasks/%s", queuePath, safeTaskID),
			"httpRequest": map[string]any{
				"httpMethod": "POST",
				"url":        audience + ContactThankYouTaskPath,
				"headers": map[string]string{
					"Content-Type": "application/json",
				},
				"body": base64.StdEncoding.EncodeToString(bodyJSON),
				"oidcToken": map[string]string{
					"serviceAccountEmail": saEmail,
					"audience":            audience,
				},
			},
		},
	}

	rawTaskReq, err := json.Marshal(taskReq)
	if err != nil {
		return fmt.Errorf("marshal cloud tasks request: %w", err)
	}

	token, err := c.resolveAccessToken(reqCtx)
	if err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/%s/tasks", c.baseURL(), queuePath)
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(rawTaskReq))
	if err != nil {
		return fmt.Errorf("build cloud tasks request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return fmt.Errorf("cloud tasks create task failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusConflict {
		return nil
	}
	return fmt.Errorf("cloud tasks create task returned status %d", resp.StatusCode)
}
