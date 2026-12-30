package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nayanjaiswal1/shiplog/backend/internal/runnerapi"
)

// Client calls the shiplog runner API. The runner always calls out; the API
// never calls the runner.
type Client struct {
	base  string // without trailing slash
	token string
	http  *http.Client
}

// ErrProtocol is returned when the API answers 426: runner and API speak
// different protocol versions, and only an update fixes it.
var ErrProtocol = errors.New("runner protocol mismatch")

// NewClient returns a client for the API at base with the runner token.
func NewClient(base, token string) *Client {
	return &Client{
		base:  strings.TrimRight(base, "/"),
		token: token,
		// No overall timeout: the code download is long. Each call bounds
		// itself with its context.
		http: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: runnerapi.PollWait + 15*time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          10,
		}},
	}
}

// Poll asks for work. It may be held open by the API up to PollWait.
func (c *Client) Poll(ctx context.Context, req runnerapi.PollRequest) (runnerapi.PollResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, runnerapi.PollWait+20*time.Second)
	defer cancel()
	var out runnerapi.PollResponse
	res, err := c.do(ctx, http.MethodPost, runnerapi.PathPoll, req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("poll: decode answer: %w", err)
	}
	return out, nil
}

// Report sends a task's state and events.
func (c *Client) Report(ctx context.Context, taskID string, rep runnerapi.StateReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if rep.Events == nil {
		rep.Events = []runnerapi.Event{}
	}
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathState, taskID), rep)
	if err != nil {
		return fmt.Errorf("report %s: %w", rep.State, err)
	}
	res.Body.Close()
	return nil
}

// Code opens the gzip tar of the task's commit. The caller closes it.
func (c *Client) Code(ctx context.Context, taskID string) (io.ReadCloser, error) {
	res, err := c.do(ctx, http.MethodGet, taskPath(runnerapi.PathCode, taskID), nil)
	if err != nil {
		return nil, fmt.Errorf("download code: %w", err)
	}
	return res.Body, nil
}

// Secrets asks for the project secrets the task's approved config names.
func (c *Client) Secrets(ctx context.Context, taskID string, req runnerapi.SecretsRequest) (runnerapi.SecretsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out runnerapi.SecretsResponse
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathSecrets, taskID), req)
	if err != nil {
		return out, fmt.Errorf("project secrets: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("project secrets: decode answer: %w", err)
	}
	return out, nil
}

// RepoTokens asks for read-only tokens for the approved config's
// prepare.private_repos.
func (c *Client) RepoTokens(ctx context.Context, taskID string, req runnerapi.RepoTokensRequest) (runnerapi.RepoTokens, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out runnerapi.RepoTokens
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathRepoTokens, taskID), req)
	if err != nil {
		return out, fmt.Errorf("private repo tokens: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("private repo tokens: decode answer: %w", err)
	}
	return out, nil
}

func taskPath(p, id string) string { return strings.Replace(p, "{id}", url.PathEscape(id), 1) }

// do sends one request and returns the response only for a 2xx status.
func (c *Client) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", path, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, fmt.Errorf("build %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set(runnerapi.VersionHeader, runnerapi.Major)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	defer res.Body.Close()
	msg, code := apiMessage(res.Body)
	if res.StatusCode == http.StatusUpgradeRequired {
		return nil, fmt.Errorf("%w: %s", ErrProtocol, msg)
	}
	return nil, &StatusError{Code: res.StatusCode, Msg: msg, Reason: code}
}

// StatusError is a non-2xx answer from the API.
type StatusError struct {
	Code   int
	Msg    string
	Reason string // the envelope's "code", such as "app_permissions"; "" when none
}

func (e *StatusError) Error() string { return fmt.Sprintf("api answered %d: %s", e.Code, e.Msg) }

// Permanent reports a refusal that sending the same request again cannot
// change: a 4xx other than 408 and 429.
func (e *StatusError) Permanent() bool {
	return e.Code >= 400 && e.Code < 500 && e.Code != http.StatusRequestTimeout && e.Code != http.StatusTooManyRequests
}

// apiMessage reads the "error" and "code" fields of the API's JSON
// envelope, or the start of the body when it is not JSON.
func apiMessage(r io.Reader) (msg, code string) {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	var env struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(b, &env) == nil && env.Error != "" {
		return env.Error, env.Code
	}
	return strings.TrimSpace(string(b)), ""
}

