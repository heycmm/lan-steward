package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"lansteward/internal/feed"
	"lansteward/internal/ikuai"
)

const catalogFile = ".state/catalog.json"

// Only read credentials for explicit iKuai tasks. A missing router or
// revoked token must not prevent startup using the last validated catalog.
func sourceConfig() (ikuai.Config, error) {
	cfg := ikuai.Config{BaseURL: os.Getenv("IKUAI_URL"), Token: os.Getenv("IKUAI_TOKEN"), ServerName: os.Getenv("IKUAI_TLS_NAME")}
	path := os.Getenv("IKUAI_TOKEN_FILE")
	if path == "" {
		return cfg, nil
	}
	if cfg.Token != "" {
		return ikuai.Config{}, errors.New("configure either IKUAI_TOKEN or IKUAI_TOKEN_FILE")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4352 {
		return ikuai.Config{}, errors.New("expected a protected iKuai credential file readable only by its owner")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ikuai.Config{}, errors.New("cannot read iKuai credential file")
	}
	token := strings.TrimSpace(string(data))
	if strings.HasPrefix(token, "{") {
		var record struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(data, &record) != nil {
			return ikuai.Config{}, errors.New("invalid iKuai credential record")
		}
		token = record.Token
	}
	if token == "" || len(token) > 4096 || strings.ContainsAny(token, " \t\r\n") {
		return ikuai.Config{}, errors.New("invalid iKuai credential")
	}
	cfg.Token = token
	return cfg, nil
}

func readIndex(hosts map[string]string) (*index, error) {
	list, err := loadReviewed()
	if err != nil {
		return nil, err
	}
	return loadIndex(hosts, list)
}
func loadIndex(hosts map[string]string, list []mapping) (*index, error) {
	data, err := storedSnapshot()
	if err != nil {
		return nil, err
	}
	data, err = withLocalCatalog(data)
	if err != nil {
		return nil, err
	}
	return withReviews(data, hosts, list)
}

func writePrivate(path string, value any) (err error) {
	if err = os.MkdirAll(".state", 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(".state", ".update-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if removeErr := os.Remove(f.Name()); removeErr != nil {
				slog.Warn("failed to clean up temporary snapshot", "error", removeErr)
			}
		}
	}()
	encErr := json.NewEncoder(f).Encode(value)
	if err = errors.Join(encErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Publish only a complete validated snapshot. Gateway traffic and visits are not cached.
func synchronize(ctx context.Context, hosts map[string]string) (*index, error) {
	data, err := fetchCatalog(ctx)
	if err != nil {
		return nil, err
	}
	list, err := loadReviewed()
	if err != nil {
		return nil, err
	}
	return publish(data, hosts, list)
}

func fetchCatalog(ctx context.Context) (*snapshot, error) {
	doc, err := feed.Fetch(ctx, rulesURL)
	if err != nil {
		return nil, err
	}
	if err := trusted(doc, nil); err != nil {
		return nil, err
	}
	data, err := withLocalCatalog(subscriptionSnapshot(doc, "GitHub 签名规则库", time.Now().UTC()))
	return &data, err
}

func publish(data *snapshot, hosts map[string]string, list []mapping) (*index, error) {
	previous, err := storedSnapshot()
	if err != nil {
		return nil, err
	}
	if err := trusted(data.Document, &previous.Document); err != nil {
		return nil, err
	}
	idx, err := withReviews(*data, hosts, list)
	if err != nil {
		return nil, err
	}
	if err := validateStoredBlocks(idx); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(data.Document)
	if err != nil {
		return nil, err
	}
	if err := writePrivate(subscriptionFile, signedCache{Updated: data.Updated, Document: raw}); err != nil {
		return nil, err
	}
	slog.Info("verified subscription", "revision", data.Document.Revision, "applications", len(idx.domains), "exact", len(idx.exact), "suffix", len(idx.suffix))
	return idx, nil
}
