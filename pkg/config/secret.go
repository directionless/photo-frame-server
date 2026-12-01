package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Secret is a config field that holds a secret: either the value itself, or
// a ref, {secret: NAME}, naming a file in the secrets directory. Load reads
// refs, so after Load, Value is set either way.
type Secret struct {
	Key   string // the ref's NAME; empty for a plain value
	Value string
}

// UnmarshalYAML accepts a scalar (the value) or a one-key mapping {secret: NAME}.
func (s *Secret) UnmarshalYAML(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.ScalarNode && n.Tag == "!!null":
		return nil
	case n.Kind == yaml.ScalarNode:
		s.Value = n.Value
		return nil
	case n.Kind == yaml.MappingNode && len(n.Content) == 2 && n.Content[0].Value == "secret":
		name := n.Content[1]
		if name.Kind == yaml.ScalarNode && name.Tag == "!!str" && name.Value != "" {
			s.Key = name.Value
			return nil
		}
		if name.Kind == yaml.ScalarNode && name.Tag != "!!null" {
			return fmt.Errorf("line %d: {secret: NAME} needs NAME as a string; quote it", n.Line)
		}
	}
	return fmt.Errorf("line %d: must be a value or {secret: NAME}", n.Line)
}

var secretName = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// ReadSecret reads the secret key from dir: the file dir/key, trimmed of
// surrounding whitespace. Its errors name the key, never the contents.
func ReadSecret(dir, key string) (string, error) {
	if !secretName.MatchString(key) || key == "." || key == ".." {
		return "", fmt.Errorf("invalid secret name %q: use letters, digits, '-', '_' and '.'", key)
	}
	b, err := os.ReadFile(filepath.Join(dir, key))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("secret %s: not found in %s", key, dir)
	}
	if err != nil {
		return "", fmt.Errorf("secret %s: %w", key, err)
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("secret %s: empty in %s", key, dir)
	}
	return v, nil
}

// resolve sets s.Value from the secrets directory if s is a ref, and records
// the ref in c. field names s in errors.
func (c *Config) resolve(s *Secret, field string) error {
	if s.Key == "" {
		return nil
	}
	if c.secretsDir == "" {
		return fmt.Errorf("%s: secret %s: no -secrets-dir to read it from", field, s.Key)
	}
	v, err := ReadSecret(c.secretsDir, s.Key)
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	s.Value = v
	if c.refs == nil {
		c.refs = map[string]string{}
	}
	c.refs[s.Key] = v
	return nil
}

// resolveFrame reads every ref in f.
func (c *Config) resolveFrame(name string, f *Frame) error {
	pre := "frames." + name
	if err := c.resolve(&f.Token, pre+".token"); err != nil {
		return err
	}
	for i := range f.Photos {
		if err := c.resolve(&f.Photos[i].ICloud, fmt.Sprintf("%s.photos[%d].icloud", pre, i)); err != nil {
			return err
		}
	}
	for i := range f.Calendars {
		if err := c.resolve(&f.Calendars[i], fmt.Sprintf("%s.calendars[%d]", pre, i)); err != nil {
			return err
		}
	}
	return nil
}

// SecretRefs is each secret the config refers to, by name, with the value
// Load read. Empty when the config has no refs.
func (c *Config) SecretRefs() map[string]string { return maps.Clone(c.refs) }

// ChangedSecrets re-reads each secret the config refers to and returns the
// sorted names of those whose value differs from Load's, or that can't be
// read any more. Nil when none changed or there are no refs.
func (c *Config) ChangedSecrets() []string {
	var changed []string
	for k, old := range c.refs {
		if v, err := ReadSecret(c.secretsDir, k); err != nil || v != old {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed
}
