package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"atrium/internal/model"
)

const defaultRequestTimeout = 30 * time.Second

type Client struct {
	baseURL string
	bearer  string
	http    *http.Client
}

func New(baseURL, bearer string) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		bearer:  strings.TrimSpace(bearer),
		http:    &http.Client{},
	}
}

func (c *Client) Join(ctx context.Context, req model.JoinRequest) (model.JoinResponse, error) {
	var out model.JoinResponse
	err := c.do(ctx, http.MethodPost, "/api/v1/join", nil, req, &out, defaultRequestTimeout)
	return out, err
}

func (c *Client) PostMessage(ctx context.Context, req model.PostMessageRequest) (model.Message, error) {
	var out model.Message
	err := c.do(ctx, http.MethodPost, "/api/v1/messages", nil, req, &out, defaultRequestTimeout)
	return out, err
}

func (c *Client) ListMessages(ctx context.Context, filter model.ListMessagesFilter) ([]model.Message, error) {
	q := url.Values{}
	if filter.ThreadID != "" {
		q.Set("thread_id", filter.ThreadID)
	}
	if filter.From != "" {
		q.Set("from", filter.From)
	}
	if filter.To != "" {
		q.Set("to", filter.To)
	}
	if filter.Type != "" {
		q.Set("type", filter.Type)
	}
	if filter.Since > 0 {
		q.Set("since", strconv.FormatInt(filter.Since, 10))
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	var env struct {
		Messages []model.Message `json:"messages"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/messages", q, nil, &env, defaultRequestTimeout); err != nil {
		return nil, err
	}
	return env.Messages, nil
}

func (c *Client) Wait(ctx context.Context, timeout time.Duration, since *int64) ([]model.Message, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	q := url.Values{}
	if timeout > 0 {
		q.Set("timeout", strconv.FormatFloat(timeout.Seconds(), 'f', -1, 64)+"s")
	}
	if since != nil {
		q.Set("since", strconv.FormatInt(*since, 10))
	}
	waitCtx := ctx
	cancel := func() {}
	if _, ok := ctx.Deadline(); !ok {
		waitFor := timeout + 15*time.Second
		if timeout <= 0 {
			waitFor = 75 * time.Second
		}
		waitCtx, cancel = context.WithTimeout(ctx, waitFor)
	}
	defer cancel()
	var env struct {
		Messages []model.Message `json:"messages"`
	}
	if err := c.do(waitCtx, http.MethodGet, "/api/v1/wait", q, nil, &env, 0); err != nil {
		return nil, err
	}
	return env.Messages, nil
}

func (c *Client) UpdateStatus(ctx context.Context, messageID, state string) (model.Message, error) {
	var out model.Message
	path := "/api/v1/messages/" + url.PathEscape(messageID) + "/status"
	err := c.do(ctx, http.MethodPost, path, nil, model.StatusRequest{State: state}, &out, defaultRequestTimeout)
	return out, err
}

func (c *Client) Leave(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/v1/leave", nil, nil, nil, defaultRequestTimeout)
}

func (c *Client) CreateToken(ctx context.Context, req model.CreateTokenRequest) (model.IssuedToken, error) {
	var out model.IssuedToken
	err := c.do(ctx, http.MethodPost, "/api/v1/admin/tokens", nil, req, &out, defaultRequestTimeout)
	return out, err
}

func (c *Client) ListTokens(ctx context.Context) ([]model.TokenInfo, error) {
	var env struct {
		Tokens []model.TokenInfo `json:"tokens"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/admin/tokens", nil, nil, &env, defaultRequestTimeout); err != nil {
		return nil, err
	}
	return env.Tokens, nil
}

func (c *Client) RotateToken(ctx context.Context, tokenID string) (model.IssuedToken, error) {
	var out model.IssuedToken
	path := "/api/v1/admin/tokens/" + url.PathEscape(tokenID) + "/rotate"
	err := c.do(ctx, http.MethodPost, path, nil, nil, &out, defaultRequestTimeout)
	return out, err
}

func (c *Client) RevokeToken(ctx context.Context, tokenID string) error {
	path := "/api/v1/admin/tokens/" + url.PathEscape(tokenID) + "/revoke"
	return c.do(ctx, http.MethodPost, path, nil, nil, nil, defaultRequestTimeout)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
	}

	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request body: %w", err)
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("atrium client %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseError(resp.StatusCode, data)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s %s response: %w", method, path, err)
		}
	}
	return nil
}

func parseError(status int, data []byte) error {
	var me model.Error
	if err := json.Unmarshal(data, &me); err == nil && (me.Code != "" || me.Message != "") {
		if me.Code == "" {
			me.Code = model.CodeInternal
		}
		if me.Message == "" {
			me.Message = http.StatusText(status)
		}
		return &me
	}
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		msg = http.StatusText(status)
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return model.E(model.CodeInternal, "HTTP %d: %s", status, msg)
}
