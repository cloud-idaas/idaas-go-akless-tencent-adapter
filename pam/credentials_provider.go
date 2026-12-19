package pam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"strconv"
	"strings"
	"time"

	adapterconstants "github.com/cloud-idaas/idaas-go-akless-tencent-adapter/constants"
	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/domain"
	"github.com/cloud-idaas/idaas-go-core-sdk/cache"
	"github.com/cloud-idaas/idaas-go-core-sdk/config"
	sdkconstants "github.com/cloud-idaas/idaas-go-core-sdk/constants"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	"github.com/cloud-idaas/idaas-go-core-sdk/enums"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
	sdkhttp "github.com/cloud-idaas/idaas-go-core-sdk/http"
	"github.com/cloud-idaas/idaas-go-core-sdk/provider"
	"github.com/cloud-idaas/idaas-go-core-sdk/retry"
	"github.com/cloud-idaas/idaas-go-core-sdk/util"
)

// 超时默认值与合法区间均取自核心 SDK 的单一来源（constants.Default*TimeoutMs 与
// config 校验的 [2000,60000]ms），避免适配器另立一套口径后与核心 SDK 分叉：
// 下界 2s 防 DNS 抖动误超时，上界 60s 防 PAM 局部故障放大成整进程阻塞。
const (
	defaultConnectTimeout = sdkconstants.DefaultConnectTimeoutMs
	defaultReadTimeout    = sdkconstants.DefaultReadTimeoutMs
	minTimeoutMs          = 2000
	maxTimeoutMs          = 60000
)

// IDaaSPamTencentCloudCredentialsProvider 通过 IDaaS PAM Developer API 用 OIDC Token
// 换取腾讯云 STS 临时凭证（SecretId / SecretKey / Token），供腾讯云 SDK 使用。
//
// 缓存凭据可供多个客户端并发使用。STRICT 模式传播同步刷新失败，LENIENT 仅在原凭据仍有效时回退。
type IDaaSPamTencentCloudCredentialsProvider struct {
	durationSeconds      *int
	roleArn              string
	oidcTokenProvider    provider.OidcTokenProvider
	connectTimeout       int
	readTimeout          int
	idaasInstanceId      string
	developerApiEndpoint string
	developerApiPath     string
	httpClient           sdkhttp.HttpClient
	userAgent            string
	supplier             *cache.CachedResultSupplier[*domain.TencentCloudCredential]
}

// String redacts the provider's dependencies and configuration in diagnostics.
func (IDaaSPamTencentCloudCredentialsProvider) String() string {
	return "IDaaSPamTencentCloudCredentialsProvider{redacted}"
}

// GoString redacts the provider in Go-syntax diagnostics.
func (p IDaaSPamTencentCloudCredentialsProvider) GoString() string { return p.String() }

// CredentialsProviderOption 配置 IDaaSPamTencentCloudCredentialsProvider 的函数式选项。
type CredentialsProviderOption func(*credentialsProviderConfig)

// credentialsProviderConfig 是 functional option 的内部配置载体。
type credentialsProviderConfig struct {
	failureMode            *enums.FailureMode
	durationSeconds        *int
	userAgentConfiguration *config.HttpConfiguration
	developerApiEndpoint   string
	idaasInstanceId        string
	oidcTokenProvider      provider.OidcTokenProvider
	credentialProvider     provider.IDaaSCredentialProvider
	credentialSourceSet    bool
	requireHTTPS           bool
	roleArn                string
	connectTimeout         int
	readTimeout            int
	httpClient             sdkhttp.HttpClient // WithHttpClient 注入（高级用法/测试打桩）
	staleValueBehavior     enums.StaleValueBehavior
	tlsSkipVerify          bool // 仅由便捷入口从核心 SDK 配置透传，不对外暴露开关
	useHttpsProxy          *bool
	httpsProxy             *string
}

// WithDeveloperApiEndpoint accepts a host or an HTTP(S) URL. Bare hosts use HTTPS.
func WithDeveloperApiEndpoint(endpoint string) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.developerApiEndpoint = endpoint
	}
}

// WithIdaasInstanceId 设置 IDaaS 实例 ID。
func WithIdaasInstanceId(instanceId string) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.idaasInstanceId = instanceId
	}
}

