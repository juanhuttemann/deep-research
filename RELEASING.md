# Releasing

Cutting a release is a changelog commit followed by an annotated tag. The tag
push triggers CI to draft a GitHub release with binaries attached
(GoReleaser); a human then publishes it, which publishes the Homebrew and AUR
packages.

## One-time setup: Homebrew and AUR

The README tells people to `brew install juanhuttemann/tap/drsh` and to install
`drsh-bin` from the AUR. **Do this setup before pushing the commit that adds
those instructions to `main`**; the commands work from the next published
release on. Each channel needs one repository secret, and is skipped with a
warning while its secret is missing.

Homebrew:

1. Create the public repository `juanhuttemann/homebrew-tap` with a README, so
   it has a `main` branch.
2. Make a key of its own, with no passphrase:
   `ssh-keygen -t ed25519 -N '' -C drsh-tap -f drsh-tap`.
3. Add `drsh-tap.pub` to the tap under Settings → Deploy keys, with "Allow
   write access".
4. Save the private key here: `gh secret set HOMEBREW_TAP_KEY < drsh-tap`.
   Then delete both files.

AUR:

1. Create an account at <https://aur.archlinux.org/register>.
2. `ssh-keygen -t ed25519 -N '' -C drsh-aur -f drsh-aur`, and add
   `drsh-aur.pub` to the account under My Account → SSH Public Key.
3. `gh secret set AUR_KEY < drsh-aur`, then delete both files. The first
   publish creates the `drsh-bin` package.

The macOS binaries are not signed or notarized, so Gatekeeper refuses to open
one that carries the quarantine flag Homebrew sets. The cask's install step
removes that flag from drsh, which bypasses Apple's check: people trust the
release's checksum instead. Signing and notarizing the binaries (a paid Apple
developer account) would make the step unnecessary; drop
`homebrew_casks.hooks` from `.goreleaser.yml` then.

## 1. Close the changelog entry

In `CHANGELOG.md`, rename the `## [Unreleased]` section to
`## [X.Y.Z] - YYYY-MM-DD` and add a fresh empty `## [Unreleased]` section
above it. Pick the next semver number (`0.MINOR.0` for a release with new
features, `0.x.PATCH` for fixes only; the project is pre-1.0).

Then, in `integrations/pi/package.json`, bump `version` when the extension
changed since its last publish.

## 2. Commit and push to main

```sh
git add -A
git commit -m "Release vX.Y.Z"
git push
```

Wait for that commit's CI run on `main` to pass (`gh run watch`). The tag
does not test again: its release job requires a successful run of the CI
workflow on `main` for the tagged commit, and fails without one.

## 3. Tag and push the tag

```sh
git tag -a vX.Y.Z -m "Release vX.Y.Z"
git push origin vX.Y.Z
```

Pushing the `v*` tag runs the `release` job in `.github/workflows/ci.yml`, which
checks that `main`'s CI passed for the commit, builds the binaries with
GoReleaser (`.goreleaser.yml`) and drafts a release with archives and
`deep-research_checksums.txt` attached:

- `deep-research_linux_amd64.tar.gz`
- `deep-research_linux_arm64.tar.gz`
- `deep-research_darwin_amd64.tar.gz`
- `deep-research_darwin_arm64.tar.gz`
- `deep-research_windows_amd64.zip`
- `deep-research_windows_arm64.zip`
- `drsh_linux_amd64.deb`, `drsh_linux_arm64.deb`
- `drsh_linux_amd64.rpm`, `drsh_linux_arm64.rpm`

It also generates the Homebrew cask and the AUR `PKGBUILD`, and keeps them for
90 days as the run's `packages` artifact; step 4 publishes them. To build
everything locally without publishing, run
`goreleaser release --snapshot --clean` (it empties `dist/`; add
`--parallelism 2` if memory is short). CI does the same on every push to
`main`.

