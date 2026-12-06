package cluster

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/apierr"
)

const (
	joinTokenPrefix = "sbj_"
	JoinTokenTTL    = 24 * time.Hour
)

type Node struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type join struct {
	NodeID    string    `json:"node_id"`
	Hash      string    `json:"hash"`
	ExpiresAt time.Time `json:"expires_at"`
}

type storeData struct {
	Nodes []Node `json:"nodes"`
	Joins []join `json:"joins"`
}

type store struct {
	path string
	mu   sync.Mutex
	data storeData
}

func openStore(path string) (*store, error) {
	s := &store{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// 呼び出し側でmu取得済み
func (s *store) save() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

var nodeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func ValidateNodeName(name string) error {
	if !nodeNamePattern.MatchString(name) {
		return fmt.Errorf("node name must be 1-32 lowercase letters, digits, '.', '_' or '-' starting with a letter or digit: %w", apierr.ErrInvalid)
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *store) nodes() []Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.data.Nodes)
}

func (s *store) add(name string, now time.Time) (Node, error) {
	if err := ValidateNodeName(name); err != nil {
		return Node{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.data.Nodes {
		if n.Name == name {
			return Node{}, fmt.Errorf("node %q already exists: %w", name, apierr.ErrConflict)
		}
	}
	n := Node{ID: "node-" + randomHex(4), Name: name, CreatedAt: now.UTC()}
	s.data.Nodes = append(s.data.Nodes, n)
	return n, s.save()
}

func (s *store) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.data.Nodes, func(n Node) bool { return n.ID == id })
	if i < 0 {
		return apierr.ErrNotFound
	}
	s.data.Nodes = slices.Delete(s.data.Nodes, i, i+1)
	s.data.Joins = slices.DeleteFunc(s.data.Joins, func(j join) bool { return j.NodeID == id })
	return s.save()
}

// 既存の参加用トークンは無効化, 形式: sbj_<秘密値>.<CAハッシュ>
func (s *store) issueJoin(id, caHash string, now time.Time) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.data.Nodes, func(n Node) bool { return n.ID == id }) {
		return "", time.Time{}, apierr.ErrNotFound
	}
	b := make([]byte, 24)
	rand.Read(b)
	secret := base64.RawURLEncoding.EncodeToString(b)
	exp := now.Add(JoinTokenTTL).UTC()
	s.data.Joins = slices.DeleteFunc(s.data.Joins, func(j join) bool { return j.NodeID == id || now.After(j.ExpiresAt) })
	s.data.Joins = append(s.data.Joins, join{NodeID: id, Hash: hashSecret(secret), ExpiresAt: exp})
	return joinTokenPrefix + secret + "." + caHash, exp, s.save()
}

// 成功時はトークン消費
func (s *store) consumeJoin(token string, now time.Time) (Node, error) {
	rest, ok := strings.CutPrefix(token, joinTokenPrefix)
	secret, _, ok2 := strings.Cut(rest, ".")
	invalid := errors.New("join token is invalid or expired")
	if !ok || !ok2 || secret == "" {
		return Node{}, invalid
	}
	h := hashSecret(secret)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.data.Joins, func(j join) bool {
		return subtle.ConstantTimeCompare([]byte(j.Hash), []byte(h)) == 1
	})
	if i < 0 || now.After(s.data.Joins[i].ExpiresAt) {
		return Node{}, invalid
	}
	id := s.data.Joins[i].NodeID
	s.data.Joins = slices.Delete(s.data.Joins, i, i+1)
	n := slices.IndexFunc(s.data.Nodes, func(n Node) bool { return n.ID == id })
	if n < 0 {
		return Node{}, invalid
	}
	return s.data.Nodes[n], s.save()
}
