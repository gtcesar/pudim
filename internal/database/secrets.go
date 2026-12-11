package database

import (
	"errors"
	"fmt"
	"sync"

	"github.com/gtcesar/pudim/internal/product"
	"github.com/zalando/go-keyring"
)

// Secrets is where passwords are kept. The key says whose it is; see
// Store.secretKey.
type Secrets interface {
	// Get returns "" and no error for a secret that was never set.
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
	// Lasting says whether what is set is still there the next time the
	// program runs.
	Lasting() bool
}

// SystemSecrets keeps them in the operating system's credential store:
// the Keychain on macOS, the Secret Service on Linux, the Credential
// Manager on Windows. On macOS it goes through /usr/bin/security, so a
// value is for a moment an argument of that command, visible to the same
// user's other processes; that is how the library works.
type SystemSecrets struct{}

func (SystemSecrets) Get(key string) (string, error) {
	v, err := keyring.Get(product.AppID, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (SystemSecrets) Set(key, value string) error {
	if err := keyring.Set(product.AppID, key, value); err != nil {
		return fmt.Errorf("database: the system's credential store did not take the password: %w", err)
	}
	return nil
}

func (SystemSecrets) Delete(key string) error {
	if err := keyring.Delete(product.AppID, key); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

func (SystemSecrets) Lasting() bool { return true }

// MemorySecrets keeps them while the program runs and nowhere else. It
// is what a machine with no credential store gets: asking again is
// better than a password in a file.
type MemorySecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (m *MemorySecrets) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.values[key], nil
}

func (m *MemorySecrets) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.values == nil {
		m.values = map[string]string{}
	}
	m.values[key] = value
	return nil
}

func (m *MemorySecrets) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, key)
	return nil
}

func (*MemorySecrets) Lasting() bool { return false }

// probeKey is read once to learn whether the credential store answers.
const probeKey = "db/probe"

// DefaultSecrets is the system's store when it answers, and memory when
// it does not (a Linux session with no Secret Service, for one).
func DefaultSecrets() Secrets {
	if _, err := (SystemSecrets{}).Get(probeKey); err != nil {
		return &MemorySecrets{}
	}
	return SystemSecrets{}
}
