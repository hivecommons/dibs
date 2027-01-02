// Package agenttoken issues the durable credentials non-interactive Dibs
// clients use: the MCP endpoint called from Claude Code, Copilot CLI, Cursor,
// Gemini CLI and Codex, and the unattended `dibs ingest` pollers.
//
// Dibs itself has no login — identity comes from the hive hub — so before
// these tokens every agent credential was either a GitHub bearer token (which
// only works for hub-registered users and scopes far past Dibs) or the raw
// `hive_hub_user` browser session cookie, which stops working the moment the
// hub session ends (hivecommons/dibs#926). An agent token instead is minted
// once by a signed-in user, carries no other scope than acting as that user
// on the MCP surface, never expires, and is revoked by deleting it.
//
// Only a SHA-256 hash of each secret is persisted (agent-tokens.json, JSON
// file store with the same atomic temp+rename style as the other stores), so
// a leaked data file does not leak usable credentials. The plaintext secret
// is shown exactly once, in the creation response.
package agenttoken

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/dibs/pkg/fsutil"
)

// TokenPrefix marks a bearer credential Dibs issued itself. The MCP endpoint
// checks it before consulting the hub, so a Dibs secret is never forwarded
// anywhere else, and a hub session value (which never carries the prefix)
// still takes the existing hub path.
const TokenPrefix = "dibs_"

// MaxPerOwner caps one user's active (not revoked) tokens; creating past the
// cap fails until one is revoked.
const MaxPerOwner = 10

// MaxNameLen bounds the label a user gives a token.
const MaxNameLen = 64

// ErrUnverified means the secret is not a known, active agent token.
var ErrUnverified = errors.New("agenttoken: not a valid agent token")

// ErrTooMany means the owner already holds MaxPerOwner active tokens.
var ErrTooMany = errors.New("agenttoken: token limit reached")

// ValidationError is a caller-fixable input problem (bad owner or name).
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return "agenttoken: " + e.Msg }

// lastUsedInterval throttles how often Verify persists a LastUsed bump, so a
// busy MCP client does not rewrite the store file on every call.
const lastUsedInterval = time.Hour

