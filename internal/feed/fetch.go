package feed

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// Fetch retrieves a bounded HTTPS response without redirects. Verify the result
// before saving it or using it in a resolver.
func Fetch(ctx context.Context, url string) (Document, error) {
	return fetch(ctx, url, http.DefaultTransport)
}

func fetch(ctx context.Context, address string, transport http.RoundTripper) (Document, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil || req.URL.Fragment != "" {
		return Document{}, errors.New("feed requires an HTTPS URL without credentials or fragment")
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for attempt := 1; ; attempt++ {
		body, retry, err := get(client, req)
		if ctx.Err() != nil {
			return Document{}, fmt.Errorf("feed GET interrupted: %w", ctx.Err())
		}
		if err == nil {
			doc, err := Decode(body)
			if err != nil {
				return Document{}, fmt.Errorf("feed GET HTTP 200: %w", err)
			}
			return doc, nil
		}
		if !retry || attempt >= 3 {
			return Document{}, err
		}
		slog.WarnContext(ctx, "retrying feed GET", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return Document{}, ctx.Err()
		case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
		}
	}
}

// Provider response bodies and query strings may contain credentials.
func get(client *http.Client, req *http.Request) ([]byte, bool, error) {
	resp, err := client.Do(req)
	if err != nil {
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			return nil, false, errors.New("feed GET failed TLS certificate verification")
		}
		return nil, true, fmt.Errorf("feed GET failed, check network or timeout (%T)", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if code := resp.StatusCode; code != http.StatusOK {
		return nil, code == 408 || code == 429 || code >= 500, fmt.Errorf("feed GET returned HTTP %d", code)
	}
	if resp.ContentLength > MaxBytes {
		return nil, false, errors.New("feed GET HTTP 200: response exceeds 4 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, true, errors.New("feed GET HTTP 200: response interrupted")
	}
	if len(body) > MaxBytes {
		return nil, false, errors.New("feed GET HTTP 200: response exceeds 4 MiB")
	}
	return body, false, nil
}
