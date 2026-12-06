package hmc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

// Key sources recorded in KeyRecord.Source.
const (
	SourceBuild  = "build"
	SourcePasted = "pasted"
)

// MaxNodes bounds the node index of a key file.
const MaxNodes = 100

// ErrNoStoredKey is returned by Get and Info when the node has no key file.
var ErrNoStoredKey = errors.New("hmc: no stored key for this node")

// KeyRecord is what the store knows about a key, without the key itself.
type KeyRecord struct {
	Source    string    `json:"source"`
	Last4     string    `json:"last4"`
	Scopes    []string  `json:"scopes,omitempty"`
	SavedAt   time.Time `json:"saved_at"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
}

// keyFile is the on-disk form: the record plus the sealed key.
type keyFile struct {
	KeyRecord
	Sealed string `json:"sealed"`
}

// KeyStore keeps one sealed key per deployment node, in
// <dir>/<deploy-id>/<n>.json. The key is sealed with the deploy ID and the
// node index as context, so a file moved to another node does not open.
type KeyStore struct {
	dir string
	box *secretbox.Box
	mu  sync.Mutex
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// NewKeyStore opens (and creates, mode 0700) the store directory.
func NewKeyStore(dir string, box *secretbox.Box) (*KeyStore, error) {
	if box == nil {
		return nil, errors.New("hmc: key store needs a secret box")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("hmc: key store: %w", err)
	}
	return &KeyStore{dir: dir, box: box}, nil
}

// Last4 returns the last four characters of a key, for display.
func Last4(key string) string {
	if len(key) <= 4 {
		return key
	}
	return key[len(key)-4:]
}

func aad(deployID string, n int) string { return deployID + "|" + strconv.Itoa(n) }

// path checks the deploy ID and node index and returns the file path.
func (s *KeyStore) path(deployID string, n int) (string, error) {
	if !uuidRe.MatchString(deployID) {
		return "", fmt.Errorf("hmc: invalid deployment id %q", deployID)
	}
	if n < 0 || n >= MaxNodes {
		return "", fmt.Errorf("hmc: invalid node index %d", n)
	}
	p := filepath.Join(s.dir, deployID, strconv.Itoa(n)+".json")
	rel, err := filepath.Rel(s.dir, p)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("hmc: key path outside the store")
	}
	return p, nil
}

// Put seals and saves the key of one node, replacing any previous one.
func (s *KeyStore) Put(deployID string, n int, rec KeyRecord, key string) error {
	p, err := s.path(deployID, n)
	if err != nil {
		return err
	}
	sealed, err := s.box.Seal(key, aad(deployID, n))
	if err != nil {
		return err
	}
	rec.Last4 = Last4(key)
	if rec.SavedAt.IsZero() {
		rec.SavedAt = time.Now().UTC()
	}
	data, err := json.MarshalIndent(keyFile{KeyRecord: rec, Sealed: sealed}, "", "  ")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".key-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmpName, 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmpName, p)
	}
	if werr != nil {
		_ = os.Remove(tmpName)
	}
	return werr
}

func (s *KeyStore) read(deployID string, n int) (keyFile, error) {
	var kf keyFile
	p, err := s.path(deployID, n)
	if err != nil {
		return kf, err
	}
	s.mu.Lock()
	data, err := os.ReadFile(p)
	s.mu.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		return kf, ErrNoStoredKey
	}
	if err != nil {
		return kf, err
	}
	if err := json.Unmarshal(data, &kf); err != nil {
		return kf, fmt.Errorf("hmc: key file: %w", err)
	}
	return kf, nil
}

// Get returns the record and the unsealed key of one node.
func (s *KeyStore) Get(deployID string, n int) (KeyRecord, string, error) {
	kf, err := s.read(deployID, n)
	if err != nil {
		return KeyRecord{}, "", err
	}
	key, err := s.box.Unseal(kf.Sealed, aad(deployID, n))
	if err != nil {
		return KeyRecord{}, "", err
	}
	return kf.KeyRecord, key, nil
}

// Info returns the record of one node without unsealing the key.
func (s *KeyStore) Info(deployID string, n int) (KeyRecord, error) {
	kf, err := s.read(deployID, n)
	return kf.KeyRecord, err
}

// Delete removes the key of one node. A missing file is not an error.
func (s *KeyStore) Delete(deployID string, n int) error {
	p, err := s.path(deployID, n)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(filepath.Dir(p))
	if err == nil && len(entries) == 0 {
		_ = os.Remove(filepath.Dir(p))
	}
	return nil
}

// Sweep removes the folders of deployments that keep reports as gone. Only
// UUID-named folders are considered; anything else is left alone.
func (s *KeyStore) Sweep(keep func(deployID string) bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !uuidRe.MatchString(e.Name()) || keep(e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(s.dir, e.Name())); err != nil {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}
