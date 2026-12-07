package pam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkcache "github.com/cloud-idaas/idaas-go-core-sdk/cache"
	"github.com/cloud-idaas/idaas-go-core-sdk/config"
	sdkconstants "github.com/cloud-idaas/idaas-go-core-sdk/constants"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	"github.com/cloud-idaas/idaas-go-core-sdk/enums"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
	"github.com/cloud-idaas/idaas-go-core-sdk/factory"
	sdkhttp "github.com/cloud-idaas/idaas-go-core-sdk/http"
)

func boolPtr(v bool) *bool {
	return &v
}

func strPtr(v string) *string {
	return &v
}

func startTencentTestConnectProxy(
	t *testing.T,
	allowed map[string]string,
	rejectLabel string,
	proxyPass string,
	tunnels *[]string,
	tunnelsMu *sync.Mutex,
) *httptest.Server {
	t.Helper()
	var connMu sync.Mutex
	conns := make(map[net.Conn]struct{})
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if proxyPass != "" {
			wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("proxy-user:"+proxyPass))
			if r.Header.Get("Proxy-Authorization") != wantAuth {
				w.WriteHeader(http.StatusProxyAuthRequired)
				return
			}
		}
		label, ok := allowed[r.Host]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		tunnelsMu.Lock()
		*tunnels = append(*tunnels, label)
		tunnelsMu.Unlock()
		if label == rejectLabel {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		conn, brw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		connMu.Lock()
		conns[conn], conns[upstream] = struct{}{}, struct{}{}
		connMu.Unlock()
		defer func() {
			connMu.Lock()
			delete(conns, conn)
			delete(conns, upstream)
			connMu.Unlock()
		}()
		_, _ = brw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		_ = brw.Flush()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(upstream, brw)
			_ = upstream.Close()
		}()
		_, _ = io.Copy(conn, upstream)
		_ = conn.Close()
		<-done
	}))
	t.Cleanup(func() {
		connMu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		connMu.Unlock()
		proxy.Close()
	})
	return proxy
}

