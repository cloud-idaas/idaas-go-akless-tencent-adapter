package pam

import (
	"context"
	"errors"
	"reflect"
	"strings"

	adapterconstants "github.com/cloud-idaas/idaas-go-akless-tencent-adapter/constants"
	sdkconstants "github.com/cloud-idaas/idaas-go-core-sdk/constants"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
	"github.com/cloud-idaas/idaas-go-core-sdk/factory"
	"github.com/cloud-idaas/idaas-go-core-sdk/provider"
)

// oidcTokenAdapter 将核心 SDK 的 IDaaSCredentialProvider 适配为 OidcTokenProvider。
//
// 核心 SDK 的 IDaaSCredentialProvider.GetCredential() 返回 IDaaSCredential，
// 其中的 AccessToken 即作为访问 PAM Developer API 的 Bearer Token。
// 这与 idaas-go-akless-aws-adapter / idaas-go-akless-alibabacloud-adapter 的桥接逻辑一致。
type oidcTokenAdapter struct {
	credProvider provider.IDaaSCredentialProvider
}

// 编译期断言：核心 SDK v0.1.0-beta.1 的 OidcTokenProvider 新增了
// GetOidcTokenWithContext 方法（Go 无默认方法，属破坏性变更），此处固化实现。
var _ provider.OidcTokenProvider = (*oidcTokenAdapter)(nil)

// GetOidcToken 实现 provider.OidcTokenProvider，等价于
// GetOidcTokenWithContext(context.Background())。
func (a *oidcTokenAdapter) GetOidcToken() (string, error) {
	return a.GetOidcTokenWithContext(context.Background())
}

// GetOidcTokenWithContext 实现 provider.OidcTokenProvider。
//
// ctx 透传到 IDaaSCredentialProvider.GetCredentialWithContext，使核心 SDK 内的
// Token Endpoint / 元数据服务调用同样受刷新链路 ctx 的取消/超时约束，而不必等其
// 各自走到连接、读取超时上限。
func (a *oidcTokenAdapter) GetOidcTokenWithContext(ctx context.Context) (string, error) {
	cred, err := a.credProvider.GetCredentialWithContext(ctx)
	if err != nil {
		return "", err
	}
	if nonNilCredential(cred) == nil {
		return "", errors.New("Core credential provider returned no credential")
	}
	return cred.GetAccessToken(), nil
}

// GetTencentCloudCredentialsProvider 创建腾讯云凭证提供者（便捷入口）。
//
// 仅需传入 roleArn，其余参数（developerApiEndpoint / idaasInstanceId / credentialProvider）
// 从已初始化的核心 SDK 工厂自动获取，需先调用 factory.Init / factory.InitWithConfig。
// 要保留 Core 配置并覆盖端点、实例或有效期，请使用 GetTencentCloudCredentialsProviderWithOptions。
// 无需 Core 工厂时，请使用 NewIDaaSPamTencentCloudCredentialsProvider。
//
// 凭据提供者通过 Core 包级 API 获取，其余设置从工厂配置和代理快照读取。
// 当前完整配置仍通过 GetInstance().GetConfig() 获取；未初始化时返回 Core 错误。
func GetTencentCloudCredentialsProvider(roleArn string) (*IDaaSPamTencentCloudCredentialsProvider, error) {
	return GetTencentCloudCredentialsProviderWithOptions(roleArn)
}

