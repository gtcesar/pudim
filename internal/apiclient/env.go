package apiclient

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gtcesar/pudim/internal/workspace"
)

func (s *Store) envPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		return "", fmt.Errorf("apiclient: an environment name cannot contain a slash")
	}
	if err := CheckID(name); err != nil {
		return "", err
	}
	return filepath.Join(s.base(), "environments", name+".json"), nil
}

// Environments lists the project's environments by name. Secret values
// are not part of what it returns.
func (s *Store) Environments() ([]Environment, error) {
	entries, err := os.ReadDir(filepath.Join(s.base(), "environments"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Environment
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		if env, err := s.Environment(name); err == nil {
			out = append(out, env)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Environment reads one environment, without the values of its secrets.
func (s *Store) Environment(name string) (Environment, error) {
	var env Environment
	path, err := s.envPath(name)
	if err != nil {
		return env, err
	}
	if err := readJSON(path, &env); err != nil {
		if errors.Is(err, ErrNotFound) {
			return env, fmt.Errorf("apiclient: no environment %q: %w", name, ErrNotFound)
		}
		return env, err
	}
	// The file's name is the environment's: a copy renamed by hand
	// should not answer to its old name.
	env.Name = name
	return env, nil
}

// SaveEnvironment writes an environment's shared file.
func (s *Store) SaveEnvironment(env Environment) error {
	path, err := s.envPath(env.Name)
	if err != nil {
		return err
	}
	sort.Strings(env.Secrets)
	return writeJSON(path, env)
}

// DeleteEnvironment removes an environment and the secret values this
// machine holds for it.
func (s *Store) DeleteEnvironment(name string) error {
	path, err := s.envPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("apiclient: no environment %q: %w", name, ErrNotFound)
		}
		return err
	}
	all, err := s.loadSecrets()
	if err != nil {
		return err
	}
	if _, ok := all[name]; !ok {
		return nil
	}
	delete(all, name)
	return s.saveSecrets(all)
}

// secretsFile maps environment name to variable name to value. It lives
// in .pudim/local, which carries its own .gitignore, and is readable by
// the user only. It is a plain file, not the system keychain: anything
// that runs as the user can read it.
type secretsFile map[string]map[string]string

func (s *Store) secretsPath() (string, error) {
	dir, err := workspace.LocalDir(s.root)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "api-secrets.json"), nil
}

func (s *Store) loadSecrets() (secretsFile, error) {
	all := secretsFile{}
	// Read without creating .pudim/local for a project that has no
	// secrets: looking at a project should not write to it.
	path := filepath.Join(filepath.Dir(s.base()), "local", "api-secrets.json")
	if err := readJSON(path, &all); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return all, nil
}

func (s *Store) saveSecrets(all secretsFile) error {
	path, err := s.secretsPath()
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		// Created empty and private first: WriteFile keeps the mode of
		// the file it replaces, so the values never sit in a file
		// others can read.
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			return err
		}
	} else if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return writeJSON(path, all)
}

// SetSecret stores a secret's value on this machine and lists its name in
// the environment's shared file, so that a colleague sees that the
// variable exists and has to be filled in.
func (s *Store) SetSecret(envName, name, value string) error {
	if err := checkVarName(name); err != nil {
		return err
	}
	env, err := s.Environment(envName)
	if err != nil {
		return err
	}
	if _, plain := env.Variables[name]; plain {
		return fmt.Errorf("apiclient: %q is already a plain variable of %s; remove it there first", name, envName)
	}
	all, err := s.loadSecrets()
	if err != nil {
		return err
	}
	if all[envName] == nil {
		all[envName] = map[string]string{}
	}
	all[envName][name] = value
	if err := s.saveSecrets(all); err != nil {
		return err
	}
	for _, have := range env.Secrets {
		if have == name {
			return nil
		}
	}
	env.Secrets = append(env.Secrets, name)
	return s.SaveEnvironment(env)
}

// RemoveSecret forgets a secret: its value here and its name in the
// shared file.
func (s *Store) RemoveSecret(envName, name string) error {
	env, err := s.Environment(envName)
	if err != nil {
		return err
	}
	all, err := s.loadSecrets()
	if err != nil {
		return err
	}
	if _, ok := all[envName][name]; ok {
		delete(all[envName], name)
		if err := s.saveSecrets(all); err != nil {
			return err
		}
	}
	kept := env.Secrets[:0]
	for _, have := range env.Secrets {
		if have != name {
			kept = append(kept, have)
		}
	}
	env.Secrets = kept
	return s.SaveEnvironment(env)
}

// SecretsSet reports, for each secret an environment declares, whether
// this machine has a value for it. The values themselves are not
// returned: nothing outside this package needs them.
func (s *Store) SecretsSet(envName string) (map[string]bool, error) {
	env, err := s.Environment(envName)
	if err != nil {
		return nil, err
	}
	all, err := s.loadSecrets()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, name := range env.Secrets {
		_, ok := all[envName][name]
		out[name] = ok
	}
	return out, nil
}
