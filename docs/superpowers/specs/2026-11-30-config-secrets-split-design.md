# Split secrets out of the config; ship the chart

Status: approved, 2026-11-30.

## Why

The config file holds three kinds of secret (frame tokens, iCloud album links,
calendar URLs) next to plain settings, so the whole file had to live in a
Kubernetes Secret. That made the plain settings awkward to keep in git and the
secrets awkward to manage. Secrets will come from a Kubernetes Secret that
External Secrets (ESO) fills from 1Password; the rest of the config belongs in
a ConfigMap. Separately, a user should be able to install from a release with
nothing else to fetch, so the Helm chart ships with each release.

## Goals

- The config file need hold no secrets. Each secret field can name a key in
  a secrets directory instead of holding the value:
  `token: {secret: LIVING_ROOM_TOKEN}`. A plain value still works, for local
  use and simple setups.
- The secrets directory has one file per key, the shape a mounted Kubernetes
  Secret has. Locally it is any folder, given with `-secrets-dir`.
- `-check-config` fails on a missing or empty key, naming the key (never its
  value).
- When a referenced secret changes, the server exits so its supervisor
  restarts it with the new values. No extra cluster components.
- The chart renders the config from values into a ConfigMap and mounts an
  existing Secret as the secrets directory.
- Each release pushes the chart to GHCR as an OCI chart, versioned from the
  tag, and the README says how to install from it.

## Non-goals

- Re-reading secrets while running. They are read once at startup.
- The chart creating the Secret or an ExternalSecret. The user, or their ESO
  setup, creates the Secret; the README shows an example ExternalSecret.
- Supporting the old all-in-one config. No frames are deployed yet, so the
  format just changes.

## Anti-goals

- A secret value in an error, log line or the `/metrics` output.
- A restart loop: adding an unrelated key to the Secret must not restart the
  server.

## Approaches

How the config points at a secret:

- **Named files in a directory (picked).** Typed `{secret: NAME}` refs on the
  secret fields; the Secret is mounted as a directory. Maps one-to-one onto
  ESO's `dataFrom.extract`, keeps secrets out of the pod spec and environment,
  and lets the server name missing keys.
- Environment variables with `${VAR}` substitution. Familiar, but the values
  show in `kubectl describe` and child environments, and the config stops
  being plain data.

When a secret rotates:

- **Read at startup; the server exits when a referenced secret changes
  (picked).** Sources that share an album or calendar keep sharing their
  caches unchanged. Costs a container restart per rotation, which shows in the
  pod's restart count; rotations are rare.
- Stakater Reloader annotation: standard, but needs Reloader in the cluster.
- Re-read on use: rotation without a restart, but album and calendar sources
  would have to key their caches by secret name and drop them on change. Real
  work in `pkg/photos` and `pkg/calendar` for a rare event.

How the chart ships: OCI chart on GHCR (picked), next to the image. Not
attached to the GitHub release: a release holds files, and `helm install`
takes an OCI reference directly.

## Design

### Config format

The three secret fields take a ref, a YAML mapping with one key, `secret`:

```yaml
frames:
  living-room:
    token: {secret: LIVING_ROOM_TOKEN}
    photos:
      - directory: /photos/family
      - icloud: {secret: FAMILY_ALBUM_URL}
    calendars:
      - {secret: FAMILY_CALENDAR_URL}
```

- Each secret field takes either a plain string (the value itself, as
  today) or a ref. Anything else is an error saying which two forms work.
- Key names match Kubernetes Secret keys: `[-._a-zA-Z0-9]+`. 1Password style
  (`UPPER_SNAKE`) is the documented convention, not enforced.
- The iCloud value is still the full shared-album link, validated as today
  after it is read.

### Loading

- `-secrets-dir DIR` flag. `config.Load` takes the config path and the secrets
  directory, reads each referenced key's file, trims surrounding whitespace
  (a `--from-file` Secret often ends in a newline), and fails if it is
  missing or empty: `frames.living-room.token: secret LIVING_ROOM_TOKEN: not
  found in /etc/.../secrets`.
- A config that references secrets with no `-secrets-dir` fails, naming the
  flag. A config with only plain values needs no `-secrets-dir`.
- Callers keep using resolved values (`Frame.Token`, the calendar URLs, the
  iCloud token), so `main.go`'s sharing of sources by value is unchanged.

### Restart on change

- The loaded config remembers each referenced key and the value it read.
  Plain values aren't watched; with no refs there is no watch loop.
- Once a minute the server re-reads just those keys. If any value differs or
  a file is missing, it logs `secrets changed; exiting to reload` with the
  key names, shuts the HTTP server down as on SIGTERM, and exits with status
  3, so the restart reason can be told apart in `kubectl describe`.
- Keys the config doesn't reference are never read, so adding a key for a
  future frame doesn't restart anything.
- Kubelet updates a mounted Secret within a minute or two of ESO changing it,
  so a rotation takes effect within about three minutes.

### Chart

- `config:` is the config YAML as a value (default: a minimal placeholder
  that fails `-check-config`, so an unconfigured install is loud). The chart
  renders it into a ConfigMap and mounts it at
  `/etc/photo-frame-server/config/config.yaml`.
- `existingConfigMap` (name and key; top-level, since `config:` is the file's
  contents) uses a ConfigMap the user manages instead.
- A `checksum/config` pod annotation, the hash of the rendered config, so a
  config edit rolls the pod. Not set with `existingConfigMap`.
- `secrets.existingSecret` (optional, since plain values work) is mounted whole, without `subPath`, at
  `/etc/photo-frame-server/secrets`, and the chart passes `-secrets-dir`.
- The old `config.existingSecret` / `config.key` values go away.

### Release

- `release.yml` installs Helm (pinned action), runs `helm package` with
  `--version` and `--app-version` from the tag (without the `v`), and
  `helm push`es to `oci://ghcr.io/<owner>/charts`, reusing the GHCR login.
- `Chart.yaml` keeps placeholder versions; the tag is the source of truth.

### Docs

- `config.example.yaml` uses refs, with a comment pointing at the secrets
  directory and saying a plain value also works.
- README Helm section: install from
  `oci://ghcr.io/directionless/charts/photo-frame-server --version X`, a
  values example with `config:` and `secrets.existingSecret`, an example
  ExternalSecret using `dataFrom.extract`, the restart-on-change behaviour,
  and the local `-secrets-dir` workflow.

## Left to the builder

- Type names and where the ref type lives in `pkg/config`.
- Whether CI gains a `helm lint` / `helm template` step (recommended).
- The exact shape of the watch loop and how it shares shutdown with SIGTERM.