// WithOidcTokenProvider 设置 OIDC Token 提供者（通常由核心 SDK 凭证提供者经
// oidcTokenAdapter 桥接而来，测试中可直接注入桩实现）。
func WithOidcTokenProvider(p provider.OidcTokenProvider) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.oidcTokenProvider = nonNilCredential(p)
		c.credentialSourceSet = true
	}
}

// WithCredentialProvider uses a Core credential provider as the PAM bearer-token source.
// An explicit non-nil WithOidcTokenProvider takes precedence in either option order.
func WithCredentialProvider(p provider.IDaaSCredentialProvider) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.credentialProvider = nonNilCredential(p)
		c.credentialSourceSet = true
	}
}

// WithRoleArn 设置云账号角色外部标识（roleArn）。
func WithRoleArn(roleArn string) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.roleArn = roleArn
	}
}

// WithDurationSeconds requests a PAM STS lifetime of 900 to 43200 seconds.
// Omit this option to use the service default. Zero is outside the supported range.
func WithDurationSeconds(seconds int) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.durationSeconds = &seconds
	}
}

// WithConnectTimeout 设置连接超时（毫秒）。0 表示用默认值；合法区间 [2000, 60000]，
// 越界在构造期以 ConnectTimeoutNotValid 拒绝（与核心 SDK 配置校验同口径，不再静默接受）。
func WithConnectTimeout(timeout int) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.connectTimeout = timeout
	}
}

// WithReadTimeout 设置读取超时（毫秒）。0 表示用默认值；合法区间 [2000, 60000]，
// 越界在构造期以 ReadTimeoutNotValid 拒绝。
func WithReadTimeout(timeout int) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.readTimeout = timeout
	}
}

// WithHttpClient 注入自定义 HTTP 客户端（高级用法：代理、mTLS、自签名证书跳过校验、
// trace 透传等）。注入后适配器不再自建客户端，超时/TLS/trace 全部由宿主客户端负责——
// 与核心 SDK factory.WithHttpClient 的规则一致（"外部注入的 client 自行负责 trace 透传"）。
//
// 想要 trace 连续性，直接把配好的默认客户端交进来即可：
//
//	sdkhttp.NewDefaultHttpClient(5000, 10000).WithTracePropagator(myPropagator)
//
// 也是唯一的外部注入点：适配器**不提供**任何关闭 TLS 证书校验的公开选项，
// 需要跳过校验必须由宿主自己构造 http.Client（责任显式落在宿主侧）。
func WithHttpClient(client sdkhttp.HttpClient) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.httpClient = client
	}
}

// WithFailureMode controls refresh failures while a cached credential is still valid.
// If WithStaleValueBehavior is also supplied, the last option takes precedence.
func WithFailureMode(mode enums.FailureMode) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.failureMode = &mode
		c.staleValueBehavior = ""
	}
}

// WithStaleValueBehavior selects the legacy BLOCK, ALLOW, or REFRESH cache policy.
// An empty value selects REFRESH. WithFailureMode can override this option.
func WithStaleValueBehavior(behavior enums.StaleValueBehavior) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.staleValueBehavior = behavior
		c.failureMode = nil
	}
}

// withUnsafeIgnoreSSLCert 透传租户级 httpConfiguration.unsafeIgnoreSslCert。
//
// 刻意不对外暴露：该值只可能来自核心 SDK 配置，而宿主一旦 factory.WithTLSEnforcement()，
// unsafeIgnoreSslCert=true 会在 Initialize 阶段被硬拒（InsecureTLSDisallowed），
// 因此从工厂读到的值天然不会绕过 enforcement。全参构造器的用户若确有需要，
// 用 WithHttpClient 自带客户端，把"是否跳过校验"的决定权明确留在自己代码里。
func withUnsafeIgnoreSSLCert(skip bool) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.tlsSkipVerify = skip
	}
}

// WithUseHttpsProxy enables or disables explicit HTTPS proxy routing for PAM HTTPS requests.
func WithUseHttpsProxy(enabled bool) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		c.useHttpsProxy = &enabled
	}
}

// WithHttpsProxy sets the proxy URL and enables proxy routing for a non-empty URL.
// An empty URL selects direct routing. Later options override earlier settings.
func WithHttpsProxy(proxyURL string) CredentialsProviderOption {
	return func(c *credentialsProviderConfig) {
		enabled := proxyURL != ""
		c.useHttpsProxy = &enabled
		c.httpsProxy = &proxyURL
	}
}