func TestTencentPublicChain_ProxyRoutingPrecedenceAndFrozenSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name             string
		httpCfg          *config.HttpConfiguration
		proxyCfg         *config.ProxyConfiguration
		envUseHttpsProxy string
		mutateEnvAfter   bool
		customCore       bool
		overrideOpts     []CredentialsProviderOption
		wantTunnels      []string
	}{
		{
			name:             "custom_core_without_snapshot_uses_pam_environment_proxy",
			httpCfg:          &config.HttpConfiguration{ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true},
			envUseHttpsProxy: "true",
			customCore:       true,
			wantTunnels:      []string{"PAM"},
		},
		{
			name:             "custom_core_without_snapshot_environment_proxy_disabled",
			httpCfg:          &config.HttpConfiguration{ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true},
			envUseHttpsProxy: "false",
			customCore:       true,
		},
		{
			name:             "custom_core_without_snapshot_explicit_direct_overrides_environment",
			httpCfg:          &config.HttpConfiguration{ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true},
			envUseHttpsProxy: "true",
			customCore:       true,
			overrideOpts:     []CredentialsProviderOption{WithUseHttpsProxy(false)},
		},
		{
			name: "proxy_disabled",
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			wantTunnels: nil,
		},
		{
			name:             "environment_proxy_enabled_both_ignores_no_proxy",
			envUseHttpsProxy: "true",
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			wantTunnels: []string{"Token", "PAM"},
		},
		{
			name:     "file_proxy_overrides_env_false",
			proxyCfg: &config.ProxyConfiguration{UseHttpsProxy: boolPtr(true)},
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			envUseHttpsProxy: "false",
			wantTunnels:      []string{"Token", "PAM"},
		},
		{
			name: "env_switch_true_frozen_before_mutation",
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			envUseHttpsProxy: "true",
			mutateEnvAfter:   true,
			wantTunnels:      []string{"Token", "PAM"},
		},
		{
			name:     "explicit_disable_overrides_file_proxy",
			proxyCfg: &config.ProxyConfiguration{UseHttpsProxy: boolPtr(true)},
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			overrideOpts: []CredentialsProviderOption{WithUseHttpsProxy(false)},
			wantTunnels:  []string{"Token"},
		},
		{
			name: "explicit_with_file_proxy_options",
			httpCfg: &config.HttpConfiguration{
				ConnectTimeout: 2000, ReadTimeout: 3000, UnsafeIgnoreSSLCert: true,
			},
			overrideOpts: []CredentialsProviderOption{WithUseHttpsProxy(true)},
			wantTunnels:  []string{"PAM"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory.Reset()
			t.Cleanup(factory.Reset)

			expiration := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			var originsMu sync.Mutex
			var origins []string

			tokenSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originsMu.Lock()
				origins = append(origins, "Token")
				originsMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"chain-token","token_type":"Bearer","expires_in":3600}`)
			}))
			tokenSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
			t.Cleanup(tokenSrv.Close)

			pamSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originsMu.Lock()
				origins = append(origins, "PAM")
				originsMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(pamSuccessBody(expiration))
			}))
			pamSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
			t.Cleanup(pamSrv.Close)

			tokenURL := strings.Replace(tokenSrv.URL, "127.0.0.1", "localhost", 1)
			tokenPort := strings.Split(tokenSrv.Listener.Addr().String(), ":")[1]
			pamAddr := pamSrv.Listener.Addr().String()
			allowed := map[string]string{
				"localhost:" + tokenPort: "Token",
				pamAddr:                  "PAM",
			}

			var tunnelsMu sync.Mutex
			var tunnels []string
			proxy := startTencentTestConnectProxy(t, allowed, "", "proxy-pass", &tunnels, &tunnelsMu)
			proxyURL, _ := url.Parse(proxy.URL)
			proxyURL.User = url.UserPassword("proxy-user", "proxy-pass")

			if tc.proxyCfg != nil && tc.proxyCfg.UseHttpsProxy != nil && *tc.proxyCfg.UseHttpsProxy {
				tc.proxyCfg.HttpsProxy = strPtr(proxyURL.String())
			}
			opts := append([]CredentialsProviderOption(nil), tc.overrideOpts...)
			if tc.name == "explicit_with_file_proxy_options" {
				opts = append(opts, WithHttpsProxy(proxyURL.String()))
			}

			t.Setenv("IDAAS_USE_HTTPS_PROXY", tc.envUseHttpsProxy)
			t.Setenv("HTTPS_PROXY", proxyURL.String())
			t.Setenv("IDAAS_HTTPS_PROXY", "http://ignored-idaas.invalid:3128")
			t.Setenv("IDAAS_NO_PROXY", "*")
			t.Setenv("NO_PROXY", "*")
			t.Setenv("TENCENT_CHAIN_SECRET", "chain-secret")

			if tc.customCore {
				client, err := sdkhttp.NewDefaultHttpClientWithProxy(tc.httpCfg, &config.ProxyConfiguration{UseHttpsProxy: boolPtr(false)})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(client.CloseIdleConnections)
				factory.GetInstance().WithHttpClient(struct{ sdkhttp.HttpClient }{client})
			}
			err := factory.InitWithConfigAndProxy(&config.IDaaSClientConfig{
				ClientId:             "app",
				InstanceId:           "inst",
				Scope:                "urn:cloud:idaas:pam|.all",
				IssuerEndpoint:       tokenURL,
				TokenEndpoint:        tokenURL + "/token",
				DeveloperApiEndpoint: pamSrv.URL,
				AuthnConfiguration: &config.IdentityAuthenticationConfiguration{
					AuthnMethod:            enums.TokenAuthnMethodClientSecretBasic,
					IdentityType:           enums.AuthenticationIdentityClient,
					ClientSecretEnvVarName: "TENCENT_CHAIN_SECRET",
				},
				HttpConfiguration: tc.httpCfg,
			}, tc.proxyCfg)
			if err != nil {
				t.Fatalf("InitWithConfig failed: %v", err)
			}
			if tc.customCore && factory.GetProxyConfig() != nil {
				t.Fatal("custom Core transport unexpectedly supplied a proxy snapshot")
			}

			if tc.mutateEnvAfter {
				t.Setenv("IDAAS_USE_HTTPS_PROXY", "false")
				t.Setenv("HTTPS_PROXY", "http://mutated-invalid.invalid:9999")
				t.Setenv("IDAAS_NO_PROXY", "*")
			}

			p, err := GetTencentCloudCredentialsProviderWithOptions("role-ext-id", opts...)
			if err != nil {
				t.Fatalf("GetTencentCloudCredentialsProviderWithOptions failed: %v", err)
			}
			defer p.Close()

			cred, err := p.GetCredentials()
			if err != nil || cred.Token != "session-token-value" {
				t.Fatalf("unexpected STS result: cred=%v err=%v", cred, err)
			}

			if strings.Join(origins, ",") != "Token,PAM" {
				t.Fatalf("origins = %v, want [Token PAM]", origins)
			}
			if strings.Join(tunnels, ",") != strings.Join(tc.wantTunnels, ",") {
				t.Fatalf("tunnels = %v, want %v", tunnels, tc.wantTunnels)
			}
		})
	}
}

func TestTencentPublicChain_PreservesClassifiedSanitizedDiagnostics(t *testing.T) {
	const secret = "synthetic-tencent-secret-never-expose"
	const proxySecret = "synthetic-tencent-proxy-secret-never-expose"
	const requestID = "01234567-89ab-cdef-0123-456789abcdef"

	for _, tc := range []struct {
		name     string
		stage    string
		kind     string
		wantCode string
	}{
		{name: "token_proxy_407", stage: "Token", kind: "proxy407", wantCode: sdkconstants.ProxyError},
		{name: "pam_proxy_407", stage: "PAM", kind: "proxy407", wantCode: sdkconstants.ProxyError},
		{name: "token_tls_error", stage: "Token", kind: "tls", wantCode: sdkconstants.TlsHandshakeFailed},
		{name: "pam_tls_error", stage: "PAM", kind: "tls", wantCode: sdkconstants.TlsHandshakeFailed},
		{name: "token_401_oauth", stage: "Token", kind: "oauth401", wantCode: "invalid_client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factory.Reset()
			t.Cleanup(factory.Reset)

			var tokenCalls, pamCalls int32
			expiration := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)

			tokenSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&tokenCalls, 1)
				if tc.stage == "Token" && tc.kind == "oauth401" {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Request-Id", requestID)
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"error":             "invalid_client",
						"error_description": secret,
					})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"tok","token_type":"Bearer","expires_in":3600}`)
			}))
			tokenSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
			t.Cleanup(tokenSrv.Close)

			pamSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&pamCalls, 1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(pamSuccessBody(expiration))
			}))
			pamSrv.Config.ErrorLog = log.New(io.Discard, "", 0)
			t.Cleanup(pamSrv.Close)

			tokenURL := strings.Replace(tokenSrv.URL, "127.0.0.1", "localhost", 1)
			tokenPort := strings.Split(tokenSrv.Listener.Addr().String(), ":")[1]
			pamAddr := pamSrv.Listener.Addr().String()
			allowed := map[string]string{
				"localhost:" + tokenPort: "Token",
				pamAddr:                  "PAM",
			}

			var tunnelsMu sync.Mutex
			var tunnels []string
			rejectStage := ""
			if tc.kind == "proxy407" {
				rejectStage = tc.stage
			}
			proxy := startTencentTestConnectProxy(t, allowed, rejectStage, proxySecret, &tunnels, &tunnelsMu)
			proxyURL, _ := url.Parse(proxy.URL)
			proxyURL.User = url.UserPassword("proxy-user", proxySecret)

			t.Setenv("IDAAS_USE_HTTPS_PROXY", "false")
			if tc.kind == "proxy407" {
				t.Setenv("IDAAS_USE_HTTPS_PROXY", "true")
			}
			t.Setenv("HTTPS_PROXY", proxyURL.String())
			t.Setenv("IDAAS_NO_PROXY", "")
			t.Setenv("TENCENT_DIAG_SECRET", secret)

			unsafeTLS := tc.kind != "tls"
			if tc.stage == "PAM" && tc.kind == "tls" {
				unsafeTLS = true
			}

			cfg := &config.IDaaSClientConfig{
				ClientId:             "app",
				InstanceId:           "inst",
				Scope:                "urn:cloud:idaas:pam|.all",
				IssuerEndpoint:       tokenURL,
				TokenEndpoint:        tokenURL + "/token",
				DeveloperApiEndpoint: pamSrv.URL,
				AuthnConfiguration: &config.IdentityAuthenticationConfiguration{
					AuthnMethod:            enums.TokenAuthnMethodClientSecretPost,
					IdentityType:           enums.AuthenticationIdentityClient,
					ClientSecretEnvVarName: "TENCENT_DIAG_SECRET",
				},
				HttpConfiguration: &config.HttpConfiguration{
					ConnectTimeout:      2000,
					ReadTimeout:         2000,
					UnsafeIgnoreSSLCert: unsafeTLS,
				},
			}

			var err error
			if tc.stage == "Token" {
				err = factory.InitWithConfig(cfg)
			} else {
				if initErr := factory.InitWithConfig(cfg); initErr != nil {
					t.Fatalf("InitWithConfig failed: %v", initErr)
				}
				var opts []CredentialsProviderOption
				if tc.kind == "tls" {
					opts = append(opts, withUnsafeIgnoreSSLCert(false))
				}
				p, createErr := GetTencentCloudCredentialsProviderWithOptions("role-ext-id", opts...)
				if createErr != nil {
					t.Fatalf("GetTencentCloudCredentialsProviderWithOptions failed: %v", createErr)
				}
				defer p.Close()
				_, err = p.GetCredentials()
			}

			if err == nil {
				t.Fatalf("expected failure with code %s, got nil", tc.wantCode)
			}
			if !sdkerrors.HasCode(err, tc.wantCode) {
				t.Fatalf("expected error code %s, got %v", tc.wantCode, err)
			}
			for cause := err; cause != nil; cause = errors.Unwrap(cause) {
				rendered := fmt.Sprintf("%+v", cause)
				if strings.Contains(rendered, secret) || strings.Contains(rendered, proxySecret) {
					t.Fatalf("error chain leaked secret: %s", rendered)
				}
			}
			if tc.kind == "oauth401" && sdkerrors.RequestIdOf(err) != requestID {
				t.Fatalf("requestId = %q, want %q", sdkerrors.RequestIdOf(err), requestID)
			}
			if tc.stage == "Token" && atomic.LoadInt32(&tokenCalls) > 1 {
				t.Fatalf("token call retried unexpectedly: %d", tokenCalls)
			}
			if tc.stage == "PAM" && atomic.LoadInt32(&pamCalls) > 1 {
				t.Fatalf("PAM call retried unexpectedly: %d", pamCalls)
			}
		})
	}

	t.Setenv("USE_HTTPS_PROXY", "true")
	t.Setenv("HTTPS_PROXY", "http://ignored-unprefixed.invalid:3128")
	t.Setenv("IDAAS_USE_HTTPS_PROXY", "false")
	t.Setenv("IDAAS_HTTPS_PROXY", "http://ignored-idaas.invalid:3128")
	if unprefixed, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("inst"),
		WithRoleArn("role-ext-id"),
		WithOidcTokenProvider(&fakeOidcTokenProvider{token: "tok"}),
	); err != nil {
		t.Fatalf("unexpected error when only unprefixed proxy vars are set: %v", err)
	} else {
		_ = unprefixed.Close()
	}

	t.Setenv("IDAAS_USE_HTTPS_PROXY", "invalid")
	if _, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("inst"),
		WithRoleArn("role-ext-id"),
		WithOidcTokenProvider(&fakeOidcTokenProvider{token: "tok"}),
	); !sdkerrors.HasCode(err, sdkconstants.InvalidProxyConfiguration) {
		t.Fatalf("expected InvalidProxyConfiguration, got %v", err)
	}
}

