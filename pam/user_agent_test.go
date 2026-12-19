package pam

import (
	"context"
	"strings"
	"testing"

	"github.com/cloud-idaas/idaas-go-core-sdk/config"
	"github.com/cloud-idaas/idaas-go-core-sdk/domain"
	corehttp "github.com/cloud-idaas/idaas-go-core-sdk/http"
)

type userAgentCapture struct{ request *domain.HttpRequest }

func (c *userAgentCapture) Execute(r *domain.HttpRequest) (*domain.HttpResponse, error) {
	return c.ExecuteContext(context.Background(), r)
}
func (c *userAgentCapture) ExecuteContext(_ context.Context, r *domain.HttpRequest) (*domain.HttpResponse, error) {
	c.request = r
	return &domain.HttpResponse{StatusCode: 404, Body: []byte(`{"code":"credential_not_found"}`)}, nil
}
func (c *userAgentCapture) Get(string, map[string]string) (*domain.HttpResponse, error) {
	panic("unexpected Get")
}
func (c *userAgentCapture) Post(string, map[string]string, interface{}) (*domain.HttpResponse, error) {
	panic("unexpected Post")
}

type userAgentOIDCSource struct{}

func (*userAgentOIDCSource) GetOidcToken() (string, error) { return "synthetic-ua-token", nil }
func (s *userAgentOIDCSource) GetOidcTokenWithContext(context.Context) (string, error) {
	return s.GetOidcToken()
}

func TestAdapterExplicitUserAgentSnapshot(t *testing.T) {
	disabled := false
	h := &config.HttpConfiguration{
		UserAgentHostnameEnabled: &disabled, UserAgentHostname: "must-not-be-sent",
		UserAgentApplicationName: "original-app", UserAgentApplicationVersion: "version-7",
		UserAgentDeploymentEnvironment: "test-deployment",
	}
	base, err := corehttp.BuildUserAgentWithConfiguration(h)
	if err != nil {
		t.Fatal(err)
	}
	capture := &userAgentCapture{}
	p, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithOidcTokenProvider(&userAgentOIDCSource{}), WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("idaas_ua_test"), WithRoleArn("ua-role"),
		WithUserAgentConfiguration(h), WithHttpClient(capture),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.supplier.Close() })
	// Capture the adapter’s outgoing PAM request.
	p.httpClient = capture
	h.UserAgentApplicationName = "changed-after-construction"
	disabled = true
	if _, err := p.GetCredentialsWithContext(context.Background()); err == nil {
		t.Fatal("expected synthetic PAM 404")
	}
	if capture.request == nil {
		t.Fatal("injected transport was not called")
	}
	got := capture.request.Headers["User-Agent"]
	if got != "idaas-go-akless-tencent-adapter/unknown "+base || strings.Contains(got, "hostname/") {
		t.Fatalf("explicit or injected path lost UA settings or failed to snapshot them: got=%q base=%q", got, base)
	}
}

func TestAdapterSanitizesInvalidUserAgentWithoutBlocking(t *testing.T) {
	for _, bad := range []string{"bad\r\nHeader:value", "bad\nlabel", strings.Repeat("x", 257), "bad\u00e9"} {
		h := &config.HttpConfiguration{UserAgentApplicationName: bad}
		p, err := NewIDaaSPamTencentCloudCredentialsProvider(
			WithOidcTokenProvider(&userAgentOIDCSource{}), WithDeveloperApiEndpoint("https://pam.example.test"),
			WithIdaasInstanceId("idaas_ua_test"), WithRoleArn("ua-role"), WithUserAgentConfiguration(h),
		)
		if err != nil || p == nil {
			t.Fatalf("malformed UA metadata should not block constructor: %v", err)
		}
		if len(p.userAgent) > 512 || strings.ContainsAny(p.userAgent, "\r\n") || !strings.HasPrefix(p.userAgent, "idaas-go-akless-tencent-adapter/") {
			t.Fatalf("unsafe or malformed UA: %q", p.userAgent)
		}
		_ = p.supplier.Close()
	}
	// A nil configuration deliberately selects Core's default diagnostic policy.
	p, err := NewIDaaSPamTencentCloudCredentialsProvider(
		WithOidcTokenProvider(&userAgentOIDCSource{}), WithDeveloperApiEndpoint("https://pam.example.test"),
		WithIdaasInstanceId("idaas_ua_test"), WithRoleArn("ua-role"), WithUserAgentConfiguration(nil),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.supplier.Close() })
	if !strings.HasPrefix(p.userAgent, "idaas-go-akless-tencent-adapter/") || !strings.Contains(p.userAgent, " idaas-go-core-sdk/") {
		t.Fatalf("default UA missing primary/core identity: %q", p.userAgent)
	}
}
