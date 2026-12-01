# Config/secrets split and OCI chart Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Secret config fields can name a key in a secrets directory; the server exits when a referenced secret changes; the chart takes config as values and a Secret as a directory; releases push the chart to GHCR.

**Architecture:** A `config.Secret` YAML type accepts a plain string or `{secret: NAME}`. `config.Load(path, secretsDir)` resolves refs, so the rest of the server sees plain values as today. `main` polls the referenced keys once a minute and exits 3 on change. The chart renders `config:` into a ConfigMap and mounts `secrets.existingSecret` whole.

**Tech Stack:** Go, `go.yaml.in/yaml/v3`, Helm 3 (OCI push), GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-11-30-config-secrets-split-design.md`

## Global Constraints

- Never put a secret value in an error, log line or metric. Key names are fine.
- Key names match `^[-._a-zA-Z0-9]+$` and are not `.` or `..`.
- Secret file contents are trimmed of surrounding whitespace; empty after trimming is an error.
- Exit status on secret change: `3`. Log message: `secrets changed; exiting to reload`, with the key names.
- Poll interval: 1 minute. Keys the config doesn't reference are never read.
- Chart mounts: config at `/etc/photo-frame-server/config/config.yaml`, secrets at `/etc/photo-frame-server/secrets` (no `subPath`).
- OCI target: `oci://ghcr.io/${{ github.repository_owner }}/charts`; chart version and appVersion = tag without the leading `v`.
- GitHub Actions are pinned by full commit SHA with a `# vX.Y.Z` comment, like the existing workflows.

## Review Focus

- A `kubectl create secret --from-file` value ending in `\n`: must be trimmed, or the token comparison and calendar URL silently fail. (Task 1 test.)
- A ref named `..` or `a/b`: must be rejected, not read from outside the secrets directory. (Task 1 test.)
- A malformed iCloud link that came from a secret: the error must not contain the link. (Task 1 test.)
- Kubelet rotates a mounted Secret by swapping a `..data` symlink, not by rewriting the file: the watcher must re-read by path each time, and a deleted key counts as a change. (Task 2 test.)
- A config with only plain values and no `-secrets-dir`: loads, and no watcher runs. (Tasks 1 and 2 tests.)

---

### Task 1: Secret refs in `pkg/config`

**Files:**
- Create: `pkg/config/secret.go`, `pkg/config/secret_test.go`
- Modify: `pkg/config/config.go`, `pkg/config/config_test.go`, `config.example.yaml`
- Create: `secrets.example/LIVING_ROOM_TOKEN`, `secrets.example/OFFICE_TOKEN`, `secrets.example/FAMILY_CALENDAR_URL` (placeholder values; the calendar one uses the `private-replace-me` placeholder so `scripts/guard` passes)
- Modify callers: `cmd/photo-frame-server/main.go`, `cmd/photo-frame-server/main_test.go`

**Interfaces:**
- Produces:
  - `type Secret struct { Key string; Value string }`. `Key` is empty for a plain value. `UnmarshalYAML(*yaml.Node) error` accepts a scalar string (→ `Value`) or a mapping with exactly one key `secret` holding a non-empty string (→ `Key`). Anything else: error `must be a value or {secret: NAME}`.
  - `func Load(path, secretsDir string) (*Config, error)`
  - `func (c *Config) SecretRefs() map[string]string` — referenced key → value read at load. Empty when there are no refs.
  - `func ReadSecret(dir, key string) (string, error)` — validates the key, reads `dir/key`, trims, errors on missing/empty. Errors name the key and dir, never the contents.
  - Field types change: `Frame.Token Secret`, `Frame.Calendars []Secret`, `PhotoSource.ICloud Secret`. Add `func (f Frame) CalendarURLs() []string` (the resolved values, in order). `ICloudToken()` is unchanged.

- [ ] **Step 1: Write failing tests in `pkg/config/secret_test.go`**

  - `TestLoadSecretRefs`: config with `token: {secret: TOK}`, `calendars: [{secret: CAL}]`, `photos: [{icloud: {secret: ALBUM}}]`; secrets dir with `TOK` = `"abc\n"`, `CAL` = a calendar URL, `ALBUM` = `https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn`. Assert `Token.Value == "abc"`, `CalendarURLs()` equals `[CAL value]`, `ICloudToken() == "B0aGWZuqDGy2Jn"`, `SecretRefs()` has exactly keys `TOK`, `CAL`, `ALBUM` and the trimmed values.
  - `TestLoadPlainValuesNeedNoSecretsDir`: the existing `good` config with `Load(p, "")` succeeds and `SecretRefs()` is empty.
  - `TestLoadSecretErrors` (table): ref with no `-secrets-dir` → error contains `-secrets-dir`; missing file → contains `TOK` and `not found`; file `"  \n"` → contains `empty`; key `..` and key `a/b` → contains `invalid secret name`; `token: {secret: ""}`, `token: {secret: X, other: Y}`, `token: [a]` → contains `{secret: NAME}`; `ALBUM` file = `https://www.icloud.com/sharedalbum/#bad token!` → error, and the error does **not** contain `bad token!`.
  - Each error message also carries the field path, e.g. `frames.den.token`.