// NewIDaaSPamTencentCloudCredentialsProvider creates a provider for an explicit PAM
// endpoint, instance ID and role. Supply the identity with WithCredentialProvider or WithOidcTokenProvider.
func NewIDaaSPamTencentCloudCredentialsProvider(opts ...CredentialsProviderOption) (*IDaaSPamTencentCloudCredentialsProvider, error) {
	return newTencentCloudCredentialsProvider(applyCredentialsProviderOptions(opts))
}

func applyCredentialsProviderOptions(opts []CredentialsProviderOption) *credentialsProviderConfig {
	cfg := &credentialsProviderConfig{
		connectTimeout: defaultConnectTimeout,
		readTimeout:    defaultReadTimeout,
	}
	for _, opt := range opts {
		opt(cfg)
	}
	return cfg
}

func newTencentCloudCredentialsProvider(cfg *credentialsProviderConfig) (*IDaaSPamTencentCloudCredentialsProvider, error) {
	if cfg.failureMode != nil && *cfg.failureMode != enums.FailureModeStrict && *cfg.failureMode != enums.FailureModeLenient {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "failureMode must be STRICT or LENIENT", nil)
	}
	const minDurationSeconds, maxDurationSeconds = 900, 43200
	if cfg.durationSeconds != nil && (*cfg.durationSeconds < minDurationSeconds || *cfg.durationSeconds > maxDurationSeconds) {
		message := fmt.Sprintf("durationSeconds must be between %d and %d, got %d",
			minDurationSeconds, maxDurationSeconds, *cfg.durationSeconds)
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, message, nil)
	}
	if cfg.roleArn == "" {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "roleArn cannot be empty", nil)
	}
	if cfg.oidcTokenProvider == nil && cfg.credentialProvider != nil {
		cfg.oidcTokenProvider = &oidcTokenAdapter{credProvider: cfg.credentialProvider}
	}
	if cfg.oidcTokenProvider == nil {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "oidcTokenProvider cannot be nil", nil)
	}
	if cfg.idaasInstanceId == "" {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "idaasInstanceId cannot be empty", nil)
	}
	trimmedEndpoint := strings.Trim(cfg.developerApiEndpoint, " ")
	if trimmedEndpoint == "" || hasControlChars(trimmedEndpoint) {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "developerApiEndpoint cannot be empty or contain control characters", nil)
	}
	endpoint := strings.TrimRight(util.NormalizeEndpointWithSecurity(trimmedEndpoint, true), "/")
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.Port() == "0" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "developerApiEndpoint must be an HTTP(S) endpoint with a host", nil)
	}
	if cfg.requireHTTPS && u.Scheme == "http" {
		return nil, sdkerrors.NewConfigError(sdkconstants.InsecureTLSDisallowed, "HTTP PAM endpoint requires allowInsecureEndpoint in Core configuration", nil)
	}
	// 超时区间校验与核心 SDK config 校验同口径：0 = 未设置（回默认值），
	// 非零值必须落在 [2000,60000]ms。核心 SDK 只兜 <=0，越界的大值此前会被静默接受，
	// 例如 readTimeout=600000 让一次 PAM 故障阻塞业务线程 10 分钟。
	if err := validateTimeout("connectTimeout", cfg.connectTimeout, sdkconstants.ConnectTimeoutNotValid); err != nil {
		return nil, err
	}
	if err := validateTimeout("readTimeout", cfg.readTimeout, sdkconstants.ReadTimeoutNotValid); err != nil {
		return nil, err
	}
	if cfg.connectTimeout == 0 {
		cfg.connectTimeout = defaultConnectTimeout
	}
	if cfg.readTimeout == 0 {
		cfg.readTimeout = defaultReadTimeout
	}
	// stale 策略：空值归一化为 REFRESH（与核心 SDK 归一化行为一致，零回归）。
	staleBehavior := cfg.staleValueBehavior
	if staleBehavior == "" {
		staleBehavior = enums.StaleValueBehaviorRefresh
	}
	switch staleBehavior {
	case enums.StaleValueBehaviorBlock, enums.StaleValueBehaviorAllow, enums.StaleValueBehaviorRefresh:
	default:
		return nil, sdkerrors.NewCredentialError(sdkconstants.InvalidStaleValueBehavior,
			"staleValueBehavior must be one of BLOCK / ALLOW / REFRESH, got: "+string(staleBehavior), nil)
	}

	userAgent, err := sdkhttp.BuildUserAgentWithModule(cfg.userAgentConfiguration, adapterModulePath, sdkVersion)
	if err != nil {
		return nil, err
	}
	httpClient, err := newHTTPClient(cfg)
	if err != nil {
		return nil, err
	}
	p := &IDaaSPamTencentCloudCredentialsProvider{
		userAgent:            userAgent,
		durationSeconds:      cfg.durationSeconds,
		roleArn:              cfg.roleArn,
		oidcTokenProvider:    cfg.oidcTokenProvider,
		connectTimeout:       cfg.connectTimeout,
		readTimeout:          cfg.readTimeout,
		idaasInstanceId:      cfg.idaasInstanceId,
		developerApiEndpoint: endpoint,
		// PathEscape 防御性转义 instanceId，避免异常输入破坏 URL path 结构。
		developerApiPath: fmt.Sprintf(adapterconstants.ObtainAccessCredentialPath, url.PathEscape(cfg.idaasInstanceId)),
		httpClient:       httpClient,
	}

	p.supplier = cache.NewCachedResultSupplier(p.refreshCredential, staleBehavior).WithColdStartThrottlingRetry(true).WithSafeBackoffDiagnostics()
	if cfg.failureMode != nil {
		p.supplier.WithTokenPolicy(*cfg.failureMode)
	}

	return p, nil
}

