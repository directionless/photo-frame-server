package config

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const calURL = "https://calendar.google.com/calendar/ical/replace-me/private-replace-me/basic.ics"

const withRefs = `
frames:
  den:
    type: esp32-photoframe
    device: reterminal-e1002
    token: {secret: TOK}
    timezone: America/New_York
    photo_schedule: ["0 * *"]
    photos:
      - directory: /p
      - icloud: {secret: ALBUM}
    calendars:
      - {secret: CAL}
`

// secretsDir writes each key's file into a new directory.
func secretsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func refFiles() map[string]string {
	return map[string]string{
		"TOK":   "abc\n",
		"CAL":   calURL,
		"ALBUM": "https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn\n",
	}
}

func TestLoadSecretRefs(t *testing.T) {
	c, err := Load(write(t, withRefs), secretsDir(t, refFiles()))
	if err != nil {
		t.Fatal(err)
	}
	f := c.Frames["den"]
	if f.Token.Value != "abc" {
		t.Errorf("Token = %q", f.Token.Value)
	}
	if got := f.CalendarURLs(); !slices.Equal(got, []string{calURL}) {
		t.Errorf("CalendarURLs = %q", got)
	}
	if got := f.Photos[1].ICloudToken(); got != "B0aGWZuqDGy2Jn" {
		t.Errorf("ICloudToken = %q", got)
	}
	want := map[string]string{
		"TOK":   "abc",
		"CAL":   calURL,
		"ALBUM": "https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn",
	}
	if got := c.SecretRefs(); !maps.Equal(got, want) {
		t.Errorf("SecretRefs = %q, want %q", got, want)
	}
}

func TestLoadPlainValuesNeedNoSecretsDir(t *testing.T) {
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Frames["den"].Token.Value != "t" {
		t.Errorf("Token = %q", c.Frames["den"].Token.Value)
	}
	if got := c.SecretRefs(); len(got) != 0 {
		t.Errorf("SecretRefs = %q, want none", got)
	}
}

func TestLoadSecretErrors(t *testing.T) {
	cases := []struct {
		name      string
		body      string            // replaces withRefs when set
		files     map[string]string // overrides refFiles; "" deletes
		noDir     bool
		wantInErr []string
	}{
		{name: "no secrets dir", noDir: true, wantInErr: []string{"-secrets-dir", "frames.den.token"}},
		{name: "missing", files: map[string]string{"TOK": ""}, wantInErr: []string{"TOK", "not found", "frames.den.token"}},
		{name: "blank", files: map[string]string{"TOK": "  \n"}, wantInErr: []string{"TOK", "empty"}},
		{name: "missing calendar", files: map[string]string{"CAL": ""}, wantInErr: []string{"frames.den.calendars[0]", "CAL"}},
		{name: "dotdot", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: ".."}`, 1), wantInErr: []string{"invalid secret name"}},
		{name: "dot", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: "."}`, 1), wantInErr: []string{"invalid secret name"}},
		{name: "slash", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: a/b}`, 1), wantInErr: []string{"invalid secret name"}},
		{name: "empty name", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: ""}`, 1), wantInErr: []string{"{secret: NAME}"}},
		{name: "extra key", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: TOK, other: Y}`, 1), wantInErr: []string{"{secret: NAME}"}},
		{name: "null name", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: null}`, 1), wantInErr: []string{"{secret: NAME}"}},
		{name: "number name", body: strings.Replace(withRefs, "{secret: TOK}", `{secret: 123}`, 1), wantInErr: []string{"{secret: NAME}", "quote"}},
		{name: "list", body: strings.Replace(withRefs, "{secret: TOK}", `[a]`, 1), wantInErr: []string{"{secret: NAME}"}},
		{name: "bad album from secret", files: map[string]string{"ALBUM": "https://www.icloud.com/sharedalbum/#bad token!"}, wantInErr: []string{"photos[1]"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := withRefs
			if c.body != "" {
				body = c.body
			}
			files := refFiles()
			for k, v := range c.files {
				if v == "" {
					delete(files, k)
				} else {
					files[k] = v
				}
			}
			dir := secretsDir(t, files)
			if c.noDir {
				dir = ""
			}
			_, err := Load(write(t, body), dir)
			if err == nil {
				t.Fatal("Load ok, want error")
			}
			for _, w := range c.wantInErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err, w)
				}
			}
			for _, secret := range []string{"abc", "bad token!", "ZuqDGy2Jn", "private-replace-me"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks a secret value %q: %q", secret, err)
				}
			}
		})
	}
}