- [ ] **Step 2: Run them and see them fail**

  Run: `go test ./pkg/config/`
  Expected: compile failure (`Secret`, two-argument `Load` undefined).

- [ ] **Step 3: Implement `Secret`, `ReadSecret`, two-argument `Load`, `SecretRefs`, `CalendarURLs`**

  Resolve refs in `Frame.validate` before `PhotoSource.validate` runs on the iCloud value. Calendar entries get no format check beyond non-empty (as today). Keep the existing "never put the link in an error" rule for iCloud.

- [ ] **Step 4: Update `config.example.yaml`, add `secrets.example/`, fix existing tests and callers**

  The example uses refs for both frames' tokens and calendars, keeps the iCloud line commented as `# - icloud: {secret: FAMILY_ALBUM_URL}`, and its header comment says secrets live in files under `-secrets-dir` (see `secrets.example/`) and that a plain value also works. `TestLoadExample` loads with `../../secrets.example`. All other `Load(p)` calls become `Load(p, "")`. In `main.go`, `fc.Token` → `fc.Token.Value` and `fc.Calendars` → `fc.CalendarURLs()`. Add `-secrets-dir` flag (`"directory of secret files, one per key, that the config's {secret: NAME} refs name"`) and pass it to `Load`. `TestCheckConfig` passes `-secrets-dir ../../secrets.example`.

- [ ] **Step 5: Run everything**

  Run: `make check`
  Expected: PASS.

- [ ] **Step 6: Commit**

  `git commit -m "Let secret config fields name a file in -secrets-dir"`

### Task 2: Exit when a referenced secret changes

**Files:**
- Modify: `pkg/config/secret.go`, `pkg/config/secret_test.go`, `cmd/photo-frame-server/main.go`, `cmd/photo-frame-server/main_test.go`

**Interfaces:**
- Consumes: `Config.SecretRefs()`, `ReadSecret` (Task 1).
- Produces:
  - `func (c *Config) ChangedSecrets() []string` — re-reads every referenced key from the secrets dir; returns the sorted keys whose value differs or that can no longer be read. Nil when nothing changed or there are no refs. (Load must keep the secrets dir on the `Config`, unexported.)
  - In `main.go`: `func watchSecrets(ctx context.Context, cfg *config.Config, every time.Duration) <-chan []string` — returns a channel that never fires when `SecretRefs()` is empty; otherwise ticks every `every` and sends the first non-nil `ChangedSecrets()` once, then stops.

- [ ] **Step 1: Write failing tests**

  - `TestChangedSecrets` in `pkg/config`: load with refs `TOK`, `CAL`; nil at first; adding an unreferenced file `NEW` → still nil; rewriting `TOK` with the same value plus `\n` → still nil; replacing `TOK` with a new value via write-to-temp-and-`os.Rename` (the way kubelet swaps) → `["TOK"]`; deleting `CAL` too → `["CAL", "TOK"]`.
  - `TestWatchSecrets` in `main_test.go`: with `every = 10ms`, a config with a ref; change the file; receive `[]string{"TOK"}` within 1s. A config with no refs: nothing received within 50ms.

- [ ] **Step 2: Run them and see them fail**

  Run: `go test ./pkg/config/ ./cmd/photo-frame-server/`
  Expected: compile failure.

- [ ] **Step 3: Implement `ChangedSecrets` and `watchSecrets`, and wire into `run`**

  `run` starts `watchSecrets(ctx, cfg, time.Minute)` after the server starts and adds a `select` case: on keys, `slog.Warn("secrets changed; exiting to reload", "keys", keys)`, run the same `srv.Shutdown` path as SIGTERM, and return `3`. Document exit status 3 in the flag usage text.

- [ ] **Step 4: Run everything**

  Run: `make check`
  Expected: PASS.

- [ ] **Step 5: Commit**

  `git commit -m "Exit with status 3 when a referenced secret changes"`

### Task 3: Chart takes config as values and secrets as a directory

**Files:**
- Modify: `deploy/helm/photo-frame-server/values.yaml`, `templates/deployment.yaml`
- Create: `deploy/helm/photo-frame-server/templates/configmap.yaml`, `deploy/helm/photo-frame-server/ci/test-values.yaml`
- Modify: `Makefile` (new `chart` target), `.github/workflows/test.yml`