// GetTencentCloudCredentialsProviderWithOptions 使用已初始化的 Core SDK 工厂作为配置来源。
// options 在 Core 配置和 roleArn 之后应用，可补齐端点或覆盖默认值。WithDurationSeconds 可指定 STS 有效期。
// 显式 HTTP 需 Core 配置 allowInsecureEndpoint。覆盖实例时须传入目标实例的凭据来源。
// 无需 Core 工厂时，使用 NewIDaaSPamTencentCloudCredentialsProvider。
func GetTencentCloudCredentialsProviderWithOptions(roleArn string, options ...CredentialsProviderOption) (*IDaaSPamTencentCloudCredentialsProvider, error) {
	credProvider, err := factory.GetIDaaSCredentialProvider()
	if err != nil {
		return nil, err
	}

	coreConfig := factory.GetInstance().GetConfig()
	if coreConfig == nil {
		return nil, sdkerrors.NewConfigError(sdkconstants.IDaaSCredentialProviderFactoryNotInit, "Core factory configuration is unavailable", nil)
	}
	endpoint := coreConfig.DeveloperApiEndpoint
	instanceId := coreConfig.InstanceId

	opts := []CredentialsProviderOption{
		WithDeveloperApiEndpoint(endpoint),
		WithIdaasInstanceId(instanceId),
		WithRoleArn(roleArn),
		WithUserAgentConfiguration(coreConfig.HttpConfiguration),
	}

	// 租户级 httpConfiguration 一并透传：超时与 unsafeIgnoreSslCert 此前只作用于核心 SDK
	// 自身的 token 请求，适配器自建客户端把它完全忽略，导致"调大超时/内网自签证书"在
	// PAM 这一段不生效（典型症状：取 token 成功、换 STS 直接 x509 失败）。
	// 透传口径与核心 SDK factory 构造自己的客户端时完全一致。
	//
	// unsafeIgnoreSslCert 只在便捷入口这一条链路透传，且不构成绕过：宿主
	// factory.WithTLSEnforcement() 时该值 true 会在 Initialize 阶段被硬拒
	// （InsecureTLSDisallowed），走到这里时必然是 false；适配器不对外提供跳过校验的选项。
	if hc := coreConfig.HttpConfiguration; hc != nil {
		opts = append(opts,
			WithConnectTimeout(hc.ConnectTimeout),
			WithReadTimeout(hc.ReadTimeout),
			withUnsafeIgnoreSSLCert(hc.UnsafeIgnoreSSLCert),
		)
	}
	// Inherit the frozen Core route when available. Without a snapshot, the
	// default PAM client resolves its own environment proxy at construction.
	if proxyCfg := factory.GetProxyConfig(); proxyCfg != nil {
		if proxyCfg.HttpsProxy != nil {
			opts = append(opts, WithHttpsProxy(*proxyCfg.HttpsProxy))
		}
		if proxyCfg.UseHttpsProxy != nil {
			opts = append(opts, WithUseHttpsProxy(*proxyCfg.UseHttpsProxy))
		}
	}

	// 已知的核心 SDK API 缺口（非本分支可解；值得给核心 SDK 提包级 getter）：
	//   - staleValueBehavior：配置字段存在（beta 标记 Experimental），但只有 Deprecated 的
	//     GetInstance().GetConfig() 能读到，包级无 getter → 无法在此透传，
	//     适配器保持默认 REFRESH，需要别的策略请用 WithStaleValueBehavior（见 README）。
	//   - tracePropagator：factory.WithTracePropagator 注入的透传器只作用于核心 SDK 出站调用，
	//     同样无 getter。需要 akless 段链路连续，请用 WithHttpClient 传入
	//     sdkhttp.NewDefaultHttpClient(...).WithTracePropagator(p) 自建客户端。
	cfg := applyCredentialsProviderOptions(append(opts, options...))
	cfg.requireHTTPS = !coreConfig.AllowInsecureEndpoint
	if cfg.developerApiEndpoint == "" || cfg.idaasInstanceId == "" {
		if len(options) == 0 {
			return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter,
				"core SDK factory config missing developerApiEndpoint or idaasInstanceId, call factory.Init() first", nil)
		}

		var messages []string
		if cfg.developerApiEndpoint == "" {
			message := "configure developerApiEndpoint in Core or pass WithDeveloperApiEndpoint"
			if endpoint != "" {
				message = "WithDeveloperApiEndpoint overrides developerApiEndpoint with an empty value"
			}
			messages = append(messages, message)
		}
		if cfg.idaasInstanceId == "" {
			message := "configure idaasInstanceId in Core or pass WithIdaasInstanceId"
			if instanceId != "" {
				message = "WithIdaasInstanceId overrides idaasInstanceId with an empty value"
			}
			messages = append(messages, message)
		}
		return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter,
			"missing configuration after applying factory options: "+strings.Join(messages, "; "), nil)
	}
	if !cfg.credentialSourceSet {
		if instanceId != "" && cfg.idaasInstanceId != instanceId {
			return nil, sdkerrors.NewConfigError(adapterconstants.InvalidParameter, "changing idaasInstanceId requires WithOidcTokenProvider or WithCredentialProvider for the target instance", nil)
		}
		cfg.credentialProvider = credProvider
	}
	return newTencentCloudCredentialsProvider(cfg)
}

// Normalize interfaces containing a typed nil before using a source or its result.
func nonNilCredential[T any](source T) T {
	value := reflect.ValueOf(source)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		if value.IsNil() {
			var zero T
			return zero
		}
	}
	return source
}
