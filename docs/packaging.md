# Packaging and releases

This page is for maintainers. It covers what one release tag produces, what each
publisher needs set up before it can publish, how to cut a release, and how to test
the packages without publishing anything. Users want
[getting-started.md](getting-started.md#install) instead.

## What a tag produces

Pushing a `v*` tag runs `.github/workflows/release.yml`. It re-runs every CI gate
against the tagged commit, then runs GoReleaser (`.goreleaser.yaml`), which produces
all of the following from that one tag:

| Artifact | Where it goes | Built by |
| --- | --- | --- |
| `kith_<ver>_{linux,darwin,freebsd}_{amd64,arm64}.tar.gz` | GitHub release | `archives` |
| `kith_<ver>_source.tar.gz` | GitHub release | `source` |
| `.deb`, `.rpm`, `.apk`, `.pkg.tar.zst` for amd64 and arm64 | GitHub release | `nfpms` |
| `checksums.txt` with a keyless cosign signature, one SBOM per archive | GitHub release | `checksum`, `signs`, `sboms` |
| Build attestations for archives, SBOMs and packages | the repository's attestation store | `attest-build-provenance` step |
| `kith-bin` PKGBUILD (prebuilt) | AUR | `aurs` |
| `kith` PKGBUILD (from the source tarball) | AUR | `aur_sources` |
| `Casks/kith.rb` | `EugeneShtoka/homebrew-tap` | `homebrew_casks` |
| The desktop window: `kith-desktop` `.deb`, `.rpm` and `_linux_*.zip` for amd64 and arm64, with `kith-desktop_SHA256SUMS` signed and each attested | GitHub release | `desktop` and `desktop-publish` jobs ([below](#the-desktop-window)) |

Two more ship from the repository rather than from the release:

| What | Where |
| --- | --- |
| `kith-git`, built from `main` | `packaging/arch/PKGBUILD`, pushed to the AUR by hand |
| The Nix flake | `flake.nix` and `packaging/nix/`, used straight from GitHub |

Prereleases (tags with a suffix, such as `v1.2.0-rc1`) get the GitHub release and its
assets, but the AUR and Homebrew publishers skip them (`skip_upload: auto`).

### Package contents

Every Linux package, the AUR packages and the Nix package install the same set:

| Installed path | Source in the repository |
| --- | --- |
| `/usr/bin/kith`, `kithd`, `kith-mcp`, `kith-notify`, `kith-proxy` | the five `cmd/` binaries, built with `-tags=goolm` and `CGO_ENABLED=0` |
| `/usr/lib/systemd/user/kithd.service`, `kith-notify.service`, `kith-proxy.service` | `packaging/systemd/`, rendered by `scripts/render-units.sh` with `ExecStart=/usr/bin/…` |
| `/usr/share/applications/kith.desktop` | `packaging/desktop/kith.desktop` |
| `/usr/share/doc/kith/` | `README.md`, `ARCHITECTURE.md`, `docs/*.md`, and `config.toml.example` from `kith --print-config` |
| `/usr/share/licenses/kith/LICENSE` (`/usr/share/doc/kith/copyright` in the `.deb`) | `LICENSE` |

`kith-signal`, the Signal helper, links libsignal through cgo, so GoReleaser cannot
cross-build it. `signal.yml`'s `package` job builds it natively on Ubuntu 22.04 for
amd64 and arm64 (glibc 2.35 is then the floor) and uploads each as an artifact. It
runs on every PR and push too, so a break shows before a tag. The release job
downloads the artifacts into `build/signal/`, and GoReleaser puts the helper beside
kithd. It goes in:

| Ships `kith-signal` | Does not, and why |
| --- | --- |
| the `linux_{amd64,arm64}` archives, so `kith-bin` too | darwin and FreeBSD archives, Homebrew: no build there yet, and it has never run on either |
| `.deb`, `.rpm`, `.pkg.tar.zst` as `/usr/bin/kith-signal` | `.apk`: Alpine has musl, the helper is linked against glibc |
| Nix on Linux, as `$out/bin/kith-signal`, linked against nixpkgs' `libsignal-ffi` | `kith` (AUR, from source), `kith-git`: building libsignal needs Rust, cmake, clang and protoc and fetches its own sources |

The release still runs the helper's tests, so a broken Signal build blocks a release.
Users without a package build it with `make build-signal` (see [Signal](signal.md)).

The Nix package uses `$out/...` for the same paths, with the units pointing into the
store. Before GoReleaser packages anything, its `before` hook runs
`scripts/prepare-packaging.sh`. The script writes the rendered units and the config
example into `build/packaging/`, which is ignored by git.

No package enables or starts anything. The daemon is a systemd *user* unit, and
package scripts run as root, outside any user's session. The post-install script
(`packaging/nfpm/postinstall.sh`, and `packaging/arch/kith.install` for the AUR)
only prints the commands to run.

### The desktop window

The desktop ([desktop.md](desktop.md)) is packaged by Electron Forge's makers
(`desktop/forge.config.ts`), not GoReleaser, in three jobs of the same release run:

1. The `release` job, after GoReleaser, takes the `kith-relay` it built for each Linux
   arch (a build in no archive of its own) out of `dist/artifacts.json` and uploads it
   as an artifact of this run.
2. `desktop` runs per arch, natively (`ubuntu-24.04` and `ubuntu-24.04-arm`). It refuses
   a relay whose `--version` names another commit or version than the tag's, makes
   the deb, rpm and zip with `npm run make` (from the lock, install scripts off, the
   version set to the tag's), and checks each package with
   `scripts/desktop-package-check.sh`: that relay inside, byte for byte, mode 0755; the
   app its ASAR alone; the fuses set; nothing writable by group or others; and in the
   deb, `chrome-sandbox` setuid root. It runs npm's dependency tree, so it has no write
   token.
3. `desktop-publish` writes `kith-desktop_SHA256SUMS`, signs it keyless with cosign
   (`kith-desktop_SHA256SUMS.sigstore.json`), attests the packages, checks the tag
   still names the commit, and uploads them to the tag's release.

So the desktop on a release is always the tagged commit's, with that commit's relay;
a desktop build failing leaves kith's own assets published without it. It runs
outside the `release` environment: it follows the `release` job, so the one approval
covers it. The runners are pinned to Ubuntu 24.04 because electron-installer-redhat's spec
fails under rpm 4.20's build directories; 24.04 has rpm 4.18.

What the packages install:

| Installed path | Source |
| --- | --- |
| `/usr/lib/kith-desktop/` | Electron, the window's `resources/app.asar`, and `resources/kith-relay` |
| `/usr/bin/kith-desktop` | a link to the app (`/usr/bin/kith` is the terminal client) |
| `/usr/share/applications/kith-desktop.desktop` | generated by the maker; no `MimeType`: links stay with `kith.desktop` and `kith --open`, which hands them to the window |

The `.deb` recommends `kith`; rpm's template has no weak dependencies. The deb installs
`chrome-sandbox` setuid root; the rpm's spec copies it without that bit, so it relies on
unprivileged user namespaces ([desktop.md](desktop.md#the-window-does-not-start-the-suid-sandbox-helper)).

Electron's own zip stores its files 0666 and 0777. Forge's `packageAfterExtract` hook
in `forge.config.ts` takes group and others' write away before anything is packaged;
without it the deb and rpm would install a root-owned binary anyone could rewrite.

### How packaged units get their directories

The unit's sandbox (`ProtectSystem=strict`, `ProtectHome=read-only`) allows writes to
four directories through `ReadWritePaths=`. systemd builds that mount namespace
before the daemon runs, and it fails the unit with `226/NAMESPACE` if one of them is
missing. A package can't create them: it has no user to create them for. So the units
create them themselves:

- `%t/kith`, the runtime directory: `RuntimeDirectory=kith`.
- `~/.local/share/kith`, `~/.local/state/kith` and `~/.cache/kith`:
  `ExecStartPre=+mkdir -p …`.

The `+` prefix runs that one command without the sandbox. A plain or `-`-prefixed
`ExecStartPre=` shares `ExecStart=`'s namespace and fails the same way. That was
tested with transient units, and so was the `+` form. In a user manager `+` grants
nothing, since there are no privileges to hand out, and `UMask=0077` still applies,
so new directories are mode 0700.

The obvious systemd-native alternatives don't cover it:

- There is no `*Directory=` directive for `~/.local/share`.
- `StateDirectory=` and `CacheDirectory=` would cover two of the three, but older
  user managers put `StateDirectory=` under `~/.config`. The paths would then depend
  on the systemd version.

`scripts/unit-check.sh` (`make unit-check`) fails if a `ReadWritePaths=` entry
outside `%t` is missing from the `mkdir` line, so a new directory can't reintroduce
the problem. The Nix
package rewrites the bare `mkdir` to a store path, because NixOS has no `/usr/bin`.

## One-time setup per publisher

Every publisher other than the GitHub release is optional. When its secret is
missing, GoReleaser still generates the file into `dist/` and skips the push. A
release without the secrets works; it publishes less.

### GitHub release

The job uses the workflow's own `GITHUB_TOKEN`, with `contents: write`,
`id-token: write` and `attestations: write` granted to that job only. It runs in the
`release` environment, which GitHub creates on the first run with no protection. In
**Settings → Environments → release**, add yourself as a required reviewer and limit
deployment to tags matching `v*`, so a pushed tag waits for approval before anything is
signed. The job also refuses a tag whose commit is not on `main`.

### AUR (`kith-bin`, `kith`, `kith-git`)

1. Create an account on <https://aur.archlinux.org> and add an SSH public key to it
   ("My Account" → "SSH Public Key"). Use a key made for this purpose only:

   ```sh
   ssh-keygen -t ed25519 -C "kith AUR release" -f aur_kith -N ''
   ```

2. Create the packages by pushing a first commit to each name. The AUR creates a
   package on its first push, and GoReleaser can do it for `kith-bin` and `kith`
   on the first stable release. `kith-git` has to be pushed by hand:

   ```sh
   git clone ssh://aur@aur.archlinux.org/kith-git.git
   cp packaging/arch/PKGBUILD packaging/arch/kith.install kith-git/
   cd kith-git && makepkg --printsrcinfo > .SRCINFO
   git add PKGBUILD kith.install .SRCINFO && git commit -m "Initial import" && git push
   ```

3. Add the private key as the repository secret `AUR_SSH_PRIVATE_KEY`
   (Settings → Secrets and variables → Actions), including the
   `-----BEGIN`/`-----END` lines.

`kith-git` computes its version from git, so it needs a push only when
`packaging/arch/PKGBUILD` itself changes.

### kith's own Telegram app

Telegram logins go through an app registered at my.telegram.org. A login may name its
own; one that names none uses kith's, which is built into `kithd` from the secrets
`TELEGRAM_API_ID` and `TELEGRAM_API_HASH` (the release passes them to GoReleaser,
whose `kithd` build sets them with `-ldflags -X`; `make build-daemon` takes the same
variables from the environment). Without them the release has no app of its own, and
every Telegram login must name one. They are not secret from anyone holding a binary
(`strings` finds them); the secrets only keep them off GitHub.

1. At <https://my.telegram.org> → API development tools, create an app for kith.
2. Add its api_id and api_hash as the repository secrets `TELEGRAM_API_ID` and
   `TELEGRAM_API_HASH`.

### Homebrew tap

1. Create the public repository `EugeneShtoka/homebrew-tap`. The `homebrew-` prefix
   is what makes `brew install --cask eugeneshtoka/tap/kith` resolve. An empty
   `README.md` is enough; GoReleaser creates `Casks/kith.rb`.
2. Create a fine-grained personal access token with access to that repository only,
   and the permission **Contents: Read and write**. `GITHUB_TOKEN` can't be used,
   because it can't push to another repository.
3. Add it as the repository secret `HOMEBREW_TAP_GITHUB_TOKEN`.

It is a cask, not a formula. GoReleaser v2.10 deprecated `brews` for prebuilt
binaries in favor of `homebrew_casks`. The cost is that a cask has no `service`
block, so `brew services` can't manage the daemon. The cask points users at the
LaunchAgent in the archive through its caveats, and `uninstall launchctl:` unloads it
again. The binaries aren't signed or notarized. The cask's post-install hook clears
the quarantine attribute so Gatekeeper runs them.

### Nix

Nothing to publish: `flake.nix` is used directly as `github:EugeneShtoka/kith`.
Two things need looking after, and the `nix` CI job (`make nix-check`) fails when
either goes stale:

- **`vendorHash`** in `packaging/nix/package.nix` is the hash of the Go modules
  `go.mod` names. It changes with every dependency bump. On a Dependabot PR the
  `vendor-hash` workflow commits the new value; otherwise, on a mismatch the job's log
  shows the right value as `got:`; paste it in. Locally,
  `make nix-check` builds the flake when nix is installed and is skipped otherwise.
- **`flake.lock`** pins nixpkgs, so users get the Go and toolchain the flake was
  tested with. Refresh it with `nix flake update`, and let the job build it.

`kith-signal` links nixpkgs' `libsignal-ffi`, which has to be the libsignal version
go.mod's mautrix-signal wraps (`pkg/libsignalgo/signalversion`). nixpkgs packages
mautrix-signal against the same library, so it moves with each mautrix-signal
release; bump mautrix-signal in go.mod once nixpkgs has, and refresh `flake.lock`.

The nixpkgs Go must be at least the `go` line of `go.mod` (1.26.3). Nix builds with
`GOTOOLCHAIN=local`, so an older Go fails with a clear message rather than
downloading a toolchain.

### Debian, Fedora, Alpine and Arch repositories

Not set up. The `.deb`, `.rpm`, `.apk` and `.pkg.tar.zst` files are attached to the
GitHub release, and users install them from a file. A real package repository (an apt
repository on GitHub Pages, a Fedora COPR, or a signed Alpine repository) would
need a signing key and hosting. Add it when someone asks for automatic updates.
The `.apk` is unsigned, which is why the install instructions use
`--allow-untrusted`.

## Cutting a release

1. Make sure `main` is green, and check whether a newer GoReleaser v2 exists. The
   version is pinned in `release.yml` and in CI's `release-config` job; bump both
   together.
2. Tag and push:

   ```sh
   git tag -a v1.2.0 -m "v1.2.0"
   git push origin v1.2.0
   ```

3. Watch the Release workflow. When it finishes, check:
   - the release page has six archives, eight Linux packages, the source tarball,
     `checksums.txt` with its `checksums.txt.sigstore.json` bundle, and the SBOMs;
   - the desktop's two `.deb`, two `.rpm`,
     two `.zip`, and `kith-desktop_SHA256SUMS` with its `.sigstore.json` bundle;
   - <https://aur.archlinux.org/packages/kith-bin> and `/packages/kith` show the
     new version (if `AUR_SSH_PRIVATE_KEY` is set);
   - `EugeneShtoka/homebrew-tap` has a commit updating `Casks/kith.rb` (if
     `HOMEBREW_TAP_GITHUB_TOKEN` is set).
4. If `go.mod` changed since the last release, update `vendorHash` (see
   [Nix](#nix)).

## Testing packages locally

Nothing here publishes anything or touches your installed daemon.

GoReleaser stays outside `go.mod` (its dependency tree is large). The pinned release,
checked against its SHA-256, is installed into `.tools/bin` by the gate that uses it:

```sh
make release-check   # installs goreleaser if needed, then: goreleaser check
```

That is the same target CI's `release-config` job runs. Afterwards `.tools/bin/goreleaser`
is on hand for the commands below.

Build everything into `dist/` without a tag. `--skip=sign,sbom` avoids needing cosign
and syft. GoReleaser needs a git repository with a remote, so run this from a clone:

```sh
.tools/bin/goreleaser release --snapshot --clean --skip=sign,sbom
ls dist/                                  # archives, packages, dist/aur/, dist/homebrew/
```

Inspect a package without installing it:

```sh
bsdtar -tvf dist/kith-*-x86_64.pkg.tar.zst
bsdtar -xOf dist/kith_*_amd64.deb control.tar.gz | tar -xzO ./control
bsdtar -xOf dist/kith-*-x86_64.pkg.tar.zst usr/lib/systemd/user/kithd.service | grep ^Exec
```

Build the generated AUR packages with makepkg, in a scratch directory:

```sh
mkdir /tmp/aur-bin && cd /tmp/aur-bin
cp ~/src/kith/dist/aur/kith-bin.pkgbuild PKGBUILD
cp ~/src/kith/packaging/arch/kith.install .
# makepkg uses a local file of the name it expects instead of downloading it:
cp ~/src/kith/dist/kith_*_linux_amd64.tar.gz "kith-bin_<pkgver>_x86_64.tar.gz"
makepkg -f          # builds ./kith-bin-*.pkg.tar.zst; -f without -i installs nothing
```

The desktop's packages build from `desktop/` with Forge, around a relay built from the
same tree (`make build-relay`). The deb needs `dpkg`, the rpm `rpmbuild`
before 4.20, the zip `zip`; then check each as the release does:

```sh
make build-relay
cd desktop && ELECTRON_SKIP_BINARY_DOWNLOAD=1 npm ci && npm run make && cd ..
for pkg in desktop/out/make/*/*/*.{deb,rpm} desktop/out/make/zip/linux/*/*.zip; do
  bash scripts/desktop-package-check.sh "$pkg" kith-relay
done
```

`make desktop-check` runs the same check on `electron-forge package`'s output, on
every PR.

For the `kith-git` PKGBUILD:

```sh
cd packaging/arch
bash -n PKGBUILD && makepkg --printsrcinfo
makepkg -f          # clones main, builds, packages; installs nothing
```

To try a packaged unit against a real systemd without installing the package, put it
in a scratch directory and run `systemd-analyze verify --user` on it. The only
complaint should be that `/usr/bin/kithd` doesn't exist.

The Makefile's install paths can all be pointed into a scratch directory too:

```sh
make -n deploy                                     # print, don't run
make install PREFIX=/tmp/mx UNITDIR=/tmp/mx/units APPDIR=/tmp/mx/apps
```

`make install` still runs `systemctl --user daemon-reload` and `xdg-mime default`,
which act on your real session. Put no-op `systemctl` and `xdg-mime` scripts first
on `PATH` to avoid that.

## Platforms not packaged

### Windows

Not released. `make windows-installer` builds an installer, `kith-setup.exe`, from
`packaging/windows/kith.nsi`, and `.github/workflows/windows.yml` keeps one per merge to
main ([windows.md](windows.md)). For a release, `.goreleaser.yaml` has a marked
**WINDOWS slot** listing what the release needs once the code supports it: a `zip`
format override, the Unix service files kept out of the archive, and optionally a
scoop or winget publisher.

### FreeBSD

Tarballs only: there is no systemd, and no FreeBSD port or package is maintained.
The release build is cgo-free, and the keyring library reaches the Secret Service on
FreeBSD only in cgo builds. So a FreeBSD user needs `allow_token_file = true` and
gets no end-to-end encryption. A FreeBSD port that builds natively with cgo would
lift that. It would be the thing to write if FreeBSD users turn up.

### Flatpak

Not packaged, on purpose. A Flatpak is a poor fit for this program, and the manifest
would give a worse result than the tarball:

- **There is no window.** `kith` runs inside your terminal. Flatpak can run it with
  `flatpak run` from a shell, but that gives you a longer command, nothing to launch
  from a desktop menu, and a `matrix:` / `tg:` / `whatsapp:` handler that has to start a terminal from
  inside the sandbox. `--open` would need a host-spawn escape to do that.
- **The daemon is a systemd user service.** Flatpak has no way to install or enable
  one. The sandbox would have to be told to start `kithd` itself, from a separate
  autostart entry, on every login.
- **The client, the daemon and `kith-mcp` share a unix socket in
  `$XDG_RUNTIME_DIR/kith`.** Every process, including the assistant host's
  `kith-mcp`, would have to run inside the same app sandbox or reach it through a
  `--filesystem=xdg-run/kith` hole. `kith-mcp` is started by the assistant's host
  application, which is usually not inside that sandbox.
- **It runs your programs.** Your `[commands]` scripts, `[notifications] command`,
  mpv, hunspell, `llama-server` and `$EDITOR` are all host programs. Inside the
  sandbox each one needs `flatpak-spawn --host`, which removes the isolation that
  would justify the sandbox in the first place.

The parts a sandbox would help with (the keyring over the Secret Service portal,
notifications, the file chooser portal) already go through D-Bus interfaces that work
the same outside it. Revisit this only if kith gains a GUI.
