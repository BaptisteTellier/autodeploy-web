package deploy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

// Connection kinds. Hypervisor and Veeam connections share one name space.
const (
	ConnHypervisor = "hypervisor"
	ConnVeeam      = "veeam"
)

// ConnSecret describes one secret field of a connection: the deploy-form key
// of the password and the keys of the host and user it is bound to.
type ConnSecret struct {
	Key, HostKey, UserKey string
}

// connSpec is the allow-list of one provider: the non-secret deploy-form keys
// a connection records (identity only, not the placement on the host), its
// check boxes, and its secrets.
type connSpec struct {
	Kind    string
	Fields  []string
	Checks  []string
	Secrets []ConnSecret
}

var connSpecs = map[string]connSpec{
	"proxmox": {ConnHypervisor, []string{"pve_url", "pve_user", "pve_token_id"}, []string{"pve_insecure"},
		[]ConnSecret{{"pve_password", "pve_url", "pve_user"}, {"pve_token_secret", "pve_url", "pve_token_id"}}},
	"vsphere": {ConnHypervisor, []string{"vs_url", "vs_user"}, []string{"vs_insecure"},
		[]ConnSecret{{"vs_password", "vs_url", "vs_user"}}},
	"hyperv": {ConnHypervisor, []string{"hv_host", "hv_port", "hv_user"}, []string{"hv_insecure", "hv_https"},
		[]ConnSecret{{"hv_password", "hv_host", "hv_user"}}},
	"nutanix": {ConnHypervisor, []string{"nx_endpoint", "nx_port", "nx_user"}, []string{"nx_insecure"},
		[]ConnSecret{{"nx_password", "nx_endpoint", "nx_user"}}},
	"xcpng": {ConnHypervisor, []string{"xen_host", "xen_user"}, []string{"xen_insecure"},
		[]ConnSecret{{"xen_password", "xen_host", "xen_user"}}},
	"workstation": {ConnHypervisor, []string{"ws_host", "ws_port", "ws_user"}, []string{"ws_https", "ws_insecure"},
		[]ConnSecret{{"ws_password", "ws_host", "ws_user"}}},
	"vbr": {ConnVeeam, []string{"target_address", "target_port", "target_user"}, []string{"target_insecure"},
		[]ConnSecret{{"target_password", "target_address", "target_user"}}},
}

// ConnFields returns the allow-listed field keys, check keys and secrets of a
// provider ("vbr" for a Veeam connection); ok is false for an unknown one.
func ConnFields(provider string) (fields, checks []string, secrets []ConnSecret, ok bool) {
	sp, ok := connSpecs[provider]
	return sp.Fields, sp.Checks, sp.Secrets, ok
}

// Connection is a saved hypervisor or Veeam connection. Secret holds sealed
// values (secretbox), never clear text.
type Connection struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Provider   string            `json:"provider"`
	Fields     map[string]string `json:"fields"`
	Checks     map[string]bool   `json:"checks,omitempty"`
	Secret     map[string]string `json:"secret,omitempty"`
	LastTest   time.Time         `json:"last_test,omitempty"`
	LastTestOK bool              `json:"last_test_ok,omitempty"`
}

// ConnectionInfo is what List returns: the connection without its sealed
// values, plus the secret keys that have one.
type ConnectionInfo struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Provider   string            `json:"provider"`
	Fields     map[string]string `json:"fields"`
	Checks     map[string]bool   `json:"checks,omitempty"`
	Saved      []string          `json:"saved,omitempty"`
	LastTest   time.Time         `json:"last_test,omitempty"`
	LastTestOK bool              `json:"last_test_ok,omitempty"`
}

// ErrNoSecretStore is returned when a password must be saved but the key file
// could not be opened at start-up.
var ErrNoSecretStore = errors.New("saved passwords are not available (the secrets key could not be opened)")

// ConnectionStore persists connections, one 0600 JSON file each, written
// atomically like PresetStore.
type ConnectionStore struct {
	dir string
	box *secretbox.Box
	mu  sync.Mutex
}

// NewConnectionStore returns a store rooted at dir (created if absent). box
// may be nil: connections then save without passwords.
func NewConnectionStore(dir string, box *secretbox.Box) *ConnectionStore {
	_ = os.MkdirAll(dir, 0o700)
	return &ConnectionStore{dir: dir, box: box}
}

// CanSavePasswords reports whether passwords can be saved.
func (s *ConnectionStore) CanSavePasswords() bool { return s != nil && s.box != nil }

func (s *ConnectionStore) path(name string) (string, error) {
	if !config.ValidName.MatchString(name) {
		return "", errors.New("invalid connection name (allowed: letters, digits, space, dash, dot, underscore, up to 64 characters)")
	}
	return filepath.Join(s.dir, name+".json"), nil
}

