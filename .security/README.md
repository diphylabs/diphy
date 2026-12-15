# Security scanning and exceptions

To report a vulnerability, see [SECURITY.md](../SECURITY.md).

Every pull request runs the **CI** workflow (`.github/workflows/ci.yml`). Nothing with a
**HIGH** or **CRITICAL** finding is merged or published to GHCR. Images are published only by a
release: a `vMAJOR.MINOR.PATCH` tag (`git tag v1.2.0 && git push origin v1.2.0`).

| Check | Tool | Looks at | Fails on |
|---|---|---|---|
| Secrets | gitleaks | the commits the PR adds (whole history on the Monday run) | any secret |
| SAST | Semgrep (`p/golang`, `p/gosec`, `p/dockerfile`, `p/github-actions`) | the code, Dockerfile, workflows | ERROR (high) severity |
| SCA | Trivy | `go.mod`, Dockerfile misconfigurations | HIGH, CRITICAL |
| Go | `go build`, `go vet`, `go test` | the code | any error or failing test |
| Go vulnerabilities | govulncheck | the modules and the standard library the code calls into | any vulnerability the code reaches (the Go database gives no severity) |
| Images | Trivy | each built image: OS packages, Go binaries, libraries, secrets | HIGH, CRITICAL |
| Exceptions | `check-exceptions.sh` | the files in this folder | missing reason, missing or passed review date |
| CodeQL (public repository only) | CodeQL | the Go code | shows findings under the Security tab; once the repository is public, a ruleset on `main` blocks merging high and critical ones |

Vulnerabilities with **no fixed version yet** are not counted (`TRIVY_IGNORE_UNFIXED` in the
workflow; govulncheck shows them as warnings); they fail the build once a fix is published. Images are pushed only after their own
scan and all code scans pass, and the image pushed is the one that was scanned (copied byte for
byte from the job's own registry). The Monday run rebuilds and scans every image from `main`
against the latest CVE data, so a new finding shows up within a week; the published images
take the base-image fixes with the next release.

A pull request builds and scans only the images whose files it changes (`.github/images.yaml`
lists the files each image is made from), and not for changes to code alone (`code` there):
`go build`, `go vet`, `go test`, Semgrep and the `go.mod` scan cover those, and every image is
scanned again before a release. The Dockerfile, the CI files and `trivy-ignore.yaml` build them
all. Release tags, the Monday run and manual runs build every image. When the Dockerfile copies
something new into an image, add it to `images.yaml`; CI fails until you do.

CI is built to spend few runner minutes (a private fork is billed per job, rounded up to a whole
minute): the checks and the images run in one job (one more for arm64), and the images are built
in a single `docker buildx bake`, so shared stages and the Go binaries are built once.

Reports (tables in the job log; JSON, SARIF and a CycloneDX SBOM per image) are attached to
each run as the `reports` artifact, kept for 14 days. A release keeps the SBOMs: each image's is
attached to its GitHub release as `sbom-<image>.cdx.json` (`-arm64` for the arm64 image of a
multi-arch tag), naming the image as published on ghcr.io.

Every image a release publishes also gets a signed [SLSA build provenance](https://slsa.dev/provenance)
attestation, made by the release job through Sigstore: it binds the image's digest to this
repository, the workflow, the tag and its commit. Anyone can check an image with the GitHub CLI:

```bash
gh attestation verify oci://ghcr.io/diphylabs/diphy/<image>:<version> -R diphylabs/diphy
```

## When a check fails

Fix it if you can: upgrade the dependency or base image, or change the code. If the finding
is a **false positive** or the risk is **accepted**, record it here in the same pull request.
Changes to this folder need the approval of its code owner (`.github/CODEOWNERS`).

CodeQL runs only while the repository is public (on a private one it needs GitHub Advanced
Security); the job is skipped until then.

### Vulnerabilities, misconfigurations and image secrets (Trivy): `trivy-ignore.yaml`

```yaml
vulnerabilities:
  - id: CVE-2026-12345
    purls:                      # or paths:, so it only silences this package / file
      - pkg:deb/debian/libfoo@1.2.3-1?distro=debian-13
    statement: "Not reachable: we never parse untrusted XML with libfoo. Accepted by @alice"
    expired_at: 2027-06-30      # no more than a year away
```

`statement` and `expired_at` are required. Once `expired_at` passes, the exception check fails
and Trivy no longer ignores the finding, so it is looked at again.

### Secrets (gitleaks): `gitleaks-ignore`

A real secret must be **removed and rotated**: once pushed, it is in the history. For a false
positive, copy the `Fingerprint` line gitleaks prints (`commit:file:rule:line`) into
`gitleaks-ignore` with a comment above it saying why.

### Go vulnerabilities (govulncheck): `govulncheck-ignore`

Upgrade first: `go get <module>@<fixed version>`, or a newer Go in the Dockerfile's `golang`
stages for the standard library (CI and the images use the newest patch release of that Go).
If the vulnerable code is reached but cannot be exploited in Labs, add its id with a review date
and a reason:

```
GO-2026-1234  2027-06-30  Why it cannot be exploited here, and who accepted it
```

### Code (Semgrep)

For one false positive, put a comment on the line above the finding:

```go
// Why this is safe.
// nosemgrep: go.lang.security.audit.xss.no-direct-write-to-responsewriter
```

To turn a rule off for the whole repository, add it to `semgrep-exclude-rules.txt` with a
review date and a reason:

```
<rule-id>  2027-06-30  Why, and who accepted it
```

## Running the scans locally

The scripts need only Docker, except govulncheck:

```sh
.github/scripts/semgrep.sh
EVENT=schedule .github/scripts/gitleaks.sh
.github/scripts/govulncheck.sh    # needs Go, bash 4 and jq
.github/scripts/trivy.sh fs --scanners vuln,misconfig --format json --output reports/fs.json --exit-code 0 . \
  && .github/scripts/trivy-gate.sh reports/fs.json "go.mod and Dockerfile"
docker build --target labs -t diphy-labs:scan . \
  && .github/scripts/trivy.sh image --scanners vuln,secret --format json --output reports/labs.json --exit-code 0 diphy-labs:scan \
  && .github/scripts/trivy-gate.sh reports/labs.json "image labs"
```