// newHTTPClient 解析 HTTP 客户端：优先用注入的（WithHttpClient），否则按核心 SDK
// factory 同款路径自建默认客户端（超时 + 租户级 TLS 开关 + 代理配置一并透传）。
func newHTTPClient(cfg *credentialsProviderConfig) (sdkhttp.HttpClient, error) {
	if cfg.httpClient != nil {
		return cfg.httpClient, nil
	}
	return sdkhttp.NewDefaultHttpClientWithProxy(&config.HttpConfiguration{
		ConnectTimeout:      cfg.connectTimeout,
		ReadTimeout:         cfg.readTimeout,
		UnsafeIgnoreSSLCert: cfg.tlsSkipVerify,
	}, &config.ProxyConfiguration{
		UseHttpsProxy: cfg.useHttpsProxy,
		HttpsProxy:    cfg.httpsProxy,
	})
}

// validateTimeout 校验超时取值：0 表示未设置（由核心 SDK 回默认值），
// 非零值必须落在 [minTimeoutMs, maxTimeoutMs]，否则按核心 SDK 的错误码返回。
func validateTimeout(field string, value int, code string) error {
	if value == 0 {
		return nil
	}
	if value < minTimeoutMs || value > maxTimeoutMs {
		return sdkerrors.NewCredentialError(code,
			fmt.Sprintf("%s must be in [%d, %d] ms, got: %d", field, minTimeoutMs, maxTimeoutMs, value), nil)
	}
	return nil
}

// GetCredentials 返回腾讯云临时凭证（命中缓存或直接触发刷新）。
//
// 等价于 GetCredentialsWithContext(context.Background())。请求链路中优先使用带 ctx 的
// 版本，以便调用方取消/超时时及时结束等待。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetCredentials() (*domain.TencentCloudCredential, error) {
	return p.GetCredentialsWithContext(context.Background())
}