**Interfaces:**
- Values (replacing `config.existingSecret` / `config.key`):
  - `config: {}` — the config file's contents as YAML. Default `{}` renders a config that `-check-config` rejects (`no frames`), so an unconfigured install fails loudly.
  - `existingConfigMap: { name: "", key: config.yaml }` — when `name` is set, no ConfigMap is rendered and that one is mounted. (Top-level rather than under `config:`, because `config:` is the file's contents.)
  - `secrets: { existingSecret: "" }` — optional; when set, mounted whole and `-secrets-dir /etc/photo-frame-server/secrets` passed. (Optional so a plain-values config works.)

- [ ] **Step 1: Install Helm locally** (`brew install helm`; ask the user first if it isn't installed).

- [ ] **Step 2: Write `ci/test-values.yaml` and the `chart` target**

  `ci/test-values.yaml` sets a one-frame `config:` using `{secret: TOK}` refs and `secrets.existingSecret: photo-frame-secrets`. `make chart` runs `helm lint deploy/helm/photo-frame-server -f deploy/helm/photo-frame-server/ci/test-values.yaml` and `helm template` with the same values, then checks the output with `grep`: a ConfigMap whose `config.yaml` contains `secret: TOK`; a `checksum/config` annotation; a `secret` volume with `secretName: photo-frame-secrets` and no `items:`/`subPath`; args containing `-secrets-dir` and `/etc/photo-frame-server/secrets`. A second `helm template --set existingConfigMap.name=mine` shows no ConfigMap kind and no `checksum/config`.

- [ ] **Step 3: Run `make chart` and see it fail**

  Expected: FAIL on the `grep` checks.

- [ ] **Step 4: Implement the templates**

  `configmap.yaml` renders `{{ toYaml .Values.config }}` under key `config.yaml`, named `<fullname>-config`, only when `existingConfigMap.name` is empty. The deployment's annotation is `checksum/config: {{ toYaml .Values.config | sha256sum }}` (same condition), args are `-config /etc/photo-frame-server/config/<key>`, plus the secrets volume/mount/flag when `secrets.existingSecret` is set. Drop the old `fail` on `config.existingSecret`. Update `values.yaml` comments to describe the new values and point at the README.

- [ ] **Step 5: Run `make chart`**

  Expected: PASS.

- [ ] **Step 6: Add CI**

  In `test.yml`, add a pinned `azure/setup-helm` step (look up the latest release's commit SHA with `gh api repos/azure/setup-helm/releases/latest` and the tag's commit) and `- run: make chart`. Add `make chart` to `make help`; leave it out of `make check` so the hooks don't need Helm.

- [ ] **Step 7: Commit**

  `git commit -m "Chart: config from values, secrets mounted as a directory"`

### Task 4: Push the chart to GHCR on release; document it

**Files:**
- Modify: `.github/workflows/release.yml`, `README.md`

- [ ] **Step 1: Add release steps** after the image attestation and before "Publish release":
  - the same pinned `azure/setup-helm`;
  - `helm package deploy/helm/photo-frame-server --version "${TAG#v}" --app-version "${TAG#v}" --destination "$RUNNER_TEMP/chart"`;
  - `echo "$GH_TOKEN" | helm registry login ghcr.io -u "${{ github.actor }}" --password-stdin` with `GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}`;
  - `helm push "$RUNNER_TEMP"/chart/photo-frame-server-*.tgz "oci://ghcr.io/${{ github.repository_owner }}/charts"`.

  Update the workflow's header comment to mention the chart.

- [ ] **Step 2: Rewrite the README's Config and Helm sections**

  Config: secret fields take a value or `{secret: NAME}`; `-secrets-dir`, one file per key, trimmed; `secrets.example/`; exit status 3 on change and why (restart picks up the new value; shows in the restart count). Helm: `helm install photo-frames oci://ghcr.io/directionless/charts/photo-frame-server --version X.Y.Z -f values.yaml`; a values example with `config:` (inline frames using refs), `secrets.existingSecret`, `photoVolumes`; an example ExternalSecret using `dataFrom: - extract: {key: ...}` producing that Secret; note that rotation restarts the container within about three minutes; `existingConfigMap` as the alternative.

- [ ] **Step 3: Verify**

  Run: `make check && make chart`, and `actionlint` on both workflows if installed.
  Expected: PASS.

- [ ] **Step 4: Commit**

  `git commit -m "Push the Helm chart to GHCR on release; document install"`

- [ ] **Step 5: Tell the user** that the first release creates the `charts/photo-frame-server` GHCR package as private, and they must make it public (and link it to the repo) in GitHub's package settings once.