// Token is one issued agent credential record. The plaintext secret exists
// only in Store.Create's return value; the store keeps Hash.
type Token struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Owner     string     `json:"owner"` // identity key the token acts as
	Hash      string     `json:"hash"`  // sha256 hex of the secret
	CreatedAt time.Time  `json:"createdAt"`
	LastUsed  time.Time  `json:"lastUsed,omitempty"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
}

// Store is a mutex-guarded JSON file store at dir/agent-tokens.json.
type Store struct {
	mu     sync.RWMutex
	path   string
	byID   map[string]*Token
	byHash map[string]*Token // secret hash -> token, active tokens only
}

// New opens (creating if needed) an agent-token store under dir.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("agenttoken: creating data dir: %w", err)
	}
	s := &Store{
		path:   filepath.Join(dir, "agent-tokens.json"),
		byID:   map[string]*Token{},
		byHash: map[string]*Token{},
	}
	raw, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// fresh store
	case err != nil:
		return nil, fmt.Errorf("agenttoken: reading agent-tokens.json: %w", err)
	default:
		var all []Token
		if err := json.Unmarshal(raw, &all); err != nil {
			return nil, fmt.Errorf("agenttoken: corrupt agent-tokens.json: %w", err)
		}
		for i := range all {
			t := &all[i]
			s.byID[t.ID] = t
			if t.RevokedAt == nil {
				s.byHash[t.Hash] = t
			}
		}
	}
	return s, nil
}

func newID() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("agenttoken: generating id: %w", err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

// newSecret returns a fresh unguessable secret: TokenPrefix plus 32 random
// bytes, base64url-encoded (43 characters).
func newSecret() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("agenttoken: generating secret: %w", err)
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Store) persistLocked() error {
	all := make([]Token, 0, len(s.byID))
	for _, t := range s.byID {
		all = append(all, *t)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	if err := fsutil.AtomicWriteJSON(s.path, all); err != nil {
		return fmt.Errorf("agenttoken: %w", err)
	}
	return nil
}

// Create mints a new token for owner labeled name. It returns the stored
// record and the plaintext secret, which is shown to the user once and never
// persisted. Fails with ErrTooMany when owner already holds MaxPerOwner
// active tokens. Revoked records are retained for the listing (and pruned,
// oldest first, past twice the cap) so the file stays bounded.
func (s *Store) Create(owner, name string) (Token, string, error) {
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	if owner == "" {
		return Token{}, "", &ValidationError{"owner is required"}
	}
	if name == "" {
		return Token{}, "", &ValidationError{"name is required"}
	}
	if len(name) > MaxNameLen {
		return Token{}, "", &ValidationError{fmt.Sprintf("name exceeds %d characters", MaxNameLen)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if countActiveLocked(s.byID, owner) >= MaxPerOwner {
		return Token{}, "", ErrTooMany
	}
	id, err := newID()
	if err != nil {
		return Token{}, "", err
	}
	for s.byID[id] != nil { // astronomically unlikely, but IDs must be unique
		if id, err = newID(); err != nil {
			return Token{}, "", err
		}
	}
	secret, err := newSecret()
	if err != nil {
		return Token{}, "", err
	}
	added := &Token{
		ID: id, Name: name, Owner: owner,
		Hash: hashSecret(secret), CreatedAt: time.Now().UTC(),
	}
	var pruned []*Token
	if total := countOwnedLocked(s.byID, owner); total >= 2*MaxPerOwner {
		pruned = pruneRevokedLocked(s.byID, owner, total-(2*MaxPerOwner-1))
	}
	s.byID[id] = added
	s.byHash[added.Hash] = added
	if err := s.persistLocked(); err != nil {
		delete(s.byID, id)
		delete(s.byHash, added.Hash)
		for _, t := range pruned {
			s.byID[t.ID] = t
		}
		return Token{}, "", err
	}
	return *added, secret, nil
}

func countActiveLocked(byID map[string]*Token, owner string) int {
	n := 0
	for _, t := range byID {
		if strings.EqualFold(t.Owner, owner) && t.RevokedAt == nil {
			n++
		}
	}
	return n
}

func countOwnedLocked(byID map[string]*Token, owner string) int {
	n := 0
	for _, t := range byID {
		if strings.EqualFold(t.Owner, owner) {
			n++
		}
	}
	return n
}

// pruneRevokedLocked deletes the owner's oldest revoked records (returning
// what it deleted, so a failed persist can restore them).
func pruneRevokedLocked(byID map[string]*Token, owner string, n int) []*Token {
	var revoked []*Token
	for _, t := range byID {
		if strings.EqualFold(t.Owner, owner) && t.RevokedAt != nil {
			revoked = append(revoked, t)
		}
	}
	sort.Slice(revoked, func(i, j int) bool { return revoked[i].RevokedAt.Before(*revoked[j].RevokedAt) })
	if n > len(revoked) {
		n = len(revoked)
	}
	for _, t := range revoked[:n] {
		delete(byID, t.ID)
	}
	return revoked[:n]
}

// ListByOwner returns the owner's tokens, newest first, revoked ones last.
func (s *Store) ListByOwner(owner string) []Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Token{}
	for _, t := range s.byID {
		if !strings.EqualFold(t.Owner, owner) {
			continue
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		iRevoked, jRevoked := out[i].RevokedAt != nil, out[j].RevokedAt != nil
		if iRevoked != jRevoked {
			return jRevoked // active tokens sort before revoked ones
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Revoke marks one of the owner's tokens revoked. It reports whether a token
// was found (and owned); revoking an already-revoked token is a no-op that
// still reports true, so a repeated DELETE is idempotent.
func (s *Store) Revoke(owner, id string) (bool, error) {
	return s.revoke(id, func(t *Token) bool { return strings.EqualFold(t.Owner, owner) })
}

// RevokeAny revokes a token whoever owns it, for an admin cutting off a
// leaked token or a person who lost hub access (agent tokens are verified
// without the hub, so they outlive hub membership). Same found/idempotent
// contract as Revoke.
func (s *Store) RevokeAny(id string) (bool, error) {
	return s.revoke(id, func(*Token) bool { return true })
}

func (s *Store) revoke(id string, allowed func(*Token) bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byID[id]
	if !ok || !allowed(t) {
		return false, nil
	}
	if t.RevokedAt != nil {
		return true, nil
	}
	now := time.Now().UTC()
	t.RevokedAt = &now
	delete(s.byHash, t.Hash)
	if err := s.persistLocked(); err != nil {
		t.RevokedAt = nil
		s.byHash[t.Hash] = t
		return false, err
	}
	return true, nil
}

// Verify resolves a bearer secret to its owner. Unknown, revoked or
// malformed secrets fail with ErrUnverified; the caller decides how that
// maps to an HTTP or tool error. A successful verification bumps LastUsed at
// most once per lastUsedInterval, best-effort: a failed persist is logged
// and never fails authentication, because the credential itself is valid.
func (s *Store) Verify(secret string) (string, error) {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return "", ErrUnverified
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.byHash[hashSecret(secret)]
	if !ok {
		return "", ErrUnverified
	}
	now := time.Now().UTC()
	if now.Sub(t.LastUsed) > lastUsedInterval {
		last := t.LastUsed
		t.LastUsed = now
		if err := s.persistLocked(); err != nil {
			// Best-effort: the credential is valid; only the bookkeeping
			// write failed. Roll the timestamp back so the next call
			// retries rather than waiting out the interval on a value
			// disk never accepted.
			t.LastUsed = last
			slog.Warn("agenttoken persisting lastUsed failed", "err", err)
		}
	}
	return t.Owner, nil
}
