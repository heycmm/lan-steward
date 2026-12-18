// Package feed handles signed public domain rules. Decode and Fetch only parse
// untrusted inputs. Call Verify with a locally trusted key before publication.
package feed

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/publicsuffix"
)

// MaxBytes caps a complete uncompressed signed document.
const MaxBytes = 4 << 20

type Rule struct {
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Subcategory string   `json:"subcategory"`
	Suffix      []string `json:"suffix"`
	Exact       []string `json:"exact"`
}

type Payload struct {
	Schema   int    `json:"schema"`
	Revision int64  `json:"revision"`
	Rules    []Rule `json:"rules"`
}

type Document struct {
	Payload
	Signature string `json:"signature"`
}

var hostPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+([a-z]{2,63}|xn--[a-z0-9-]{0,58}[a-z0-9])$`)

// ValidDomain accepts canonical lower-case ASCII hostnames below a known suffix.
// The registrable domain is a validity check only. Matching keeps the full name.
func ValidDomain(host string) bool {
	if len(host) > 253 || !hostPattern.MatchString(host) {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	suffix, icann := publicsuffix.PublicSuffix(host)
	if !icann && !strings.Contains(suffix, ".") {
		return false
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
		return false
	}
	for _, reserved := range []string{"localhost", "local", "lan", "home", "internal", "corp", "test", "example", "invalid", "arpa", "onion", "alt", "example.com", "example.net", "example.org"} {
		if host == reserved || strings.HasSuffix(host, "."+reserved) {
			return false
		}
	}
	return true
}

// ValidLabel accepts printable UTF-8 with no surrounding whitespace.
// A field that is mandatory must also be checked for a nonempty value.
func ValidLabel(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 && !strings.ContainsRune(s, utf8.RuneError)
}

func validate(p Payload) error {
	if p.Schema != 1 || p.Revision <= 0 || len(p.Rules) == 0 {
		return errors.New("feed requires schema 1, positive revision and at least one rule")
	}
	names := make(map[string]bool)
	owners := make(map[string]int)
	for i, r := range p.Rules {
		if r.Name == "" || r.Category == "" || !ValidLabel(r.Name) || !ValidLabel(r.Category) || !ValidLabel(r.Subcategory) {
			return fmt.Errorf("feed rule %d has an invalid application or category label", i+1)
		}
		if names[r.Name] {
			return fmt.Errorf("feed rule %d repeats an application name", i+1)
		}
		names[r.Name] = true
		if len(r.Suffix)+len(r.Exact) == 0 {
			return fmt.Errorf("feed rule %d requires a suffix or exact domain", i+1)
		}
		// Distinct subdomains are intentional. Preserve them for longest-suffix matching.
		for _, domains := range [][]string{r.Suffix, r.Exact} {
			for _, domain := range domains {
				if !ValidDomain(domain) {
					return fmt.Errorf("feed rule %d contains a noncanonical, reserved or nonregistrable domain", i+1)
				}
				if owner, ok := owners[domain]; ok && owner != i {
					return fmt.Errorf("feed rules %d and %d claim the same domain", owner+1, i+1)
				}
				owners[domain] = i
			}
		}
	}
	return nil
}

func canonical(p Payload) ([]byte, error) {
	if err := validate(p); err != nil {
		return nil, err
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal feed payload: %w", err)
	}
	if len(body)+len(`,"signature":""`)+base64.StdEncoding.EncodedLen(ed25519.SignatureSize) > MaxBytes {
		return nil, errors.New("feed document exceeds 4 MiB")
	}
	return body, nil
}

// Sign signs precisely json.Marshal(payload), preserving slice order and nils.
func Sign(payload Payload, key ed25519.PrivateKey) (Document, error) {
	if len(key) != ed25519.PrivateKeySize || !key.Equal(ed25519.NewKeyFromSeed(key.Seed())) {
		return Document{}, errors.New("invalid Ed25519 private key")
	}
	body, err := canonical(payload)
	if err != nil {
		return Document{}, err
	}
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(key, body))
	return Document{Payload: payload, Signature: signature}, nil
}

func signature(s string) ([]byte, error) {
	sig, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(sig) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(sig) != s {
		return nil, errors.New("feed signature must be canonical base64 of 64 bytes")
	}
	return sig, nil
}

// Verify authenticates a candidate against the pinned key and the last trusted
// document. Re-fetching the same revision is safe only for identical payloads.
func Verify(doc Document, key ed25519.PublicKey, previous *Document) error {
	if len(key) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 public key length")
	}
	body, err := canonical(doc.Payload)
	if err != nil {
		return err
	}
	sig, err := signature(doc.Signature)
	if err != nil {
		return err
	}
	if !ed25519.Verify(key, body, sig) {
		return errors.New("feed Ed25519 signature verification failed")
	}
	if previous != nil {
		if doc.Revision < previous.Revision {
			return fmt.Errorf("feed rollback from revision %d to %d refused", previous.Revision, doc.Revision)
		}
		if doc.Revision == previous.Revision {
			old, err := canonical(previous.Payload)
			if err != nil {
				return fmt.Errorf("invalid previous feed: %w", err)
			}
			if !bytes.Equal(old, body) {
				return fmt.Errorf("feed revision %d has different content", doc.Revision)
			}
		}
	}
	return nil
}

// Decode rejects aliases and repeated object keys to keep the signed fields
// unambiguous across JSON implementations. It does not establish trust.
func Decode(data []byte) (Document, error) {
	if len(data) > MaxBytes || !utf8.Valid(data) {
		return Document{}, errors.New("expected a UTF-8 feed no larger than 4 MiB")
	}
	var doc Document
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&doc) != nil || d.Decode(new(json.RawMessage)) != io.EOF {
		return Document{}, errors.New("expected one feed JSON document with known fields")
	}
	if err := CheckKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return Document{}, err
	}
	if _, err := signature(doc.Signature); err != nil {
		return Document{}, err
	}
	if _, err := canonical(doc.Payload); err != nil {
		return Document{}, err
	}
	return doc, nil
}

// CheckKeys rejects duplicate and noncanonical field names in one JSON value.
// Call it only after decoding a schema that already bounds the nesting depth.
func CheckKeys(d *json.Decoder) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] || strings.IndexFunc(name, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0 {
				return errors.New("feed contains duplicate or noncanonical field names")
			}
			seen[name] = true
			if err := CheckKeys(d); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for d.More() {
			if err := CheckKeys(d); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = d.Token()
	return err
}