func TestTencentPublicChainPreservesPublishedCoreBackoff(t *testing.T) {
	const private = "private-upstream-message"
	const requestID = "reqpre_fixture"
	t.Setenv("TENCENT_DIAG_SECRET", "fixture")
	clock := withFakeClock(t, time.Now())
	factory.Reset()
	t.Cleanup(factory.Reset)
	tokenHTTP := &fakeHttpClient{}
	tokenHTTP.handler = func(ctx context.Context, req *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
		if tokenHTTP.callCount() == 1 {
			return (factoryPolicyHTTP{}).ExecuteContext(ctx, req)
		}
		return nil, sdkerrors.NewHttpError(sdkconstants.ProxyError, private, 502, nil).WithRequestId(requestID)
	}
	factory.GetInstance().WithHttpClient(tokenHTTP)
	if err := factory.InitWithConfig(&config.IDaaSClientConfig{
		ClientId: "app", InstanceId: "instance", Scope: "urn:cloud:idaas:pam|.all",
		IssuerEndpoint: "https://issuer.example.test", TokenEndpoint: "https://issuer.example.test/token",
		DeveloperApiEndpoint: "https://pam.example.test",
		AuthnConfiguration: &config.IdentityAuthenticationConfiguration{
			AuthnMethod: enums.TokenAuthnMethodClientSecretPost, ClientSecretEnvVarName: "TENCENT_DIAG_SECRET",
		},
	}); err != nil {
		t.Fatal(err)
	}
	core, err := factory.GetIDaaSCredentialProvider()
	if err != nil {
		t.Fatal(err)
	}
	pamHTTP := &fakeHttpClient{}
	adapter, err := GetTencentCloudCredentialsProviderWithOptions("role-ext-id", WithHttpClient(pamHTTP))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Close() })
	clock.advance(2 * time.Hour)
	if _, err := core.GetCredential(); !sdkerrors.HasCode(err, sdkconstants.ProxyError) || sdkerrors.RequestIdOf(err) != requestID {
		t.Fatalf("failed to enter Core refresh backoff: %v", err)
	}
	_, err = adapter.GetCredentials()
	if !errors.Is(err, sdkcache.ErrRefreshInBackoff) || tokenHTTP.callCount() != 2 || pamHTTP.callCount() != 0 {
		t.Fatalf("Tencent adapter lost the Core backoff or retried during backoff: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", err, err), private) {
		t.Fatal("Tencent adapter exposed the upstream error message")
	}
}

