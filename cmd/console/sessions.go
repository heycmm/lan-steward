package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	cookieName  = "__Host-lan-steward"
	maxSessions = 32
	rememberFor = 30 * 24 * time.Hour
	sessionFor  = 12 * time.Hour
)

type sessions struct {
	mu      sync.Mutex
	dir     string
	cookie  http.Cookie
	key     [sha256.Size]byte
	expires map[string]int64
}

// Bind bearer tokens to the account so credential rotation invalidates old sessions.
func openSessions(dir, user string, hash []byte) (*sessions, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("cannot create session directory")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return nil, errors.New("session directory must not be writable by other users")
	}
	key := sha256.Sum256(append([]byte(user+"\x00"), hash...))
	s := &sessions{dir: dir, key: key, expires: make(map[string]int64),
		cookie: http.Cookie{Name: cookieName, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}}
	file := filepath.Join(dir, "sessions.json")
	info, err = os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.save(s.expires)
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 16384 {
		return nil, errors.New("expected private sessions.json with mode 0600")
	}
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &s.expires) != nil || s.expires == nil || len(s.expires) > maxSessions {
		return nil, errors.New("invalid session storage")
	}
	for digest := range s.expires {
		if b, err := hex.DecodeString(digest); err != nil || len(b) != sha256.Size {
			return nil, errors.New("invalid session digest")
		}
	}
	return s, s.prune(time.Now().Unix())
}

func (s *sessions) digest(token string) string {
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *sessions) save(next map[string]int64) error {
	f, err := os.CreateTemp(s.dir, ".session-")
	if err != nil {
		return errors.New("cannot create session snapshot")
	}
	err = errors.Join(json.NewEncoder(f).Encode(next), f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.dir, "sessions.json"))
	}
	if err != nil {
		return errors.Join(errors.New("cannot save sessions"), os.Remove(f.Name()))
	}
	s.expires = next
	return nil
}

func (s *sessions) prune(now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.expires)
	for id, expiry := range next {
		if expiry <= now {
			delete(next, id)
		}
	}
	if len(next) == len(s.expires) {
		return nil
	}
	return s.save(next)
}

func (s *sessions) expiry(token string, now int64) int64 {
	if token == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	expiry := s.expires[s.digest(token)]
	if expiry <= now {
		return 0
	}
	return expiry
}

func (s *sessions) revoke(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.digest(token)
	if _, ok := s.expires[id]; !ok {
		return nil
	}
	next := maps.Clone(s.expires)
	delete(next, id)
	return s.save(next)
}

func (s *sessions) issue(previous string, remember bool, now time.Time) (*http.Cookie, int64, error) {
	cookie := s.cookie
	cookie.Value = rand.Text()
	expiry := now.Add(sessionFor)
	if remember {
		expiry = now.Add(rememberFor)
		cookie.Expires = expiry.UTC()
		cookie.MaxAge = int(rememberFor / time.Second)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.expires)
	delete(next, s.digest(previous))
	var oldest string
	for id, until := range next {
		if until <= now.Unix() {
			delete(next, id)
			continue
		}
		if oldest == "" || until < next[oldest] {
			oldest = id
		}
	}
	if len(next) >= maxSessions {
		delete(next, oldest)
	}
	next[s.digest(cookie.Value)] = expiry.Unix()
	if err := s.save(next); err != nil {
		return nil, 0, err
	}
	return &cookie, expiry.Unix(), nil
}

// Bound both the work factor and the size of the per-address window.
type throttle struct {
	mu       sync.Mutex
	started  time.Time
	attempts map[netip.Addr]int
	total    int
	inflight int
}

func (t *throttle) acquire(ip netip.Addr, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started.IsZero() || now.Sub(t.started) >= time.Minute {
		t.started, t.attempts, t.total = now, make(map[netip.Addr]int), 0
	}
	if t.total >= 60 || t.attempts[ip] >= 6 || t.inflight >= 3 {
		return false
	}
	t.inflight++
	t.total++
	t.attempts[ip]++
	return true
}

func (t *throttle) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inflight--
}