The tag's run skips `test`, `lint` and `pi`: they ran on `main` for the same
commit, and the release job builds only once that run succeeded. The `test`
job cross-compiles every one of those targets, so a platform that does not
build is a red run on `main`, not a half-empty release. If the tag was pushed
before `main`'s run finished, the release job fails saying so; re-run it once
`main` is green (`gh run rerun <id> --failed`).

Ordinary `main` pushes do not trigger a release; the job only fires on
`refs/tags/v*` (see the `if: startsWith(github.ref, 'refs/tags/')` guard).

## 4. Publish on GitHub

Once CI is green, open the draft release at
<https://github.com/juanhuttemann/deep-research/releases>. Edit the body
(paste the changelog entry for `X.Y.Z`), then mark it as a non-draft release
to publish.

The one-liner installers (`scripts/install.sh`, `scripts/install.ps1`) and
the `releases/latest/download/...` URLs only see the release after it is
published.

Publishing also runs `.github/workflows/packages.yml`, which pushes the cask to
`juanhuttemann/homebrew-tap` and `drsh-bin` to the AUR. It skips pre-releases
and anything but the latest release. Check it with
`gh run list --workflow packages.yml`; if a channel failed or its secret was
missing, fix that and run it again, which does nothing where the version is
already published:

```sh
gh workflow run packages.yml -f tag=vX.Y.Z
```

## 5. Publish the Pi extension

`@juanhuttemann/pi-deep-research` publishes unattended from GitHub Actions
(`.github/workflows/publish-pi.yml`) via npm Trusted Publishing (OIDC +
automatic provenance; no `NPM_TOKEN` or 2FA prompt). Its tags use the `pi-v*`
prefix so they stay separate from GoReleaser's `v*` tags. Being scoped, it
would publish as private; `publishConfig.access` in
`integrations/pi/package.json` makes it public.

To release `@juanhuttemann/pi-deep-research` (standalone, or with the changelog
and version bump already committed in steps 1–2):

1. Update `integrations/pi/CHANGELOG.md` first so its newest version section is
   `## [X.Y.Z] - YYYY-MM-DD`, with a fresh empty `## [Unreleased]` section
   above it. Pi shows sections newer than the installed version in its
   "Extension Updates" notice, and `integrations/pi/test/package.test.ts` fails
   if the newest heading does not match `package.json`.
2. Bump `integrations/pi/package.json` and `integrations/pi/package-lock.json`:

```sh
cd integrations/pi
npm version patch --no-git-tag-version   # or minor for Added
```

3. Verify typecheck and tests (run `make pi` from the repo root to also build
   `drsh` for the bridge tests):

```sh
cd integrations/pi
npm ci && npm run typecheck && npm test
```

4. Commit on `main`, create an annotated `pi-v<ver>` tag matching
   `integrations/pi/package.json`, and push:

```sh
git add integrations/pi/CHANGELOG.md integrations/pi/package.json integrations/pi/package-lock.json
git commit -m "Release pi-vX.Y.Z"
git tag -a pi-vX.Y.Z -m "pi-vX.Y.Z"
git push --follow-tags
```

When releasing alongside `drsh`, push `main` and publish the GitHub `v*`
release first, then tag and push `pi-vX.Y.Z` (`git tag -a pi-vX.Y.Z -m
"pi-vX.Y.Z" && git push origin pi-vX.Y.Z`). The extension tells users to run
`drsh update` when their drsh lacks newer features, and that update has to find
the published GitHub release.

Pushing `pi-vX.Y.Z` triggers `.github/workflows/publish-pi.yml`, which verifies
the tag matches `integrations/pi/package.json`, builds `drsh`, runs `npm ci`,
`npm run typecheck`, and `npm test`, and runs `npm publish` over OIDC. Watch
the workflow (`gh run list --workflow publish-pi.yml`) and check
`npm view @juanhuttemann/pi-deep-research version` once it finishes.
