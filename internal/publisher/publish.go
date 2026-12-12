package publisher

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"lansteward/internal/feed"
)

// Publish rebuilds the two public JSON files from the reviewed manifest.
// It has no gateway state or configurable repository, branch, file or network target.
func Publish(ctx context.Context) (int64, error) {
	key, token, err := credentials()
	if err != nil {
		return 0, err
	}
	return publish(ctx, connect(http.DefaultTransport, token), key, pinned, allowlist, time.Now())
}

type source struct {
	Upstream     string `json:"upstream"`
	Commit       string `json:"commit"`
	Revision     int64  `json:"revision"`
	Applications int    `json:"applications"`
	Suffix       int    `json:"suffix"`
	Exact        int    `json:"exact"`
	SHA256       string `json:"sha256"`
}

func metadata(commit string, doc feed.Document, data []byte) ([]byte, error) {
	src := source{Upstream: "https://github.com/v2fly/domain-list-community", Commit: commit, Revision: doc.Revision,
		Applications: len(doc.Rules), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	for _, r := range doc.Rules {
		src.Suffix += len(r.Suffix)
		src.Exact += len(r.Exact)
	}
	out, err := json.MarshalIndent(src, "", "  ")
	return append(out, '\n'), err
}

func (g github) confirm(ctx context.Context, head string, files ...fileCheck) error {
	for _, item := range files {
		b, err := g.file(ctx, head, item.name)
		if err != nil {
			return fmt.Errorf("verify published %s: %w", item.name, err)
		}
		if !bytes.Equal(b, item.data) {
			return fmt.Errorf("published %s differs from expected bytes", item.name)
		}
	}
	return nil
}

type fileCheck struct {
	name string
	data []byte
}

func publish(ctx context.Context, g github, key ed25519.PrivateKey, public, apps []byte, now time.Time) (int64, error) {
	head, err := g.head(ctx)
	if err != nil {
		return 0, fmt.Errorf("read published branch: %w", err)
	}
	if err := g.confirm(ctx, head, fileCheck{"public-key.pem", public}, fileCheck{"applications.json", apps}, fileCheck{"LICENSE-V2FLY", license}); err != nil {
		return 0, err
	}
	oldData, err := g.file(ctx, head, "rules.json")
	if err != nil {
		return 0, fmt.Errorf("read previous release: %w", err)
	}
	old, err := feed.Decode(oldData)
	if err != nil {
		return 0, err
	}
	if err := feed.Verify(old, key.Public().(ed25519.PublicKey), nil); err != nil {
		return 0, err
	}
	upstream, err := g.endpoint(ctx, http.MethodGet, master, nil)
	if err != nil {
		return 0, fmt.Errorf("identify community snapshot: %w", err)
	}
	archive, err := g.request(ctx, http.MethodGet, archiveURL+upstream.SHA, "application/octet-stream", nil, 8<<20)
	if err != nil {
		return 0, fmt.Errorf("download community snapshot: %w", err)
	}
	next, err := generate(archive, apps, key, &old, now)
	if err != nil {
		return 0, fmt.Errorf("generate signed snapshot: %w", err)
	}
	if !bytes.Equal(public, next.public) {
		return 0, errors.New("generated key differs from pinned key")
	}
	if next.doc.Revision == old.Revision {
		if !bytes.Equal(oldData, next.rules) {
			return 0, errors.New("same revision has different bytes")
		}
		if err := g.checkHead(ctx, head); err != nil {
			return 0, err
		}
		return old.Revision, nil
	}
	src, err := metadata(upstream.SHA, next.doc, next.rules)
	if err != nil {
		return 0, err
	}
	target, err := g.createCommit(ctx, head, next, src, now)
	if err != nil {
		return 0, err
	}
	if err := g.checkHead(ctx, head); err != nil {
		return 0, err
	}
	update, err := json.Marshal(struct {
		SHA   string `json:"sha"`
		Force bool   `json:"force"`
	}{target, false})
	if err != nil {
		return 0, err
	}
	_, patchErr := g.endpoint(ctx, http.MethodPatch, gitData+"refs/heads/main", update)
	// A lost PATCH response may mean the requested ref already advanced.
	if err := g.checkHead(ctx, target); err != nil {
		return 0, errors.Join(patchErr, err)
	}
	if err := g.confirm(ctx, target, fileCheck{"rules.json", next.rules}, fileCheck{"source.json", src}); err != nil {
		return 0, err
	}
	return next.doc.Revision, nil
}

func (g github) checkHead(ctx context.Context, expected string) error {
	head, err := g.head(ctx)
	if err != nil {
		return fmt.Errorf("confirm published branch: %w", err)
	}
	if head != expected {
		return errors.New("public main changed or did not advance as expected")
	}
	return nil
}

type treeFile struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Content string `json:"content"`
}
type identity struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Date  string `json:"date"`
}

func (g github) createCommit(ctx context.Context, head string, next output, src []byte, now time.Time) (string, error) {
	parent, err := g.endpoint(ctx, http.MethodGet, gitData+"commits/"+head, nil)
	if err != nil {
		return "", fmt.Errorf("read parent commit: %w", err)
	}
	var base object
	if parent.SHA != head || json.Unmarshal(parent.Tree, &base) != nil || !validSHA.MatchString(base.SHA) {
		return "", errors.New("invalid parent tree")
	}
	treeBody, err := json.Marshal(struct {
		Base string     `json:"base_tree"`
		Tree []treeFile `json:"tree"`
	}{base.SHA, []treeFile{{"rules.json", "100644", "blob", string(next.rules)}, {"source.json", "100644", "blob", string(src)}}})
	if err != nil {
		return "", err
	}
	tree, err := g.endpoint(ctx, http.MethodPost, gitData+"trees", treeBody)
	if err != nil {
		return "", fmt.Errorf("create public tree: %w", err)
	}
	who := identity{"heycmm", "42158819+heycmm@users.noreply.github.com", now.UTC().Format(time.RFC3339)}
	commitBody, err := json.Marshal(struct {
		Message   string   `json:"message"`
		Tree      string   `json:"tree"`
		Parents   []string `json:"parents"`
		Author    identity `json:"author"`
		Committer identity `json:"committer"`
	}{fmt.Sprintf("Publish LAN Steward rules %d (daily)", next.doc.Revision), tree.SHA, []string{head}, who, who})
	if err != nil {
		return "", err
	}
	commit, err := g.endpoint(ctx, http.MethodPost, gitData+"commits", commitBody)
	if err != nil {
		return "", fmt.Errorf("create public commit: %w", err)
	}
	return commit.SHA, nil
}