// GetCredentialsWithContext returns a copy of a valid STS credential. Concurrent
// callers can share a refresh. Canceling ctx ends this caller's wait while an
// in-flight refresh can continue. A nil context uses context.Background().
func (p *IDaaSPamTencentCloudCredentialsProvider) GetCredentialsWithContext(ctx context.Context) (*domain.TencentCloudCredential, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if err := ctx.Err(); err != nil {
		return nil, canceledCredentialRequest(err)
	}
	result, err := p.supplier.GetWithContextAndCause(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, canceledCredentialRequest(ctxErr)
	}
	// ErrStaleCredentialReturned 是核心 SDK "刷新失败但把过期旧值交回调用方"的降级信号，
	// 不是硬错误：交给下面的过期校验统一转成 CredentialExpired，保持适配器错误语义稳定。
	if err != nil && !errors.Is(err, cache.ErrStaleCredentialReturned) {
		return nil, err
	}
	// 取时点统一用核心 SDK 的可注入时钟（cache.GetClock()），与 CachedResultSupplier 判定
	// stale/expired 所用的时钟源保持一致；默认时钟即系统时钟，生产行为不变。
	if result == nil || result.Value == nil || !result.Value.Expiration.After(cache.GetClock().Now()) {
		return nil, sdkerrors.NewCredentialError(adapterconstants.CredentialExpired,
			"cached Tencent Cloud credential has expired and PAM refresh is unavailable", err)
	}
	// 返回缓存凭证的副本：result.Value 指向缓存内部同一结构体，若调用方对返回值做字段
	// 赋值（如 cred.SecretId = ...）会直接污染缓存。TencentCloudCredential 字段均为
	// string / time.Time（无可变 slice/map/指针），浅拷贝即足以隔离。代价仅一次小对象拷贝，
	// 相对"缓存被调用方误改导致后续请求拿到脏凭证"的风险可忽略。
	clone := *result.Value
	return &clone, nil
}

// refreshCredential 调用 PAM Developer API 换取新的腾讯云临时凭证（缓存刷新回调）。
//
// ctx 由核心 SDK 的 CachedResultSupplier 注入：同步刷新与后台预取共用同一个"宿主 baseCtx
// + asyncRefreshTimeout"派生的刷新 ctx。本方法把它继续透传给 OIDC 获取与 PAM HTTP 调用，
// 使整条刷新链路受统一超时/取消约束，而不只靠 connect/read 两段分段超时兜底。
func (p *IDaaSPamTencentCloudCredentialsProvider) refreshCredential(
	ctx context.Context,
) (*cache.RefreshResult[*domain.TencentCloudCredential], error) {
	// nil ctx 兜底：refreshFunc 由核心 SDK 调用，正常不会传 nil；防御自定义调用方/测试直调。
	if ctx == nil {
		ctx = context.Background()
	}

	// 1. 从核心 SDK 获取 OIDC Token（AccessToken）作为 Bearer Token。
	//    ctx 交给 provider，使其可取消/限时核心 SDK 内的 Token Endpoint / 元数据服务调用。
	token, err := p.oidcTokenProvider.GetOidcTokenWithContext(ctx)
	if err != nil {
		return nil, sdkerrors.NewCredentialError(adapterconstants.OidcTokenError, "failed to get OIDC token", safeCredentialCause(err))
	}
	if token == "" {
		return nil, sdkerrors.NewCredentialError(adapterconstants.OidcTokenError,
			"OIDC token is empty, check core SDK credential provider configuration", nil)
	}

	// 2. 构建 PAM 请求：GET {endpoint}{path}?cloudAccountRoleExternalId={roleArn}
	queryParams := url.Values{}
	queryParams.Set(adapterconstants.CloudAccountRoleExternalId, p.roleArn)
	if p.durationSeconds != nil {
		queryParams.Set(adapterconstants.DurationSeconds, strconv.Itoa(*p.durationSeconds))
	}

	requestURL := p.developerApiEndpoint + p.developerApiPath

	headers := map[string]string{
		sdkconstants.HeaderAuthorization: "Bearer " + token,
		sdkconstants.HeaderUserAgent:     p.userAgent,
		sdkconstants.HeaderAccept:        sdkconstants.ContentTypeJson,
	}

	httpRequest := &sdkdomain.HttpRequest{
		Method:      enums.HttpMethodGet,
		URL:         requestURL,
		Headers:     headers,
		QueryParams: queryParams,
	}

	// 3. 执行 HTTP 调用（ExecuteContext 透传 ctx，支持请求级取消与 deadline）。
	httpResponse, retryMetadata, err := sdkhttp.ExecuteContextWithRetryMetadata(p.httpClient, ctx, httpRequest)
	if err != nil {
		return nil, sdkerrors.WithRetryMetadata(sdkerrors.NewCredentialError(adapterconstants.HttpError, "failed to call PAM API", safeCredentialCause(err)), retryMetadata)
	}

	// 4. 保留错误分类、业务码与请求 ID，不回显响应体。
	if httpResponse.IsEmbeddedPopUnauthorized(adapterconstants.CloudAccountRoleAccessCredential) {
		err := sdkerrors.NewClientError("401", "PAM API returned status 401", nil).WithRequestId(httpResponse.RequestId())
		return nil, sdkerrors.WithRetryMetadata(err, retry.Snapshot(401, nil))
	}
	if !httpResponse.IsSuccess() {
		return nil, sdkerrors.WithRetryMetadata(pamAPIError(httpResponse), retryMetadata)
	}

	// 5. 解析响应：cloudAccountRoleAccessCredential.tencentCloudStsToken。
	var responseMap map[string]interface{}
	if err := json.Unmarshal(httpResponse.Body, &responseMap); err != nil {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError, "failed to parse PAM response", nil)
	}

	accessCredential, ok := responseMap[adapterconstants.CloudAccountRoleAccessCredential]
	if !ok {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError,
			"PAM response missing '"+adapterconstants.CloudAccountRoleAccessCredential+"' field", nil)
	}

	accessCredentialMap, ok := accessCredential.(map[string]interface{})
	if !ok {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError,
			"PAM response field '"+adapterconstants.CloudAccountRoleAccessCredential+"' is not a JSON object", nil)
	}

	stsToken, ok := accessCredentialMap[adapterconstants.TencentCloudStsToken]
	if !ok {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError,
			"PAM response missing '"+adapterconstants.TencentCloudStsToken+"' field", nil)
	}

	stsTokenMap, ok := stsToken.(map[string]interface{})
	if !ok {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError,
			"PAM response field '"+adapterconstants.TencentCloudStsToken+"' is not a JSON object", nil)
	}

	secretId, _ := stsTokenMap[adapterconstants.TencentCloudSecretId].(string)
	secretKey, _ := stsTokenMap[adapterconstants.TencentCloudSecretKey].(string)
	tokenStr, _ := stsTokenMap[adapterconstants.TencentCloudToken].(string)

	if secretId == "" || secretKey == "" || tokenStr == "" {
		// 仅说明缺失字段名，不外吐原始 body——2xx 响应体包含已下发的临时凭证，
		// 把整包拼进 error message 会让凭据随错误对象外溢到上游日志/可观测链路。
		var missing []string
		if secretId == "" {
			missing = append(missing, adapterconstants.TencentCloudSecretId)
		}
		if secretKey == "" {
			missing = append(missing, adapterconstants.TencentCloudSecretKey)
		}
		if tokenStr == "" {
			missing = append(missing, adapterconstants.TencentCloudToken)
		}
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError,
			fmt.Sprintf("PAM response has empty Tencent Cloud STS fields: %s", strings.Join(missing, ", ")), nil)
	}

	expiration, err := credentialExpiration(accessCredentialMap, stsTokenMap)
	if err != nil {
		return nil, err
	}

	now := cache.GetClock().Now()
	if !expiration.After(now) {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ExpiredPamCredential, "PAM returned an already-expired credential", nil)
	}

	credential := &domain.TencentCloudCredential{
		SecretId:   secretId,
		SecretKey:  secretKey,
		Token:      tokenStr,
		Expiration: expiration,
	}

	refreshResult, err := cache.NewRefreshResultWithExpiration(credential, now, expiration)
	if err != nil {
		return nil, sdkerrors.NewCredentialError(adapterconstants.ParseError, "failed to build cached refresh result", nil)
	}
	return &refreshResult, nil
}