func TestTencentPublicChainPreservesSuppliedBackoffCause(t *testing.T) {
	const private = "private-upstream-message"
	const requestID = "reqpre_fixture"
	cause := sdkerrors.NewHttpError(sdkconstants.ProxyError, private, 502, nil).WithRequestId(requestID)
	backoff := sdkerrors.NewCacheError(sdkcache.ErrRefreshInBackoff.Code, sdkcache.ErrRefreshInBackoff.Message, cause)
	pamHTTP := &fakeHttpClient{}
	adapter, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("instance"),
		WithRoleArn("role-ext-id"),
		WithOidcTokenProvider(&fakeOidcTokenProvider{err: backoff}),
		WithHttpClient(pamHTTP),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Close() })
	_, err = adapter.GetCredentials()
	if !errors.Is(err, sdkcache.ErrRefreshInBackoff) || !sdkerrors.HasCode(err, sdkconstants.ProxyError) ||
		sdkerrors.RequestIdOf(err) != requestID || pamHTTP.callCount() != 0 {
		t.Fatalf("Tencent adapter lost the supplied backoff cause: %v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", err, err), private) {
		t.Fatal("Tencent adapter exposed the upstream error message")
	}
}

func TestTencentPublicChainPreservesWrappedBackoff(t *testing.T) {
	const private = "private-upstream-message"
	const requestID = "reqpre_fixture"
	timeout := sdkerrors.NewHttpError(sdkconstants.ReadTimeOut, private, 0, context.DeadlineExceeded).WithRequestId(requestID)
	backoff := sdkerrors.NewCacheError(sdkcache.ErrRefreshInBackoff.Code, sdkcache.ErrRefreshInBackoff.Message, timeout)
	for _, tc := range []struct {
		name        string
		upstreamErr error
		wantTimeout bool
	}{
		{"sentinel", fmt.Errorf("%s: %w", private, sdkcache.ErrRefreshInBackoff), false},
		{"wrapped cause", fmt.Errorf("%s: %w", private, backoff), true},
		{"wrapped SDK error", sdkerrors.NewCredentialError("UpstreamRefreshFailed", private, backoff), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pamHTTP := &fakeHttpClient{}
			adapter, err := NewIDaaSPamTencentCloudCredentialsProvider(
				WithDeveloperApiEndpoint("https://pam.example.test"),
				WithIdaasInstanceId("instance"),
				WithRoleArn("role-ext-id"),
				WithOidcTokenProvider(&fakeOidcTokenProvider{err: tc.upstreamErr}),
				WithHttpClient(pamHTTP),
			)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = adapter.Close() })
			_, err = adapter.GetCredentials()
			if !errors.Is(err, sdkcache.ErrRefreshInBackoff) || pamHTTP.callCount() != 0 {
				t.Errorf("Tencent adapter lost backoff or called PAM during backoff: %v", err)
			}
			var cause *sdkerrors.HttpError
			if tc.wantTimeout && (!errors.As(err, &cause) || cause.Code != sdkconstants.ReadTimeOut ||
				!errors.Is(err, context.DeadlineExceeded) || sdkerrors.RequestIdOf(err) != requestID) {
				t.Errorf("Tencent adapter lost the wrapped backoff cause: %v", err)
			}
			if strings.Contains(fmt.Sprintf("%+v %#v", err, err), private) {
				t.Error("Tencent adapter exposed the upstream error message")
			}
		})
	}
}

