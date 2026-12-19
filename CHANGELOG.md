# Changelog

All notable changes to the IDaaS Tencent Cloud akless adapter are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

Target version **`v0.1.3-beta.0`**.

### Error handling and migration

- Preserve the OAuth 4xx status during redaction even when a custom provider supplies no retry metadata. This keeps HTTP 429 distinct from HTTP 401 and 403 for otherwise unknown codes.

- Preserve bounded PAM codes and request IDs, including `X-IDaaS-Request-Id`. POP HTTP 200 with `code=401` and no role credentials is a 401 failure. Use `Classify(err)` from the Core `errors` package for retry decisions. Keep `errors.As` for 4xx `ClientError` and 5xx `ServerError`. Avoid relying on the `PamApiError` fallback.
- Retry throttling only during a shared first acquisition or after hard expiry. HTTP 500 `InvalidParameter.OverLimit` qualifies for short retries. HTTP 500 `UnauthorizedOperation` does not. Existing `CredentialError` handlers can still match the nested `PamApiError`.
- Allow up to three retries with a 2 s total sleep budget. The 3500 ms soft budget limits starting retries. In-flight requests can finish later. Avoid additional transport retries.
- Retain valid STS credentials on ordinary renewal failure. From `stale` onward only `LENIENT` allows fallback. A failed first acquisition has no local cooldown. Expiry clears local cooldown once and preserves applicable `Retry-After` limits up to 60 s. A failed rescue restarts at a 1 s base with up to 20% jitter. Expired credentials are never returned.

### User-Agent

- Standardize User-Agent with the initiating SDK first, independent package versions, runtime and OS details, and a 512-byte header budget.
- Use Core `v0.1.3-beta.0` for the shared User-Agent configuration and header format.
- Sanitize diagnostic labels and fall back safely for invalid overrides; keep shared Core token requests isolated from downstream components.

### Added

- Inherit the Core proxy snapshot for PAM requests and add `WithUseHttpsProxy` and
  `WithHttpsProxy` to override it. When a custom Core transport provides no snapshot,
  the default PAM client uses the environment proxy settings if enabled.

### Fixed

- Preserve sanitized proxy, TLS, timeout, and connection errors in credential refresh
  failures, including when the cached credential has expired.
- Reject PAM endpoints containing control characters or an explicit port of `0`.

## [0.1.1-beta.0] - 2026-12-04

### Added

- Supply a Core credential provider with `WithCredentialProvider`.
- Add `cosadapter.Transport.PresignURL` for HTTPS object URLs with a signature lifetime bounded by the signing STS credential.
- Add a CLS example that bounds both PAM acquisition and the cloud request with one context.

### Fixed

- Handle an already-expired credential in a successful PAM response using `ExpiredPamCredential` (previously `CredentialExpired`).
- Core-backed factories require HTTPS by default and an explicit credential source when switching IDaaS instances. Passing only a nil source returns a configuration error.
- Honor canceled credential requests even when the STS cache is warm.
- Fetch current provider credentials before each COS signature instead of synchronizing a static tuple every five minutes; add rotation and concurrency regression tests.
- Expose typed PAM client and server errors with their service codes and request IDs. Keep a `CredentialError` (`PamApiError`) in the error chain for existing `errors.As` handlers.
- Correct date-parser and request-capture comments, and test sample transports in CI.

- Identify direct PAM requests with both the Core SDK and this adapter's repository names and independent module versions. Inherit Core User-Agent diagnostic settings in convenience factories and snapshot validated metadata for explicit/custom HTTP paths via `WithUserAgentConfiguration`; hostname opt-out now applies to adapter requests as well.

### Dependency upgrade

- Upgrade the required `idaas-go-core-sdk` version to `v0.1.0-beta.4`.
- `GetOIDCToken()` is deprecated and returns an empty string. Obtain tokens directly from the configured Core credential provider when needed.
- The provider implements Tencent Cloud `common.Provider`. `cosadapter` signs each COS request with a current credential snapshot. `WithFailureMode` configures STS refresh failures, and PAM and STS deadlines bound credential validity. Missing required constructor options return Core `ConfigError`.
- `TencentCloudCredential.String` and `GoString` now include only the expiration time.

