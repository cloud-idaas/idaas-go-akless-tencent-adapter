# Contributing to idaas-go-akless-tencent-adapter

Thank you for taking the time to contribute! 🎉

This project is the **Go** adapter in the IDaaS AKless family: it exchanges an IDaaS OIDC
token for Tencent Cloud STS temporary credentials through the PAM Developer API, so
applications can call CLS / COS / other Tencent Cloud services without long-lived secret ids.
Siblings: `idaas-go-akless-alibabacloud-adapter`, `idaas-go-akless-aws-adapter`, and the
Java / Python adapters.

The guidelines below keep the adapter consistent, secure, and cross-language-aligned.

## Prerequisites

- **Go >= 1.18**, matching `go.mod`. CI builds and tests on Go 1.18.x and the
  development toolchain. The older toolchain checks source compatibility;
  use a supported, security-patched Go release for production.
- [`idaas-go-core-sdk`](https://github.com/cloud-idaas/idaas-go-core-sdk) resolved via `go.mod`
  (`go mod tidy` fetches it from the module proxy).
- Familiarity with the Core SDK's `config` / `factory` / `provider` / `cache` / `errors` /
  `http` / `logger` packages — this adapter is a thin layer over them.

## Development workflow

```bash
# 1. From the repo root
go mod tidy

# 2. Format + vet (vet is also run with the integration tag so that suite keeps compiling)
gofmt -w .
go vet ./...
go vet -tags=integration ./...

# 3. Unit tests. CI gates coverage at >= 80% over the library packages
#    (samples/ are standalone main programs and are excluded from the gate).
go test ./domain/... ./pam/... ./cosadapter/... ./constants/... -race -covermode=atomic \
  -coverprofile=coverage.out -coverpkg=./domain/...,./pam/...,./cosadapter/...,./constants/...
go tool cover -func=coverage.out | tail -1

# 4. Everything must still build, samples included
go build ./...

# 5. Check release tags and use the vulnerability scanner version pinned by CI
sh scripts/test-release-version.sh
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
```

### Integration tests (opt-in)

`pam/integration_test.go` sits behind the `integration` build tag and is skipped by
`go test ./...`. It talks to a **real** IDaaS instance, the real PAM Developer API and
(optionally) a real Tencent Cloud API, so it never runs in CI.

```bash
# Offline factory policy check with synthetic credentials
go test ./pam -run '^TestFactoryEndpointAndCredentialSourcePolicy$'

# Config: copy samples/cloud_idaas.json to <repo root>/cloud_idaas.json and fill in your own
# instance, or export CLOUD_IDAAS_CONFIG_PATH=/abs/path/client-config.json
export IDAAS_CLIENT_SECRET='<client secret>'                    # name comes from clientSecretEnvVarName
export TENCENT_CLOUD_ROLE_ARN='qcs::cam::uin/<uin>:roleName/<role>'   # role external id configured in PAM

# Check the configured factory and adapter. Core contacts the Token endpoint.
IDAAS_INTEGRATION=on go test -tags=integration ./pam/ -run TestIntegration_ConfigWiring -v

# Full chain (OIDC token -> PAM -> STS -> live CLS probe)
IDAAS_INTEGRATION=on go test -tags=integration ./pam/ -run TestIntegration -v -timeout 5m

# Skip the live Tencent Cloud probe but still exercise the credential path
IDAAS_INTEGRATION=on TENCENT_API_PROBE=off go test -tags=integration ./pam/ -run TestIntegration -v
```

**Never commit real credentials or a real tenant configuration.** The repo-root
`cloud_idaas.json`, `*.local.json`, `client-config.json` and `.env*` are git-ignored;
credential values must stay out of test output.

The CLS probe accepts a successful DescribeTopics response or a CLS authorization denial with a request ID. Other failures fail the probe.

## Coding standards

- **Go floor.** Do not raise the `go` directive above 1.18 without a deliberate decision and a
  CHANGELOG entry. In particular avoid `log/slog` (Go 1.21), the builtins `min`/`max`
  (Go 1.21), `errors.Join` (Go 1.20) and `atomic.Pointer[T]` (Go 1.19); use local helpers and the
  Core SDK abstractions instead.
- **Compatibility.** Check PAM request paths, query parameters and response fields against
  the service contract. When changing SDK error codes, coordinate with the other language
  maintainers and document migration for callers. Run the [contract tests](constants/constants_test.go).
- **Credential lifetime.** Cache behaviour follows the Core SDK's dual time-point model
  (background prefetch, synchronous refresh near expiry, bounded stale degradation). Any change
  to expiry handling must reject credentials past their effective deadline. The legacy `BLOCK` policy propagates the refresh error.
- **Context.** Every blocking call takes the caller's `context.Context`; cancellation must return
  promptly (`ClientRequestCanceled`) while the in-flight refresh still completes for later callers.
- **No secrets in errors or logs.** Report field names and error codes. `TencentCloudCredential` formatting includes only expiration. Keep credential values and raw responses out of diagnostics.
- **Functional options.** New configuration is added as a `With*` option on
  `NewIDaaSPamTencentCloudCredentialsProvider` and surfaced through the convenience entry point
  `GetTencentCloudCredentialsProviderWithOptions(roleArn, options...)`, mirroring the Java `Builder` / Python
  keyword-argument style. Keep the factory's process-wide `Init` / `Reset` semantics intact.
- **Compile-time interface assertions.** Keep `var _ common.Provider = (*T)(nil)` (and
  the COS adapter assertion) so an upstream signature change fails at build time.
- **Comments.** Keep the existing bilingual style: Chinese for behaviour rationale, English for
  exported API docs.

## Pull requests

1. Branch from `main` (`feature/<topic>` or `fix/<topic>`).
2. Keep changes focused — one concern per PR.
3. Record the change in `CHANGELOG.md` under `## [Unreleased]` (Keep a Changelog format).
4. Make CI green: fmt, vet (incl. `-tags=integration`), build, unit tests with ≥ 80 % coverage
   over the library packages, and the vulnerability scan.
5. If you touch the wire contract, the refresh time-point model, or the option surface, update
   `README.md`, `README_zh.md`, `CHANGELOG.md` and the in-code doc comments **together**.
6. Add a regression test for every bug fix; explain in the PR which failure mode it prevents.

## Releases

Publish the Core version required by `go.mod` and review its checksums. Run CI on the public commit intended for release. From its clean checkout, validate the approved canonical Go module tag and push only that annotated tag:

```sh
sh scripts/release-version.sh "$version"
git tag -a "$version" "$revision" -m "$version"
git push origin "refs/tags/$version"
```

Use `v0.x.y` or `v1.x.y`, optionally with a prerelease suffix such as `-beta.1`. Go rewrites tags containing `+build` metadata. The [release workflow](.github/workflows/release.yml) reruns CI, checks the exact version and the Go module checksum of the checked-out commit using a fresh consumer module and an empty download cache, builds the public packages and creates the GitHub Release. A prerelease suffix marks the Release as a prerelease. Fix an already published version with a new tag.

## Security disclosures

**Do not open a public issue for security vulnerabilities.** See [SECURITY.md](SECURITY.md).

## Code of conduct

Participation in this project is governed by the [Code of Conduct](CODE_OF_CONDUCT.md).
Please be kind.