func TestTencentSafeCredentialCause_CoversClassifiedSDKErrorTypes(t *testing.T) {
	const reqID = "01234567-89ab-cdef-0123-456789abcdef"
	const secret = "tencent-secret-material"

	cases := []error{
		sdkerrors.NewOAuth2Error(500, "server_error", secret, "", nil).WithRequestId(reqID),
		sdkerrors.NewServerError("InternalError", secret, 502, nil).WithRequestId(reqID),
		sdkerrors.NewClientError("BadRequest", secret, nil).WithRequestId(reqID),
		sdkerrors.NewConfigError("InvalidConfig", secret, nil).WithRequestId(reqID),
		sdkerrors.NewConcurrentOperationError(secret, nil).WithRequestId(reqID),
		sdkerrors.NewCacheError("CacheErr", secret, nil),
		sdkerrors.NewCredentialError("CredErr", secret, context.DeadlineExceeded).WithRequestId(reqID),
	}
	for _, input := range cases {
		cause := safeCredentialCause(input)
		if cause == nil {
			t.Fatalf("expected non-nil cause for %T", input)
		}
		if strings.Contains(fmt.Sprintf("%+v", cause), secret) {
			t.Fatalf("cause leaked secret for %T: %+v", input, cause)
		}
	}
	if safeCredentialCause(nil) != nil {
		t.Fatal("safeCredentialCause(nil) must return nil")
	}
	if safeCredentialCause(errors.New("plain")) != nil {
		t.Fatal("expected nil for unclassified error")
	}
}