## [0.1.0-beta.1] - 2026-10-27

Migrated the adapter to `idaas-go-core-sdk v0.1.0-beta.1`, including its breaking
interface changes, credential caching, context support and configuration propagation.

### Added

- `GetCredentialsWithContext(ctx)` — the caller's context now bounds the *wait* for a
  credential. Cancellation/deadline returns immediately (`ClientRequestCanceled`) instead of
  blocking on an in-flight refresh; the refresh itself continues and commits to the cache,
  so later requests still hit it. `GetCredentials()` delegates to it with
  `context.Background()`, and a `nil` ctx is tolerated (treated as `Background()`) because
  upstream Tencent Cloud SDKs may pass one.
- `Close()` — releases idle connections via `http.ResourceCloser` and closes the core SDK
  result supplier. Idempotent; the provider remains usable.
- `pam/integration_test.go` — real-environment suite behind the `integration` build tag
  (this repo had none), gated by `IDAAS_INTEGRATION=on` and skipped by `go test ./...`:
  `TestIntegration_ConfigWiring` (initializes Core and checks that the endpoint is normalized to
  `https://` and that `httpConfiguration` timeouts reach the adapter),
  `TestIntegration_ObtainTencentCredential` (OIDC token → PAM → STS, field completeness,
  cache hit on the second call), `TestIntegration_CallerContextBoundsWait`, and
  `TestIntegration_TencentCloudApiProbe` (live CLS `DescribeTopics`; "authorized but denied"
  counts as pass, credential-shaped errors fail). Missing inputs fail with the exact command to
  fix them; credentials are only logged as `redact()` summaries.
- `.gitignore` now excludes local real configs (`cloud_idaas.json`, `client-config.json`,
  `*.env`) so tenant configuration cannot be committed.
- Options `WithStaleValueBehavior` (`BLOCK` / `ALLOW` / `REFRESH`, empty → `REFRESH`) and
  `WithHttpClient` (inject a custom client for proxies, mTLS, custom TLS or trace
  propagation). `withHttpClient` was test-only and unexported; it is now the public
  injection point.
- `constants/error_code.go` — the adapter's error codes are now named constants aligned with
  `idaas-go-akless-alibabacloud-adapter` (`InvalidParameter`, `OidcTokenError`, `HttpError`,
  `PamApiError`, `ParseError`, `CredentialExpired`) instead of inline literals.