func canceledCredentialRequest(cause error) error {
	return sdkerrors.NewCacheError(sdkconstants.ClientRequestCanceled, "credential request canceled or deadline exceeded", safeCredentialCause(cause))
}

var safeTransportMessages = map[string]string{
	sdkconstants.ConnectTimeOut:     "Connect Timeout",
	sdkconstants.ReadTimeOut:        "Read Timeout",
	sdkconstants.TlsHandshakeFailed: "TLS handshake or certificate verification failed",
	sdkconstants.ProxyError:         "Proxy connection or tunnel negotiation failed",
	sdkconstants.ProxyConnectError:  "Proxy connection timed out",
	sdkconstants.DnsLookupFailed:    "DNS resolution failed",
	sdkconstants.ConnectionReset:    "Connection reset by peer",
	sdkconstants.ConnectionRefused:  "Connection refused",
	sdkconstants.ConnectError:       "Connection failed",
	sdkconstants.ResponseTruncated:  "Response body truncated",
	sdkconstants.ResponseTooLarge:   "Response body exceeded size limit",
	sdkconstants.InvalidURL:         "Invalid request URL",
}

// safeCredentialCause retains cancellation semantics and sanitized detached SDK
// failure classifications without leaking upstream messages, URLs, or credentials.
func safeCredentialCause(err error) (result error) {
	defer func() { result = sdkerrors.CopyRetryMetadata(result, err) }()
	causes := collectCredentialCauses(err, nil)
	var sentinelCause error
	for _, cause := range causes {
		matcher, hasMatcher := cause.(interface{ Is(error) bool })
		if cause == context.Canceled || (hasMatcher && matcher.Is(context.Canceled)) {
			sentinelCause = context.Canceled
			break
		}
		if cause == context.DeadlineExceeded || (hasMatcher && matcher.Is(context.DeadlineExceeded)) {
			sentinelCause = context.DeadlineExceeded
		}
	}

	// An upstream SDK error can wrap backoff without carrying its classification.
	for _, cause := range causes {
		if backoff, ok := cause.(*sdkerrors.CacheError); ok && backoff.Code == cache.ErrRefreshInBackoff.Code {
			return sdkerrors.NewCacheError(cache.ErrRefreshInBackoff.Code, cache.ErrRefreshInBackoff.Message,
				safeClassifiedCredentialCause(collectCredentialCauses(backoff.Cause, nil), sentinelCause))
		}
	}
	return safeClassifiedCredentialCause(causes, sentinelCause)
}

