package publisher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	api        = "https://api.github.com/repos/"
	repository = api + "heycmm/lan-steward-rules/"
	gitData    = repository + "git/"
	master     = api + "v2fly/domain-list-community/commits/master"
	archiveURL = "https://codeload.github.com/v2fly/domain-list-community/tar.gz/"
	raw        = "application/vnd.github.raw+json"
	apiJSON    = "application/vnd.github+json"
)

var validSHA = regexp.MustCompile("^[a-f0-9]{40}$")

type github struct {
	client *http.Client
	token  string
}

func connect(transport http.RoundTripper, token string) github {
	return github{client: &http.Client{Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, token: token}
}

func (g github) request(ctx context.Context, method, address, accept string, body []byte, limit int64) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
		if err != nil || req.URL.Scheme != "https" || req.URL.User != nil || (req.URL.Host != "api.github.com" && req.URL.Host != "codeload.github.com") {
			return nil, errors.New("invalid publication endpoint")
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "LAN-Steward-publisher")
		if req.URL.Host == "api.github.com" {
			req.Header.Set("Authorization", "Bearer "+g.token)
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		data, temporary, err := g.exchange(req, limit)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !temporary || attempt == 3 {
			return data, err
		}
		slog.WarnContext(ctx, "retrying publisher request", "method", method, "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
}

func (g github) exchange(req *http.Request, limit int64) ([]byte, bool, error) {
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("publisher %s connection failed, check HTTPS and timeout", req.Method)
	}
	defer resp.Body.Close()
	want := http.StatusOK
	if req.Method == http.MethodPost {
		want = http.StatusCreated
	}
	if code := resp.StatusCode; code != want {
		return nil, code == 408 || code == 429 || code >= 500, fmt.Errorf("publisher %s returned HTTP %d", req.Method, code)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, true, errors.New("publisher response interrupted")
	}
	if int64(len(data)) > limit {
		return nil, false, errors.New("publisher response exceeds size limit")
	}
	return data, false, nil
}

type object struct {
	SHA string `json:"sha"`
}

type result struct {
	object
	Object object          `json:"object"`
	Tree   json.RawMessage `json:"tree"`
}

func (g github) endpoint(ctx context.Context, method, address string, body []byte) (result, error) {
	data, err := g.request(ctx, method, address, apiJSON, body, 2<<20)
	if err != nil {
		return result{}, err
	}
	var out result
	if json.Unmarshal(data, &out) != nil {
		return result{}, errors.New("invalid GitHub JSON response")
	}
	if strings.HasSuffix(address, "/git/ref/heads/main") || method == http.MethodPatch {
		out.SHA = out.Object.SHA
	}
	if !validSHA.MatchString(out.SHA) {
		return result{}, errors.New("missing GitHub object ID")
	}
	return out, nil
}

func (g github) head(ctx context.Context) (string, error) {
	ref, err := g.endpoint(ctx, http.MethodGet, gitData+"ref/heads/main", nil)
	return ref.SHA, err
}

func (g github) file(ctx context.Context, head, name string) ([]byte, error) {
	return g.request(ctx, http.MethodGet, repository+"contents/"+name+"?ref="+head, raw, nil, 4<<20)
}