func (s *ConnectionStore) read(name string) (Connection, error) {
	p, err := s.path(name)
	if err != nil {
		return Connection{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Connection{}, err
	}
	var c Connection
	if err := json.Unmarshal(b, &c); err != nil {
		return Connection{}, fmt.Errorf("parse connection %s: %w", name, err)
	}
	return c, nil
}

func (s *ConnectionStore) write(c Connection) error {
	p, err := s.path(c.Name)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func connInfo(c Connection) ConnectionInfo {
	ci := ConnectionInfo{Name: c.Name, Kind: c.Kind, Provider: c.Provider, Fields: c.Fields, Checks: c.Checks,
		LastTest: c.LastTest, LastTestOK: c.LastTestOK}
	for k, v := range c.Secret {
		if v != "" {
			ci.Saved = append(ci.Saved, k)
		}
	}
	sort.Strings(ci.Saved)
	return ci
}

// List returns every connection, sorted by name, without sealed values.
func (s *ConnectionStore) List() ([]ConnectionInfo, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []ConnectionInfo
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		c, err := s.read(strings.TrimSuffix(e.Name(), ".json"))
		if err != nil {
			continue
		}
		out = append(out, connInfo(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Get returns one connection without its sealed values.
func (s *ConnectionStore) Get(name string) (ConnectionInfo, error) {
	c, err := s.read(name)
	if err != nil {
		return ConnectionInfo{}, err
	}
	return connInfo(c), nil
}

func connAAD(provider, key, host, user string) string {
	return provider + "\x00" + key + "\x00" + host + "\x00" + user
}

// Save writes a connection from deploy-form values: only the provider's
// allow-listed fields and checks are kept. plain holds the secrets to save;
// an empty or missing one keeps the value already saved, as long as the host
// and user it is bound to did not change.
func (s *ConnectionStore) Save(name, provider string, fields map[string]string, checks map[string]bool, plain map[string]string) error {
	sp, ok := connSpecs[provider]
	if !ok {
		return fmt.Errorf("unknown provider %q", provider)
	}
	if _, err := s.path(name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c := Connection{Name: name, Kind: sp.Kind, Provider: provider, Fields: map[string]string{}, Checks: map[string]bool{}, Secret: map[string]string{}}
	for _, k := range sp.Fields {
		if v := strings.TrimSpace(fields[k]); v != "" {
			c.Fields[k] = v
		}
	}
	for _, k := range sp.Checks {
		c.Checks[k] = checks[k]
	}
	if old, err := s.read(name); err == nil && old.Provider == provider {
		for _, sec := range sp.Secrets {
			if old.Secret[sec.Key] != "" && old.Fields[sec.HostKey] == c.Fields[sec.HostKey] && old.Fields[sec.UserKey] == c.Fields[sec.UserKey] {
				c.Secret[sec.Key] = old.Secret[sec.Key]
			}
		}
		if old.Fields[sp.Fields[0]] == c.Fields[sp.Fields[0]] {
			c.LastTest, c.LastTestOK = old.LastTest, old.LastTestOK
		}
	}
	for _, sec := range sp.Secrets {
		v := plain[sec.Key]
		if v == "" {
			continue
		}
		if s.box == nil {
			return ErrNoSecretStore
		}
		sealed, err := s.box.Seal(v, connAAD(provider, sec.Key, c.Fields[sec.HostKey], c.Fields[sec.UserKey]))
		if err != nil {
			return err
		}
		c.Secret[sec.Key] = sealed
	}
	return s.write(c)
}

// Secret unseals one saved secret, bound to the host and user given by the
// caller (the values of the request, never the connection's own): another
// host or user gives secretbox.ErrMismatch.
func (s *ConnectionStore) Secret(name, key, host, user string) (string, error) {
	c, err := s.read(name)
	if err != nil {
		return "", err
	}
	sealed := c.Secret[key]
	if sealed == "" {
		return "", os.ErrNotExist
	}
	if s.box == nil {
		return "", ErrNoSecretStore
	}
	return s.box.Unseal(sealed, connAAD(c.Provider, key, host, user))
}

// ForgetSecrets removes the saved passwords of a connection.
func (s *ConnectionStore) ForgetSecrets(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.read(name)
	if err != nil {
		return err
	}
	c.Secret = nil
	return s.write(c)
}

// RecordTest stores the result of a connection test.
func (s *ConnectionStore) RecordTest(name string, ok bool, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.read(name)
	if err != nil {
		return err
	}
	c.LastTest, c.LastTestOK = at, ok
	return s.write(c)
}

// Delete removes a connection.
func (s *ConnectionStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.path(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}
