package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"lansteward/internal/catalog"
	"lansteward/internal/feed"
	"lansteward/internal/ikuai"
)

const subscriptionFile = ".state/subscription.json"
const rulesURL = "https://raw.githubusercontent.com/heycmm/lan-steward-rules/main/rules.json"

//go:embed internal/feed/baseline.json
var baseline []byte

//go:embed internal/feed/public-key.pem
var verificationPEM []byte

type signedCache struct {
	Updated  time.Time       `json:"updated"`
	Document json.RawMessage `json:"document"`
}

func pinnedKey() (ed25519.PublicKey, error) {
	block, _ := pem.Decode(verificationPEM)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New("invalid embedded public key")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	public, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("expected Ed25519 public key")
	}
	return public, nil
}

func trusted(doc feed.Document, previous *feed.Document) error {
	key, err := pinnedKey()
	if err != nil {
		return err
	}
	return feed.Verify(doc, key, previous)
}

func bundled() (feed.Document, error) {
	doc, err := feed.Decode(baseline)
	if err != nil {
		return feed.Document{}, err
	}
	return doc, trusted(doc, nil)
}

func subscriptionSnapshot(doc feed.Document, source string, updated time.Time) snapshot {
	entries := make([]catalog.Entry, 0, len(doc.Rules))
	for _, app := range doc.Rules {
		entries = append(entries, catalog.Entry{Name: app.Name, Category: app.Category, Subcategory: app.Subcategory})
	}
	return snapshot{Document: doc, Source: source, Updated: updated, Entries: entries}
}

func storedSnapshot() (snapshot, error) {
	built, err := bundled()
	if err != nil {
		return snapshot{}, err
	}
	data, err := os.ReadFile(subscriptionFile)
	if errors.Is(err, os.ErrNotExist) {
		return subscriptionSnapshot(built, "内置签名快照", time.Time{}), nil
	}
	if err != nil {
		return snapshot{}, err
	}
	var cached signedCache
	if err := json.Unmarshal(data, &cached); err != nil || cached.Updated.IsZero() {
		return snapshot{}, errors.New("corrupt subscription cache, restore a trusted snapshot")
	}
	doc, err := feed.Decode(cached.Document)
	if err != nil {
		return snapshot{}, err
	}
	if err := trusted(doc, nil); err != nil {
		return snapshot{}, err
	}
	if doc.Revision < built.Revision {
		slog.Info("embedded release supersedes cache", "revision", built.Revision)
		return subscriptionSnapshot(built, "内置签名快照", time.Time{}), nil
	}
	if err := trusted(doc, &built); err != nil {
		return snapshot{}, err
	}
	return subscriptionSnapshot(doc, "GitHub 签名规则库", cached.Updated), nil
}

type templateSnapshot struct {
	ikuai.PolicyTemplates
	Captured int64 `json:"captured"`
}
type privateCatalog struct {
	Entries   []catalog.Entry   `json:"entries"`
	Updated   time.Time         `json:"updated"`
	Templates *templateSnapshot `json:"ikuai,omitempty"`
}

// Private catalog entries label rules but cannot add a new executable mapping.
func withLocalCatalog(data snapshot) (snapshot, error) {
	raw, err := os.ReadFile(catalogFile)
	if errors.Is(err, os.ErrNotExist) {
		return data, nil
	}
	if err != nil {
		return snapshot{}, err
	}
	var local privateCatalog
	if err := json.Unmarshal(raw, &local); err != nil || len(local.Entries) == 0 {
		return snapshot{}, errors.New("invalid local iKuai label cache")
	}
	return mergeLocal(data, local), nil
}

func mergeLocal(data snapshot, local privateCatalog) snapshot {
	data.Templates = local.Templates
	data.nativeEntries = local.Entries
	byName := make(map[string]int, len(data.Entries))
	for i, e := range data.Entries {
		byName[e.Name] = i
	}
	entries := append([]catalog.Entry(nil), data.Entries...)
	for _, app := range local.Entries {
		if i, ok := byName[app.Name]; ok {
			if entries[i].Category == app.Category && entries[i].Subcategory == app.Subcategory {
				entries[i].ID = app.ID
			}
		} else {
			entries = append(entries, app)
		}
	}
	data.Entries = entries
	return data
}

type collection struct {
	local      privateCatalog
	candidates []ikuai.Candidate
	ids        int
}

func fetchPrivate(ctx context.Context) (collection, error) {
	src, err := sourceConfig()
	if err != nil {
		return collection{}, err
	}
	if src.BaseURL == "" || src.Token == "" {
		return collection{}, errors.New("collect requires a configured iKuai source")
	}
	labels, err := catalog.Fetch(ctx)
	if err != nil {
		return collection{}, err
	}
	rows, err := ikuai.Read(ctx, src)
	if err != nil {
		return collection{}, err
	}
	if len(rows) == 0 {
		return collection{}, errors.New("empty router summary, not replacing local evidence")
	}
	entries, err := catalog.Merge(labels, rows)
	if err != nil {
		return collection{}, err
	}
	candidates, err := ikuai.Candidates(ctx, src)
	if err != nil {
		return collection{}, err
	}
	var templates *templateSnapshot
	if os.Getenv("IKUAI_TEMPLATES") == "1" {
		raw, err := ikuai.Templates(ctx, src)
		if err != nil {
			return collection{}, err
		}
		templates = &templateSnapshot{PolicyTemplates: raw, Captured: time.Now().Unix()}
	}
	return collection{local: privateCatalog{Updated: time.Now().UTC(), Entries: entries, Templates: templates}, candidates: candidates, ids: len(rows)}, nil
}

func (c collection) store() error {
	if err := writePrivate(candidateFile, c.candidates); err != nil {
		return err
	}
	if err := writePrivate(catalogFile, c.local); err != nil {
		return fmt.Errorf("local catalog: %w", err)
	}
	slog.Info("private iKuai cross-check", "labels", len(c.local.Entries), "observed_ids", c.ids, "local_candidates", len(c.candidates))
	return nil
}

// CLI imports run under the single-writer state lock.
func collectLocal(ctx context.Context) error {
	c, err := fetchPrivate(ctx)
	if err != nil {
		return err
	}
	current, err := storedSnapshot()
	if err != nil {
		return err
	}
	list, err := loadReviewed()
	if err != nil {
		return err
	}
	if _, err = withReviews(mergeLocal(current, c.local), nil, list); err != nil {
		return err
	}
	return c.store()
}