// collectCredentialCauses visits both forms of Unwrap in the order used by
// errors.Is and errors.As. The node limit bounds cyclic or unusually wide trees.
func collectCredentialCauses(err error, causes []error) []error {
	const maxCauses = 32
	if nonNilCredential(err) == nil || len(causes) == maxCauses {
		return causes
	}
	causes = append(causes, err)
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, child := range wrapped.Unwrap() {
			if len(causes) == maxCauses {
				break
			}
			causes = collectCredentialCauses(child, causes)
		}
	case interface{ Unwrap() error }:
		causes = collectCredentialCauses(wrapped.Unwrap(), causes)
	}
	return causes
}

func safeClassifiedCredentialCause(causes []error, sentinelCause error) error {
	var fallback *sdkerrors.CredentialError
	for _, cause := range causes {
		if sanitized := sanitizeClassifiedSDKError(cause, sentinelCause); sanitized != nil {
			if credErr, ok := sanitized.(*sdkerrors.CredentialError); ok {
				if fallback == nil {
					fallback = credErr
				}
			} else {
				return sanitized
			}
		}
	}
	if fallback != nil {
		return fallback
	}
	return sentinelCause
}

func sanitizeClassifiedSDKError(err error, sentinelCause error) error {
	safeCode := func(raw string, status int, defaultCode string) string {
		if sdkerrors.IsBoundedErrorCode(raw) {
			return raw
		}
		if status >= 400 && status <= 599 {
			return strconv.Itoa(status)
		}
		return defaultCode
	}
	safeStatus := func(status int) int {
		if status >= 100 && status <= 599 {
			return status
		}
		return 0
	}
	reqID := ""
	if candidate := sdkerrors.RequestIdOf(err); len(candidate) <= 128 && sdkerrors.IsValidRequestId(candidate) {
		reqID = candidate
	}

	switch e := err.(type) {
	case *sdkerrors.HttpError:
		if e == nil {
			return nil
		}
		status := safeStatus(e.StatusCode)
		if msg, ok := safeTransportMessages[e.Code]; ok {
			return sdkerrors.NewHttpError(e.Code, msg, status, sentinelCause).WithRequestId(reqID)
		}
		code := safeCode(e.Code, status, "HttpRequestFailed")
		return sdkerrors.NewHttpError(code, "HTTP request failed", status, sentinelCause).WithRequestId(reqID)
	case *sdkerrors.OAuth2Error:
		if e == nil {
			return nil
		}
		status := safeStatus(e.HTTPStatus)
		// OAuth2Error carries the original 4xx status even if the source has
		// no HTTP scheduling snapshot (for example, a custom provider).
		if status == 0 || (status >= 400 && status < 500) {
			return e.Sanitized(sentinelCause).WithRequestId(reqID)
		}
		code := safeCode(e.OAuthCode, status, "OAuthRequestFailed")
		if status >= 500 {
			return sdkerrors.NewServerError(code, "OAuth2 token request failed", status, sentinelCause).WithRequestId(reqID)
		}
		return sdkerrors.NewClientError(code, "OAuth2 token request failed", sentinelCause).WithRequestId(reqID)
	case *sdkerrors.ServerError:
		if e == nil {
			return nil
		}
		status := safeStatus(e.StatusCode)
		return sdkerrors.NewServerError(safeCode(e.Code, status, "ServerError"), "Server request failed", status, sentinelCause).WithRequestId(reqID)
	case *sdkerrors.ClientError:
		if e == nil {
			return nil
		}
		return sdkerrors.NewClientError(safeCode(e.Code, 0, "ClientError"), "Client request failed", sentinelCause).WithRequestId(reqID)
	case *sdkerrors.ConfigError:
		if e == nil {
			return nil
		}
		return sdkerrors.NewConfigError(safeCode(e.Code, 0, "InvalidConfiguration"), "Invalid configuration", sentinelCause).WithRequestId(reqID)
	case *sdkerrors.ConcurrentOperationError:
		if e == nil {
			return nil
		}
		return sdkerrors.NewConcurrentOperationError("Concurrent credential refresh failed", sentinelCause).WithRequestId(reqID)
	case *sdkerrors.CacheError:
		if e == nil {
			return nil
		}
		return sdkerrors.NewCredentialError(safeCode(e.Code, 0, "CacheRefreshFailed"), "Credential cache refresh failed", sentinelCause).WithRequestId(reqID)
	case *sdkerrors.CredentialError:
		if e == nil {
			return nil
		}
		return sdkerrors.NewCredentialError(safeCode(e.Code, 0, "CredentialRequestFailed"), "Credential acquisition failed", sentinelCause).WithRequestId(reqID)
	default:
		return nil
	}
}

