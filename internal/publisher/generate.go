// Package publisher only consumes public rule sources and isolated signing credentials.
package publisher

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"time"

	"lansteward/internal/feed"
)

//go:embed apps.json
var allowlist []byte

//go:embed LICENSE-V2FLY
var license []byte

//go:embed public-key.pem
var pinned []byte

type output struct {
	doc    feed.Document
	rules  []byte
	public []byte
}

// Generate is the offline CLI path. It never loads a GitHub credential.
func Generate(archive, seedFile, prior, destination string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil {
		return err
	}
	key, err := signingKey(seedFile)
	if err != nil {
		return err
	}
	var old *feed.Document
	previous, err := os.ReadFile(prior)
	if err == nil {
		doc, err := feed.Decode(previous)
		if err != nil {
			return err
		}
		if err := feed.Verify(doc, key.Public().(ed25519.PublicKey), nil); err != nil {
			return err
		}
		old = &doc
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next, err := generate(data, allowlist, key, old, time.Now())
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(destination, "public-key.pem"), next.public, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(destination, "rules.json"), next.rules, 0644)
}

func generate(archive, apps []byte, key ed25519.PrivateKey, old *feed.Document, now time.Time) (output, error) {
	public := key.Public().(ed25519.PublicKey)
	var specs []spec
	decoder := json.NewDecoder(bytes.NewReader(apps))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&specs); err != nil {
		return output{}, err
	}
	rules, err := community(archive, specs)
	if err != nil {
		return output{}, err
	}
	if len(rules) != len(specs) {
		return output{}, errors.New("incomplete application list")
	}
	day, err := strconv.ParseInt(now.In(time.FixedZone("CST", 28800)).Format("20060102"), 10, 64)
	if err != nil {
		return output{}, err
	}
	rev := day*100 + 1
	if old != nil {
		if old.Revision/100 > day {
			return output{}, errors.New("local clock predates previous publication")
		}
		if old.Revision/100 == day {
			rev = old.Revision
			if !reflect.DeepEqual(old.Rules, rules) {
				rev++
			}
			if rev/100 != day {
				return output{}, errors.New("daily revision limit exceeded")
			}
		}
		if err := reviewChanges(old.Rules, rules); err != nil {
			return output{}, err
		}
	}
	doc, err := feed.Sign(feed.Payload{Schema: 1, Revision: rev, Rules: rules}, key)
	if err != nil {
		return output{}, err
	}
	if err = feed.Verify(doc, public, old); err != nil {
		return output{}, err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return output{}, err
	}
	if _, err = feed.Decode(data); err != nil {
		return output{}, err
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return output{}, err
	}
	return output{doc: doc, rules: append(data, '\n'), public: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})}, nil
}

// Stop unattended publication on transfers of ownership or unexpectedly large changes.
func reviewChanges(old, next []feed.Rule) error {
	owner := map[string]string{}
	for _, r := range old {
		for _, list := range [][]string{r.Suffix, r.Exact} {
			for _, host := range list {
				owner[host] = r.Name
			}
		}
	}
	before, added := len(owner), 0
	for _, r := range next {
		for _, list := range [][]string{r.Suffix, r.Exact} {
			for _, host := range list {
				if prev, ok := owner[host]; !ok {
					added++
				} else if prev != r.Name {
					return errors.New("domain ownership changed, publisher review required")
				}
				delete(owner, host)
			}
		}
	}
	if (added+len(owner))*10 > before {
		return errors.New("over 10 percent domain churn, publisher review required")
	}
	return nil
}
