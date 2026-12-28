# Releasing FirebirdREST

## Steps

1. In `CHANGELOG.md`, move the entries under `## [Unreleased]` to a new section
   `## [x.y.z] - YYYY-MM-DD` (with a one-line summary), and add the compare links at the bottom.
   This section becomes the release notes.
2. Commit (`Prepare x.y.z`) and push to `main`. That's all: the **Release** workflow sees a
   dated version in `CHANGELOG.md` that has no tag yet and releases it.

The workflow starts on every push to `main` that changes `CHANGELOG.md`, and does nothing unless
the newest `## [x.y.z] - YYYY-MM-DD` section is untagged; so fixing an older entry, or adding to
`[Unreleased]`, releases nothing. Watch it with `gh run watch` or `gh run list -w Release`.
Other ways to start it, for a version not at the top of the changelog or a pre-release
(`x.y.z-rc1`):

```sh
gh workflow run release.yml -f version=0.13.1   # tags the head of main after the tests pass
git tag -a v0.13.1 -m v0.13.1 && git push origin v0.13.1
```

The workflow runs the full test suite on Firebird 3, 4, 5 and 6, then:

- tags the commit (unless started by a tag push);
- builds the binaries for Linux, macOS, Windows and FreeBSD, and `.deb` and `.rpm` packages for
  Linux amd64 and arm64 (`packaging/` holds their systemd unit, configuration and scripts), and
  publishes the GitHub release with the CHANGELOG section as its notes (replacing any text of a
  release drafted on GitHub);
- builds and pushes the multi-arch Docker image (`x.y.z`, `x.y`, and `latest` for non-pre-releases);
- signs `checksums.txt` (which lists every file) and the image with cosign, keyless: the
  workflow's GitHub identity, through Sigstore, so there is no signing key to keep; attests the
  build provenance of every file and of the image (`gh attestation verify`); and attaches an SBOM
  to each archive and to the image;
- publishes the optional packages below, when they are set up.

The tests include `govulncheck`: a release waits while it reports a known vulnerability in the Go
release or a module the code calls. Update `go.mod` (the `go` line, or the module) and push.

Don't create the release on GitHub's Releases page first: let the workflow create it.

Before releasing, the latest run of the **Performance** workflow on `main` should be green: it
compares `main` with the previous release and fails on a slowdown over 15%
([how](https://mariuz.github.io/firebirdrest/benchmarks/#regression-checks-in-ci)).

## Optional publishing targets

To try the packages before a release: `goreleaser release --snapshot --clean --skip=publish`
writes them to `dist/`.

Each target turns on when its settings exist (**Settings → Secrets and variables → Actions**), and
is skipped otherwise.

### Docker Hub

The image is always pushed to `ghcr.io/mariuz/firebirdrest`. To push `docker.io/<user>/firebirdrest`
too:

1. On Docker Hub, create the repository `firebirdrest` and an access token with *Read & Write*
   permission (Account settings → Personal access tokens).
2. Add a repository **variable** `DOCKERHUB_USERNAME` with your Docker Hub user name.
3. Add a repository **secret** `DOCKERHUB_TOKEN` with the token.

### Homebrew and Scoop

GoReleaser writes a Homebrew cask (macOS and Linux) and a Scoop manifest (Windows) on every
release. To publish them:

1. Create two public repositories: `mariuz/homebrew-tap` and `mariuz/scoop-bucket` (each with a
   README so they are not empty).
2. Create a fine-grained personal access token with *Contents: Read and write* on those two
   repositories.
3. Add it as the repository secret `TAP_GITHUB_TOKEN`.

From the next release on, users can install with:

```sh
brew install --cask mariuz/tap/firebirdrest
scoop bucket add mariuz https://github.com/mariuz/scoop-bucket
scoop install firebirdrest
```

Add these to the install instructions (README and `docs/index.md`) once the first package is
published.