- `TencentCloudCredential.String()/GoString()` — redact `SecretId` / `SecretKey` / `Token`
  (same scheme as the core SDK's `logger.Redact`) so a credential cannot be leaked by an
  accidental `%v` in logs. Value receivers are deliberate: a pointer receiver would let
  `%+v` on a dereferenced value print everything.
- `compile-time interface assertions` for `provider.OidcTokenProvider`.
- Test suite for `pam` and `domain` (none existed): success path, request construction,
  caching, 12 error branches, context cancellation, three-lifetime model against an injected
  clock, expiry fail-fast, caller-mutation isolation, concurrent access under `-race`,
  option validation, secret redaction.
- `CHANGELOG.md` (this file).

### Changed

- **Breaking** `provider.OidcTokenProvider` now requires `GetOidcTokenWithContext(ctx)`
  (Go has no default methods); callers with their own OIDC provider implementation must add
  the method.
- **Breaking** `cache.RefreshResult` no longer has an `Error` field, and
  `cache.NewCachedResultSupplier` no longer takes a `prefetchThreshold` argument; the three
  lifetimes (`PrefetchTime` 2/3, `StaleTime` 4/5, `ExpiresAt`) are built by
  `cache.NewRefreshResult`, which also applies anti-thundering-herd jitter. Previously the
  adapter mis-used `ExpiresAt` to carry the prefetch instant.
- **Breaking** `factory.GetInstance()` / `Initialize()` / `CreateCredentialProvider()` are
  deprecated in the core SDK; the convenience entry uses the package-level
  `GetIDaaSCredentialProvider` / `GetDeveloperApiEndpoint` / `GetIDaaSInstanceId`, and
  samples/README use `factory.Init()`.
- **Breaking** `GetCredentials()` returns a copy of the cached credential instead of the
  cached pointer.
- **Breaking** timeouts passed through `WithConnectTimeout` / `WithReadTimeout` are validated
  against `[2000, 60000] ms` (0 = keep default), matching the core SDK config validator;
  out-of-range values used to be silently accepted.
- Default timeouts now reference the core SDK's single-source constants
  (`constants.DefaultConnectTimeoutMs` / `DefaultReadTimeoutMs`) instead of duplicating the
  literal values.
- Expiry conditions report `CredentialExpired` rather than `ParseError` / a raw cache error,
  and an expired credential is never returned even under `ALLOW`.
- Error messages no longer embed the raw PAM response body when credential fields are missing
  or empty — a 2xx body contains issued credentials, which must not travel with an error
  object into upstream logs.
- `idaasInstanceId` is escaped into the URL path with `url.PathEscape`.
- Samples read `TENCENT_CLOUD_ROLE_ARN` / `TENCENT_CLOUD_REGION` from the environment instead
  of hard-coding `"your-role-arn"`, and exit with a copy-pastable `export` hint *before*
  calling PAM when it is missing. The CLS sample now uses the regional endpoint
  `cls.<region>.tencentcloudapi.com` (verified against a live IDaaS + Tencent Cloud setup; the
  global endpoint is not routable for every region).
- Samples print `[1/4]…[4/4]` progress logs (config source, provider construction, PAM
  exchange with a 30s context deadline, the cloud API call) so a run that looks silent is
  diagnosable, and cap credential acquisition with `context.WithTimeout` instead of waiting on
  socket timeouts only.
- Samples demonstrate credential rotation instead of a one-shot static credential: the COS
  sample refreshes `cos.AuthorizationTransport` in place (`SetCredential` is lock-protected);
  the CLS sample rebuilds the client, since `common.Credential` fields are read without
  locking by the Tencent Cloud SDK and mutating them concurrently would race.
- README/README_zh: dependency bumped to `>= 0.1.0-beta.1`, new "Configuration Scope",
  "Error Codes" and "Upgrading" sections, provider-method table, examples kept in sync with
  `samples/`.

### Fixed

- `GetTencentCloudCredentialsProvider` dereferenced a nil `*IDaaSClientConfig` when the core
  SDK factory had not been initialized (`GetInstance().GetConfig()` returns nil) — now it
  returns `IDaaSCredentialProviderFactoryNotInit`.
- `httpConfiguration` (timeouts, `unsafeIgnoreSslCert`) had no effect on adapter PAM calls
  because the adapter built its own HTTP client: internal endpoints with self-signed
  certificates failed with x509 errors on the PAM call while the core SDK's own token call
  succeeded. The convenience entry now propagates the effective HTTP configuration.
- Refresh failures were invisible: the stale-value fallback discarded the error, so a PAM
  outage surfaced only as an opaque downstream 403. Failures now surface as a typed error and
  the core SDK logs the fallback.
- Error paths that could not recover (already-expired credential, unparsable expiration) no
  longer silently produce a credential with a bogus lifetime.
- `oidcToken` was a plain string written by background prefetch and read by `GetOIDCToken()`
  (a data race under `-race`); it is now an `atomic.Value`.
- `parseUTCDate` accepts fractional seconds (`RFC3339Nano`) and space-separated timestamps;
  without them, a PAM response with milliseconds failed every refresh and drained the
  degradation buffer into blanket `CredentialExpired`.
- `truncateBody` cuts on a UTF-8 rune boundary, so a truncated error body never contains an
  invalid code point that a log pipeline might drop outright.
- Reuse fresh cached credentials under concurrent access and return independent
  credential copies. Concurrent cold-start calls may issue multiple PAM requests.

### Configuration boundaries

- `staleValueBehavior` in the core SDK config does not reach the adapter's credential cache:
  beta.1 exposes no package-level getter for it (only deprecated `GetInstance().GetConfig()`).
  Use `WithStaleValueBehavior`.
- `factory.WithTracePropagator` does not cover the adapter's outbound PAM call for the same
  reason. Inject a client built with
  `sdkhttp.NewDefaultHttpClient(...).WithTracePropagator(p)` via `WithHttpClient`.