func TestTencentSafeCredentialCausePreservesOAuthDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		id     string
		wantID string
	}{
		{"hex40", strings.Repeat("a", 40), strings.Repeat("a", 40)},
		{"preview", "reqpre_fixture", "reqpre_fixture"},
		{"daily", "reqdaily_fixture", "reqdaily_fixture"},
		{"zdaily", "reqzdaily_fixture", "reqzdaily_fixture"},
		{"oversized", "reqpre_" + strings.Repeat("a", 122), ""},
		{"invalid", "reqdaily_fixture with spaces", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := sdkerrors.NewOAuth2Error(503, "server_error", "", "", nil).WithRequestId(tc.id)
			got := safeCredentialCause(original)
			var server *sdkerrors.ServerError
			if !errors.As(got, &server) || server.StatusCode != 503 || sdkerrors.RequestIdOf(got) != tc.wantID {
				t.Fatalf("unexpected server diagnostics: %v (request ID %q)", got, sdkerrors.RequestIdOf(got))
			}
		})
	}

	for _, status := range []int{0, 999} {
		original := sdkerrors.NewOAuth2Error(status, "temporarily_unavailable", "fixture-secret", "fixture-secret", context.Canceled).
			WithRequestId("reqdaily_fixture")
		got := safeCredentialCause(original)
		var oauth *sdkerrors.OAuth2Error
		if !errors.As(got, &oauth) || oauth.HTTPStatus != 0 || oauth.OAuthCode != "temporarily_unavailable" ||
			oauth.RequestId() != "reqdaily_fixture" || !errors.Is(got, context.Canceled) {
			t.Fatalf("unexpected OAuth diagnostics: %v", got)
		}
		if oauth.OAuthDescription != "" || oauth.RawBody != "" {
			t.Fatal("OAuth diagnostics retained upstream response content")
		}
	}
}

