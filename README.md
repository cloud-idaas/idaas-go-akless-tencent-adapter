# idaas-go-akless-tencent-adapter

[简体中文](README_zh.md)

Use an IDaaS identity to obtain temporary Tencent Cloud credentials from PAM and sign Tencent Cloud API or COS requests. This module supports Go 1.18 and later and depends on IDaaS Go Core `v0.1.0-beta.4`.

## Quick start

```sh
go get github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam
```

Authorize the IDaaS identity for the PAM role. The exported configuration uses `urn:cloud:idaas:pam|.all`. An identity restricted to role credential exchange can use `urn:cloud:idaas:pam|cloud_account_role:obtain_access_credential` when granted that scope. Set `CLOUD_IDAAS_CONFIG_PATH` to your config file. For client-secret authentication, supply the secret through the environment variable named by `authnConfiguration.clientSecretEnvVarName`. [Configuration template](samples/cloud_idaas.json)

```go
import (
    "github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
    "github.com/cloud-idaas/idaas-go-core-sdk/factory"
)

func useRole(roleArn string) error {
    if err := factory.Init(); err != nil {
        return err
    }
    p, err := pam.GetTencentCloudCredentialsProvider(roleArn)
    if err != nil {
        return err
    }
    defer p.Close()
    _, err = p.GetCredentials()
    return err
}
```

Reuse the provider for the lifetime of the application. For a specific STS lifetime, call `GetTencentCloudCredentialsProviderWithOptions(roleArn, pam.WithDurationSeconds(1800))`. Accepted values are 900–43200 seconds, subject to the role limit. Omit the option to use the PAM default.

## Use with Tencent Cloud SDKs

- **CLS and other Tencent Cloud APIs.** The sample calls `p.GetCredentialsWithContext(ctx)`, signs one operation with that snapshot, and passes the same context to CLS. For automatic rotation on a long-lived client, pass the credential returned by `p.GetCredential()`. Its signer callback has no request context, can outlast the CLS deadline, and returns empty fields on refresh failure. [Runnable CLS example](samples/list-cls-topics)
- **COS.** Use `cosadapter.GetTencentCloudCOSCredentialsProvider(roleArn, options...)` as the HTTP transport. To share an existing PAM provider and connection pool, use `cosadapter.NewTransport(p, base)`. For `client.Service.Get`, set `cos.BaseURL.ServiceURL` to `https://service.cos.myqcloud.com`. The transport checks the destination and obtains one credential snapshot before each signature. [Runnable COS example](samples/list-cos-buckets)
- **COS presigned URLs.** Use `transport.PresignURL(ctx, bucketURL, method, objectKey, ttl)` with a trusted HTTPS bucket origin. It caps the signature at the signing credential's expiration. Native COS `GetPresignedURL*` methods bypass the HTTP transport, so callers using them must validate HTTPS and bound the signature lifetime themselves. A presigned URL carries session authorization. Keep it out of logs.

With the identity configured and `TENCENT_CLOUD_ROLE_ARN` set, run `go run ./samples/list-cls-topics` or `go run ./samples/list-cos-buckets`. The samples accept `TENCENT_CLOUD_REGION` and optional `TENCENT_CLOUD_STS_DURATION_SECONDS`.

## Configuration and refresh

The text representation of `TencentCloudCredential` shows only its expiration time. Never log a formatted or serialized cloud SDK credential object.

The Core-backed factory requires HTTPS unless Core was initialized with `allowInsecureEndpoint` for development. To switch instances, supply a credential source for the target instance. Explicitly passing only a nil source is a configuration error.

| Option or method | Contract |
| --- | --- |
| `NewIDaaSPamTencentCloudCredentialsProvider(options...)` | Supply the PAM endpoint, instance ID and role. Pass an OIDC provider with `WithOidcTokenProvider` or a Core credential provider with `WithCredentialProvider`. |
| `WithConnectTimeout`, `WithReadTimeout` | Timeouts in milliseconds, 2000–60000. Zero selects the default (5000 and 10000). The convenience factory inherits Core HTTP settings. An injected `WithHttpClient` owns its transport settings. |
| `WithUserAgentConfiguration` | Configures the User-Agent metadata on direct PAM requests. The convenience factory inherits Core settings. The header identifies Core and this adapter with their independent module versions. |
| `GetCredentialsWithContext(ctx)` | Returns a copy of the current STS credential. The context bounds the caller's wait for shared refresh. Expired credentials are rejected. |
| `WithFailureMode` | `enums.FailureModeStrict` propagates refresh failures in the waiting phase. `enums.FailureModeLenient` permits fallback to a still-valid cached credential. |
| `WithStaleValueBehavior` | Supports the legacy `REFRESH` (default), `BLOCK` and `ALLOW` policies. If both policy options are supplied, the last one takes effect. Under `BLOCK`, a failed refresh returns the refresh error even when the cached credential has expired. |
| `Close()` | Releases provider resources when the application has finished using them. |

The earliest supplied deadline among PAM `accessCredentialExpiresAt`, STS `expiration` and STS `expiredTime` governs refresh and expiration. Invalid supplied deadlines reject the response. An already-expired PAM response fails the refresh with `ExpiredPamCredential`. In the waiting phase, STRICT returns this error and LENIENT can return the previous credential while it is valid. Match Core `ClientError` or `ServerError` first using `errors.As` to read the PAM service code and request ID. The cause contains a `CredentialError` with code `PamApiError`, preserving existing `errors.As` handlers.

## Migration

- `GetOIDCToken() string` is deprecated and returns an empty string. With an explicitly configured OIDC source, call its `GetOidcTokenWithContext(ctx)` for the operation and handle the returned error.
- Existing `GetTencentCloudCredentialsProvider(roleArn)`, `GetCredentials()` and duration options remain available. Code that treats missing required constructor options as `CredentialError` should check Core `ConfigError`.
- For migrations from Core alpha, custom OIDC providers must implement `GetOidcTokenWithContext(ctx)`. Use `factory.Init` or `InitWithConfig` for initialization.

[Contribution, testing and release guide](CONTRIBUTING.md) · [Changelog](CHANGELOG.md) · [Private security reporting](SECURITY.md) · [Apache License 2.0](LICENSE)
