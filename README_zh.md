# idaas-go-akless-tencent-adapter

[English](README.md)

使用 IDaaS 身份向 PAM 换取腾讯云临时凭证，为腾讯云 API 或 COS 请求签名。本模块支持 Go 1.18 及以上版本，依赖 IDaaS Go Core `v0.1.3-beta.0`。

[快速开始](#快速开始) · [腾讯云 SDK 接入](#接入腾讯云-sdk) · [配置与刷新](#配置与刷新) · [贡献与测试](CONTRIBUTING.md)

[Core SDK](https://github.com/cloud-idaas/idaas-go-core-sdk)负责身份认证和 IDaaS Access Token 刷新；本适配器调用 PAM 并管理腾讯云 STS 的缓存与刷新。需要 API Key、JWT 或 Token 管理等 PAM 操作时，使用 [PAM Client](https://github.com/cloud-idaas/idaas-go-pam-client-sdk)。

## 快速开始

```sh
go get github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam
```

为 IDaaS 身份授权 PAM 角色。导出的配置使用 `urn:cloud:idaas:pam|.all`。仅需换取角色凭证时，可授权并使用细分作用域 `urn:cloud:idaas:pam|cloud_account_role:obtain_access_credential`。将 `CLOUD_IDAAS_CONFIG_PATH` 指向配置文件。使用客户端密钥认证时，通过 `authnConfiguration.clientSecretEnvVarName` 指定的环境变量提供密钥。[配置模板](samples/cloud_idaas.json)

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

在应用生命周期内复用提供者。需要指定 STS 有效期时，可调用 `GetTencentCloudCredentialsProviderWithOptions(roleArn, pam.WithDurationSeconds(1800))`。取值范围为 900 至 43200 秒，实际可请求上限受角色配置约束。省略此选项时使用 PAM 默认值。

## 接入腾讯云 SDK

- **CLS 等腾讯云 API**。示例调用 `p.GetCredentialsWithContext(ctx)`，用这份凭证签名单次操作，再将同一个 ctx 传给 CLS。对于长期复用的云客户端，可传入 `p.GetCredential()` 返回的凭证以自动轮转。签名回调无法接收请求的 context，等待凭证可能超过 CLS 请求时限，刷新失败时返回空凭证字段。[可运行的 CLS 示例](samples/list-cls-topics)
- **COS**。将 `cosadapter.GetTencentCloudCOSCredentialsProvider(roleArn, options...)` 的返回值作为 HTTP transport。若已有 PAM 提供者和连接池，可使用 `cosadapter.NewTransport(p, base)`。调用 `client.Service.Get` 时，将 `cos.BaseURL.ServiceURL` 设为 `https://service.cos.myqcloud.com`。transport 会检查目标地址，并在每次签名前获取同一份凭证快照。[可运行的 COS 示例](samples/list-cos-buckets)
- **COS 预签名链接**。将可信的 HTTPS 存储桶源地址传给 `transport.PresignURL(ctx, bucketURL, method, objectKey, ttl)`，签名截止时间会限制在本次签名凭证的到期时间内。COS 原生 `GetPresignedURL*` 方法绕过 HTTP transport，直接调用时需自行校验 HTTPS 并限制签名期限。链接带有会话授权，请勿写入日志。

完成身份配置并设置 `TENCENT_CLOUD_ROLE_ARN` 后，可运行 `go run ./samples/list-cls-topics` 或 `go run ./samples/list-cos-buckets`。示例支持 `TENCENT_CLOUD_REGION` 和可选的 `TENCENT_CLOUD_STS_DURATION_SECONDS`。

## 配置与刷新

`TencentCloudCredential` 的文本形式仅显示到期时间。请勿将云 SDK 原生凭据对象整体格式化或序列化到日志中。

便捷工厂默认要求 HTTPS；开发环境使用 HTTP 须在初始化 Core 时显式启用 `allowInsecureEndpoint`。切换实例时需提供该实例的凭据源。只显式传入 nil 凭据源会返回配置错误。

| 选项或方法 | 约定 |
| --- | --- |
| `NewIDaaSPamTencentCloudCredentialsProvider(options...)` | 指定 PAM 端点、实例和角色。可用 `WithOidcTokenProvider` 传入 OIDC 提供者，或用 `WithCredentialProvider` 传入 Core 凭据提供者。 |
| `WithConnectTimeout`、`WithReadTimeout` | 单位为毫秒，取值 2000 至 60000。零值使用默认值，分别为 5000 和 10000。便捷工厂继承 Core HTTP 配置与冻结的 `factory.GetProxyConfig()` 代理快照（`useHttpsProxy`/`httpsProxy` 或环境变量 `IDAAS_USE_HTTPS_PROXY`/`HTTPS_PROXY`）。通过 `WithHttpClient` 注入客户端时，由该客户端控制传输设置。 |
| `WithUseHttpsProxy`、`WithHttpsProxy` | 设置 PAM 请求的显式代理开关或地址。`WithHttpsProxy` 非空地址启用代理，空地址直连，后设置的选项覆盖先前设置。未显式配置的独立客户端在构造时解析环境代理。 |
| `WithUserAgentConfiguration` | 设置直接访问 PAM 时的 User-Agent 元数据。便捷工厂继承 Core 设置。请求头分别标识 Core、适配器及其模块版本。 |
| `GetCredentialsWithContext(ctx)` | 返回 STS 凭证副本。调用方可通过上下文限制等待共享刷新的时间，已过期的凭证会被拒绝。 |
| `WithFailureMode` | `enums.FailureModeStrict` 在等待刷新阶段透传失败。`enums.FailureModeLenient` 允许在刷新失败后使用尚未过期的缓存凭证。 |
| `WithStaleValueBehavior` | 支持既有的 `REFRESH`（默认）、`BLOCK` 和 `ALLOW`。两种策略选项同时传入时，最后设置的一项生效。`BLOCK` 下即使缓存已过期，刷新失败时仍返回刷新错误。 |
| `Close()` | 应用结束使用后可调用此方法释放提供者资源。 |

自定义 Core 传输未提供代理快照，且未显式设置 PAM 代理选项时，默认 PAM 客户端在构造时读取环境变量。要让 HTTPS PAM 请求走代理，请在创建凭据提供者前同时设置以下变量。

```sh
export IDAAS_USE_HTTPS_PROXY=true
export HTTPS_PROXY=http://proxy.example.com:8080
```

开关未设置或为 `false` 时，此回退路径使用直连。可用 `WithUseHttpsProxy(false)` 强制直连，用 `WithHttpsProxy` 指定代理，或用 `WithHttpClient` 提供自己的传输。

便捷工厂还会继承 Core 的 `httpConfiguration.unsafeIgnoreSslCert`，无需另设适配器选项。独立构造的提供者默认校验证书，`WithHttpClient` 注入的客户端自行管理证书校验。生产环境保持校验开启。这些设置作用于 PAM 请求，CLS 和 COS 业务传输需单独配置。

PAM 的 `accessCredentialExpiresAt`、STS 的 `expiration` 和 `expiredTime` 中，取已提供字段的最早时间作为刷新及过期依据。已提供的时间非法时会拒绝响应。PAM 返回已过期凭据时，本次刷新以 `ExpiredPamCredential` 失败。在等待刷新阶段，STRICT 返回该错误，LENIENT 可返回仍有效的旧凭据。

排查刷新失败时，可检查错误链中 Core `CredentialError` 的错误码。

- `OidcTokenError` 表示 OIDC 取票失败，底层的 `ClientError` 或 `ServerError` 可能来自令牌端点。
- `PamApiError` 表示 PAM 服务返回了错误响应。通过 `errors.As` 匹配对应的 Core `ClientError` 或 `ServerError`，读取 PAM 业务码和请求 ID。已有的 `CredentialError` 处理逻辑仍可使用 `PamApiError`。

## `v0.1.3-beta.0` 升级说明与 STS 重试

自定义凭据提供者返回的 OAuth 错误即使缺少重试元数据，脱敏后也会保留 4xx 状态。对于无法识别的错误码，HTTP 429 表示限流，HTTP 401 和 403 表示授权拒绝。

将 `github.com/cloud-idaas/idaas-go-core-sdk/errors` 导入为 `coreerrors`。请将依赖 `PamApiError` 等兜底码的分支改为检查 `coreerrors.Classify(err)` 的 `Kind`、`StatusCode`、`ErrorCode` 和 `RequestId`。PAM 保留格式合法的服务端错误码，优先从响应体提取请求 ID，再查 `X-IDaaS-Request-Id` 等响应头。仍可用标准库 `errors.As` 匹配 4xx 的 `ClientError` 和 5xx 的 `ServerError`。POP 返回 HTTP 200、`code=401` 且缺少角色凭据时按 401 处理。

HTTP 500 `InvalidParameter.OverLimit` 或 `RequestLimitExceeded` 允许 STS 短重试。同为 HTTP 500 的 `UnauthorizedOperation` 不会重试，请检查角色权限。可用 `coreerrors.IsThrottling(err)` 区分限流。`coreerrors.IsRetryable(err)` 也包含瞬态错误。

- **冷启动或硬过期**时，只有限流才触发短重试。并发调用共享一轮刷新，首次请求后最多重试 3 次。Equal Jitter 等待依次为 150–300、300–600、550–1100 毫秒，实际等待时间取该退避值、Token 剩余冷却时间和有效 `Retry-After` 中的最大值。2 秒预算限制可安排的退避。延迟唤醒会消耗后续等待额度，已安排的重试仍可在 3500 毫秒软预算和调用期限内发起。
- **超时预算**从首次请求起计入网络耗时和实际睡眠。若计划等待将使总耗时达到 3500 毫秒软预算，则不再睡眠。发请求前再检查一次，预算耗尽即停止重试。在途请求仍受原有超时约束，跨过预算后返回的有效结果仍可写入。单个调用方等待超时不取消共享刷新。自定义 HTTP 客户端请勿叠加自动重试。
- **有效期内**续期失败保留有效凭据，本轮不等待重试。预取失败时两种模式均可继续使用有效值。进入 `stale` 后，刷新失败或仍在冷却时仅 `LENIENT` 可回退，`STRICT` 返回错误。两种模式均不交付过期值。
- **冷却期间**不发请求。从未成功缓存时没有本地冷却。续期或抢救失败时，本地冷却基准依次为 1、2、4、8、10 秒，叠加 0–20% 正抖动。首次硬过期只重置一次本地冷却和计数，限流或 HTTP 503/429 的有效 `Retry-After` 仍生效，最长 60 秒。服务端允许后，首个请求发起抢救，失败后从 1 秒基准重新冷却，成功写入后重置。

## 升级说明

- `GetOIDCToken() string` 已废弃，返回空字符串。显式注入 OIDC 凭据源时，调用其 `GetOidcTokenWithContext(ctx)` 为当前操作取票并处理错误。
- 现有 `GetTencentCloudCredentialsProvider(roleArn)`、`GetCredentials()` 和有效期选项均可继续使用。若应用曾以 `CredentialError` 判断构造时缺少必填参数，请改为检查 Core 的 `ConfigError`。
- 自定义 OIDC 提供者需实现 `GetOidcTokenWithContext(ctx)`，可用 `factory.Init` 或 `InitWithConfig` 完成初始化。

[贡献、测试与发布指南](CONTRIBUTING.md) · [变更记录](CHANGELOG.md) · [私下报告安全问题](SECURITY.md) · [Apache License 2.0](LICENSE)