// parseUTCDate accepts RFC3339 (including fractional seconds) and legacy space-separated dates.
func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

func parseUTCDate(dateStr string) (time.Time, error) {
	if dateStr == "" {
		return time.Time{}, fmt.Errorf("empty expiration date")
	}
	formats := []string{
		time.RFC3339,                    // 2006-01-02T15:04:05Z07:00（含可选小数秒，覆盖 Z 与 +00:00）
		time.RFC3339Nano,                // 2006-01-02T15:04:05.999999999Z07:00（带可选小数秒）
		"2006-01-02 15:04:05",           // 空格分隔，无小数秒
		"2006-01-02 15:04:05.999999999", // 空格分隔，带可选小数秒
	}
	for _, format := range formats {
		if t, err := time.Parse(format, dateStr); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("invalid expiration date")
}

// Close 释放 provider 持有的资源。
//
// 幂等，可安全多次调用；调用后 provider 仍可继续使用（会按需重新刷新）。
// 核心 SDK v0.1.0-beta.1 起 CachedResultSupplier 暴露 Close()（释放可选的预取策略，
// 未注入策略时为 no-op），同时 http.ResourceCloser 可回收连接池空闲连接。
func (p *IDaaSPamTencentCloudCredentialsProvider) Close() error {
	if p == nil {
		return nil
	}
	if closer, ok := p.httpClient.(sdkhttp.ResourceCloser); ok {
		closer.CloseIdleConnections()
	}
	if p.supplier != nil {
		return p.supplier.Close()
	}
	return nil
}

// GetRoleArn 返回云账号角色外部标识（roleArn）。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetRoleArn() string {
	return p.roleArn
}

// GetOIDCToken returns an empty string.
//
// Deprecated: Obtain an access token directly from the configured Core credential provider.
func (p *IDaaSPamTencentCloudCredentialsProvider) GetOIDCToken() string {
	return ""
}

// GetIdaasInstanceId 返回 IDaaS 实例 ID。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetIdaasInstanceId() string {
	return p.idaasInstanceId
}

// GetDeveloperApiEndpoint 返回 PAM Developer API 端点。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetDeveloperApiEndpoint() string {
	return p.developerApiEndpoint
}

// GetConnectTimeout 返回连接超时（毫秒）。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetConnectTimeout() int {
	return p.connectTimeout
}

// GetReadTimeout 返回读取超时（毫秒）。
func (p *IDaaSPamTencentCloudCredentialsProvider) GetReadTimeout() int {
	return p.readTimeout
}
