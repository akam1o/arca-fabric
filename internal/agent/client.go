package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/akam1o/arca-fabric/internal/ctrlurl"
	"github.com/akam1o/arca-fabric/internal/model"
)

type Client struct {
	BaseURL  string
	BaseURLs []string
	Token    string
	HTTP     *http.Client
	Logf     func(format string, args ...any)

	mu     sync.Mutex
	active int
}

func NewClient(baseURL, token string) *Client {
	urls := ctrlurl.Parse(baseURL)
	if len(urls) == 0 {
		urls = []string{strings.TrimRight(baseURL, "/")}
	}
	return &Client{
		BaseURL:  urls[0],
		BaseURLs: urls,
		Token:    token,
		HTTP:     &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var payload []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = data
	}
	c.mu.Lock()
	urls := append([]string(nil), c.BaseURLs...)
	start := c.active
	c.mu.Unlock()
	if len(urls) == 0 {
		urls = []string{c.BaseURL}
	}
	var lastErr error
	for i := 0; i < len(urls); i++ {
		idx := (start + i) % len(urls)
		if err := c.doURL(ctx, urls[idx], method, path, payload, out); err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if idx != start {
			c.mu.Lock()
			c.active = idx
			c.BaseURL = urls[idx]
			c.mu.Unlock()
			c.logf("controller failover: switched to %s", urls[idx])
		}
		return nil
	}
	return lastErr
}

func (c *Client) doURL(ctx context.Context, base, method, path string, payload []byte, out any) error {
	var r io.Reader
	if payload != nil {
		r = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, r)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func (c *Client) Desired(ctx context.Context, node string) (*model.NodeDesired, error) {
	var out model.NodeDesired
	if err := c.do(ctx, http.MethodGet, "/v1/nodes/"+node+"/desired", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) Status(ctx context.Context, node string, status model.NodeStatus) error {
	return c.do(ctx, http.MethodPost, "/v1/nodes/"+node+"/status", status, nil)
}