// swap replaces dir/key the way kubelet updates a mounted Secret: a new file
// renamed into place, not the old one rewritten.
func swap(t *testing.T, dir, key, value string) {
	t.Helper()
	tmp := filepath.Join(dir, ".tmp-"+key)
	if err := os.WriteFile(tmp, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, key)); err != nil {
		t.Fatal(err)
	}
}

func TestChangedSecrets(t *testing.T) {
	dir := secretsDir(t, refFiles())
	c, err := Load(write(t, withRefs), dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ChangedSecrets(); got != nil {
		t.Fatalf("at start: %q", got)
	}
	swap(t, dir, "NEW", "unrelated")
	if got := c.ChangedSecrets(); got != nil {
		t.Errorf("after an unreferenced key: %q", got)
	}
	swap(t, dir, "TOK", "abc\n\n")
	if got := c.ChangedSecrets(); got != nil {
		t.Errorf("after whitespace only: %q", got)
	}
	swap(t, dir, "TOK", "def")
	if got := c.ChangedSecrets(); !slices.Equal(got, []string{"TOK"}) {
		t.Errorf("after TOK changed: %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "CAL")); err != nil {
		t.Fatal(err)
	}
	if got := c.ChangedSecrets(); !slices.Equal(got, []string{"CAL", "TOK"}) {
		t.Errorf("after CAL deleted: %q", got)
	}
}

func TestChangedSecretsNoRefs(t *testing.T) {
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ChangedSecrets(); got != nil {
		t.Errorf("no refs: %q", got)
	}
}

// kubeletDir lays out dir the way kubelet mounts a Secret: each key is a
// symlink through ..data to a timestamped directory, and an update writes a
// new timestamped directory and swaps ..data to it in one rename.
type kubeletDir struct {
	t   *testing.T
	dir string
	gen int
}

func (k *kubeletDir) write(files map[string]string) {
	k.t.Helper()
	k.gen++
	ts := fmt.Sprintf("..2026_12_01_%02d", k.gen)
	if err := os.Mkdir(filepath.Join(k.dir, ts), 0o755); err != nil {
		k.t.Fatal(err)
	}
	for key, v := range files {
		if err := os.WriteFile(filepath.Join(k.dir, ts, key), []byte(v), 0o600); err != nil {
			k.t.Fatal(err)
		}
		link := filepath.Join(k.dir, key)
		if _, err := os.Lstat(link); err != nil {
			if err := os.Symlink(filepath.Join("..data", key), link); err != nil {
				k.t.Fatal(err)
			}
		}
	}
	tmp := filepath.Join(k.dir, "..data_tmp")
	if err := os.Symlink(ts, tmp); err != nil {
		k.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(k.dir, "..data")); err != nil {
		k.t.Fatal(err)
	}
}

func TestChangedSecretsKubeletLayout(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(refFiles())
	c, err := Load(write(t, withRefs), k.dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Frames["den"].Token.Value != "abc" {
		t.Fatalf("Token = %q", c.Frames["den"].Token.Value)
	}
	if got := c.ChangedSecrets(); got != nil {
		t.Fatalf("at start: %q", got)
	}
	files := refFiles()
	files["TOK"] = "def"
	k.write(files)
	if got := c.ChangedSecrets(); !slices.Equal(got, []string{"TOK"}) {
		t.Errorf("after ..data swap: %q", got)
	}
}