// AgentKey fetches the task's model key; the value stays in memory.
func (c *Client) AgentKey(ctx context.Context, taskID string, req runnerapi.AgentKeyRequest) (runnerapi.AgentKeyResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out runnerapi.AgentKeyResponse
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathAgentKey, taskID), req)
	if err != nil {
		return out, fmt.Errorf("agent key: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return out, fmt.Errorf("agent key: decode answer: %w", err)
	}
	return out, nil
}

// Message reports a message's status and events.
func (c *Client) Message(ctx context.Context, taskID string, messageID int64, rep runnerapi.MessageReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if rep.Events == nil {
		rep.Events = []runnerapi.AgentEvent{}
	}
	p := strings.Replace(taskPath(runnerapi.PathMessage, taskID), "{message}", strconv.FormatInt(messageID, 10), 1)
	res, err := c.do(ctx, http.MethodPost, p, rep)
	if err != nil {
		return fmt.Errorf("report message %d: %w", messageID, err)
	}
	res.Body.Close()
	return nil
}

// Usage reports what the gateway counted for the task.
func (c *Client) Usage(ctx context.Context, taskID string, rep runnerapi.UsageReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathUsage, taskID), rep)
	if err != nil {
		return fmt.Errorf("report usage: %w", err)
	}
	res.Body.Close()
	return nil
}

// Resources sends cleanup ledger entries (milestone 3).
func (c *Client) Resources(ctx context.Context, taskID string, rep runnerapi.ResourcesReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathResources, taskID), rep)
	if err != nil {
		return fmt.Errorf("report resources: %w", err)
	}
	res.Body.Close()
	return nil
}

// Grow asks the API to make a UI-only task full stack (milestone 3).
func (c *Client) Grow(ctx context.Context, taskID string, req runnerapi.GrowRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathGrow, taskID), req)
	if err != nil {
		return fmt.Errorf("report growth: %w", err)
	}
	res.Body.Close()
	return nil
}

// pushPath is a milestone 5 push path of the task's push.
func pushPath(p, taskID string, pushID int64) string {
	return strings.Replace(taskPath(p, taskID), "{push}", strconv.FormatInt(pushID, 10), 1)
}

// Work reports the agent workspace after a turn (milestone 5).
func (c *Client) Work(ctx context.Context, taskID string, rep runnerapi.WorkReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, taskPath(runnerapi.PathWork, taskID), rep)
	if err != nil {
		return fmt.Errorf("report work: %w", err)
	}
	res.Body.Close()
	return nil
}

// Push moves the task's push on (milestone 5).
func (c *Client) Push(ctx context.Context, taskID string, pushID int64, rep runnerapi.PushReport) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, pushPath(runnerapi.PathPush, taskID, pushID), rep)
	if err != nil {
		return fmt.Errorf("report push %d %s: %w", pushID, rep.Status, err)
	}
	res.Body.Close()
	return nil
}

// PushToken fetches the running push's token; it goes only into the push
// Job's Secret (milestone 5).
func (c *Client) PushToken(ctx context.Context, taskID string, pushID int64) (runnerapi.PushToken, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out runnerapi.PushToken
	res, err := c.do(ctx, http.MethodPost, pushPath(runnerapi.PathPushToken, taskID, pushID), nil)
	if err != nil {
		return out, fmt.Errorf("push token: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return out, fmt.Errorf("push token: decode answer: %w", err)
	}
	return out, nil
}

// CloneToken fetches a read-only token for the bare repo cache (milestone
// 6). A 409 *StatusError with Reason "no_app" means the workspace has no
// GitHub App: the caller downloads PathCode instead.
func (c *Client) CloneToken(ctx context.Context, req runnerapi.CloneTokenRequest) (runnerapi.CloneToken, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out runnerapi.CloneToken
	res, err := c.do(ctx, http.MethodPost, runnerapi.PathCloneToken, req)
	if err != nil {
		return out, fmt.Errorf("clone token: %w", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&out); err != nil {
		return out, fmt.Errorf("clone token: decode answer: %w", err)
	}
	return out, nil
}
