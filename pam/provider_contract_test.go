package pam

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkconstants "github.com/cloud-idaas/idaas-go-core-sdk/constants"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	"github.com/cloud-idaas/idaas-go-core-sdk/enums"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
)

func TestCanceledCallerWithFreshCredentials(t *testing.T) {
	for _, mode := range []enums.FailureMode{enums.FailureModeStrict, enums.FailureModeLenient} {
		t.Run(string(mode), func(t *testing.T) {
			h := &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
				return okBody(), nil
			}}
			p := newProviderWithFakes(t, h, &fakeOidcTokenProvider{token: "fixture"}, WithFailureMode(mode))
			if _, err := p.GetCredentials(); err != nil {
				t.Fatal(err)
			}
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer stop()
			for _, ctx := range []context.Context{canceled, expired} {
				value, err := p.GetCredentialsWithContext(ctx)
				var cacheErr *sdkerrors.CacheError
				if value != nil || !errors.Is(err, ctx.Err()) || !errors.As(err, &cacheErr) || cacheErr.Code != sdkconstants.ClientRequestCanceled {
					t.Fatalf("canceled read must return the caller's context error, got %T", err)
				}
			}
			if h.callCount() != 1 {
				t.Fatal("a canceled caller triggered a credential refresh")
			}
		})
	}
}

func TestCoreCredentialSourceOption(t *testing.T) {
	core := &stubCredentialProvider{cred: &fakeCredential{accessToken: "core-fixture"}}
	oidc := &fakeOidcTokenProvider{token: "oidc-fixture"}
	base := []CredentialsProviderOption{WithRoleArn("role"), WithIdaasInstanceId("instance"), WithDeveloperApiEndpoint("example.test")}
	for _, tc := range []struct {
		name string
		opts []CredentialsProviderOption
		want string
	}{
		{"core only", []CredentialsProviderOption{WithCredentialProvider(core)}, "core-fixture"},
		{"core last", []CredentialsProviderOption{WithOidcTokenProvider(oidc), WithCredentialProvider(core)}, "oidc-fixture"},
		{"nil oidc falls back to core", []CredentialsProviderOption{WithCredentialProvider(core), WithOidcTokenProvider(nil)}, "core-fixture"},
		{"oidc last", []CredentialsProviderOption{WithCredentialProvider(core), WithOidcTokenProvider(oidc)}, "oidc-fixture"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewIDaaSPamTencentCloudCredentialsProvider(append(base, tc.opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			token, err := p.oidcTokenProvider.GetOidcTokenWithContext(context.Background())
			if err != nil || token != tc.want {
				t.Fatal("the selected source did not supply the bearer token")
			}
		})
	}
	_, err := NewIDaaSPamTencentCloudCredentialsProvider(append(base, WithCredentialProvider(nil))...)
	var configErr *sdkerrors.ConfigError
	if !errors.As(err, &configErr) || configErr.Code != "InvalidParameter" {
		t.Fatalf("missing source must fail during construction, got %T", err)
	}
	p, err := NewIDaaSPamTencentCloudCredentialsProvider(append(base, WithCredentialProvider(&stubCredentialProvider{}))...)
	if err != nil {
		t.Fatal(err)
	}
	if token, err := p.oidcTokenProvider.GetOidcToken(); err == nil || token != "" {
		t.Fatal("a missing Core credential must fail without a bearer token")
	}
}