type tencentExpiredRefreshHttpStub struct {
	fn func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error)
}

func (s *tencentExpiredRefreshHttpStub) Execute(req *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
	return s.ExecuteContext(context.Background(), req)
}

func (s *tencentExpiredRefreshHttpStub) ExecuteContext(ctx context.Context, req *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
	return s.fn(ctx, req)
}

func (s *tencentExpiredRefreshHttpStub) Get(url string, headers map[string]string) (*sdkdomain.HttpResponse, error) {
	return s.Execute(&sdkdomain.HttpRequest{URL: url, Headers: headers})
}

func (s *tencentExpiredRefreshHttpStub) Post(url string, headers map[string]string, body interface{}) (*sdkdomain.HttpResponse, error) {
	return s.Execute(&sdkdomain.HttpRequest{URL: url, Headers: headers})
}

func TestTencentExpiredCredential_RetainsSanitizedRefreshCause(t *testing.T) {
	const rawSecret = "secret-expired-tencent-never-leak"
	const requestID = "req-expired-tencent-1"

	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := withFakeClock(t, baseTime)
	var client sdkhttp.HttpClient = &tencentExpiredRefreshHttpStub{
		fn: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
			if clock.Now().Equal(baseTime) {
				return &sdkdomain.HttpResponse{
					StatusCode: 200,
					Body:       pamSuccessBody(baseTime.Add(time.Hour).Format(time.RFC3339)),
				}, nil
			}
			return nil, sdkerrors.NewHttpError(sdkconstants.ProxyError, rawSecret, 502, errors.New(rawSecret)).WithRequestId(requestID)
		},
	}

	p, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("inst"),
		WithRoleArn("role-ext-id"),
		WithOidcTokenProvider(&fakeOidcTokenProvider{token: "tok"}),
		WithHttpClient(client),
		WithStaleValueBehavior(enums.StaleValueBehaviorRefresh),
	)
	if err != nil {
		t.Fatalf("construct provider: %v", err)
	}
	defer p.Close()

	if _, err := p.GetCredentials(); err != nil {
		t.Fatalf("initial fetch: %v", err)
	}

	clock.advance(2 * time.Hour)
	_, err = p.GetCredentials()
	if err == nil {
		t.Fatal("expected error when cached credential expired and refresh failed")
	}
	if !sdkerrors.HasCode(err, "CredentialExpired") {
		t.Fatalf("expected CredentialExpired, got %v", err)
	}
	if !errors.Is(err, sdkcache.ErrStaleCredentialReturned) {
		t.Fatalf("expected errors.Is(err, sdkcache.ErrStaleCredentialReturned), got %v", err)
	}
	var httpErr *sdkerrors.HttpError
	if !errors.As(err, &httpErr) || httpErr.ErrorCode() != sdkconstants.ProxyError {
		t.Fatalf("expected ProxyError preserved in cause chain, got %v", err)
	}
	if sdkerrors.RequestIdOf(err) != requestID {
		t.Fatalf("RequestIdOf(err) = %q, want %q", sdkerrors.RequestIdOf(err), requestID)
	}
	if strings.Contains(fmt.Sprintf("%+v", err), rawSecret) {
		t.Fatalf("error leaked secret: %+v", err)
	}
}

func TestTencentEndpointValidation_RejectsControlCharsAndZeroPort(t *testing.T) {
	for _, endpoint := range []string{
		"https://pam.example.test:0",
		"https://pam\x7f.example.test",
		"https://pam\u0080.example.test",
		"https://pam.example.test\n",
	} {
		if _, err := NewIDaaSPamTencentCloudCredentialsProvider(
			WithDeveloperApiEndpoint(endpoint),
			WithIdaasInstanceId("inst"),
			WithRoleArn("role-ext-id"),
			WithOidcTokenProvider(&fakeOidcTokenProvider{token: "tok"}),
		); err == nil {
			t.Errorf("expected error for endpoint %q", endpoint)
		}
	}
}

func TestTencentProxyOptionsAndFrozenEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		opts        []CredentialsProviderOption
		wantEnabled bool
	}{
		{"address_enables", []CredentialsProviderOption{WithHttpsProxy("http://proxy.example.test:3128")}, true},
		{"later_disable", []CredentialsProviderOption{WithHttpsProxy("http://proxy.example.test:3128"), WithUseHttpsProxy(false)}, false},
		{"later_address", []CredentialsProviderOption{WithUseHttpsProxy(false), WithHttpsProxy("http://proxy.example.test:3128")}, true},
		{"empty_address", []CredentialsProviderOption{WithUseHttpsProxy(true), WithHttpsProxy("")}, false},
		{"environment", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("IDAAS_USE_HTTPS_PROXY", "true")
			t.Setenv("HTTPS_PROXY", "http://proxy.example.test:3128")
			opts := []CredentialsProviderOption{WithDeveloperApiEndpoint("https://pam.example.test"), WithIdaasInstanceId("instance"), WithRoleArn("role"), WithOidcTokenProvider(&fakeOidcTokenProvider{token: "synthetic-token"})}
			p, err := NewIDaaSPamTencentCloudCredentialsProvider(append(opts, tc.opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			t.Setenv("HTTPS_PROXY", "http://changed.example.test:3128")
			snapshot := sdkhttp.ProxyConfigSnapshot(p.httpClient)
			if snapshot == nil || snapshot.UseHttpsProxy == nil || *snapshot.UseHttpsProxy != tc.wantEnabled {
				t.Fatal("unexpected proxy switch")
			}
			if tc.wantEnabled && (snapshot.HttpsProxy == nil || *snapshot.HttpsProxy != "http://proxy.example.test:3128") {
				t.Fatal("proxy route changed after construction")
			}
		})
	}
}
