package pam

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
)

type sdkTestTransport func(*http.Request) (*http.Response, error)

func (f sdkTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderChainRotatesOnSameCLSClient(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	clock := withFakeClock(t, start)
	p := newProviderWithFakes(t, &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
		elapsed := clock.Now().Sub(start)
		if elapsed >= 4*time.Hour {
			return nil, errors.New("PAM unavailable")
		}
		version := "first"
		if elapsed >= 2*time.Hour {
			version = "second"
		}
		body := pamSuccessBody(clock.Now().Add(time.Hour).Format(time.RFC3339))
		replace := strings.NewReplacer("AKID********", version+"-id", "secret-key-value", version+"-key", "session-token-value", version+"-token")
		return &sdkdomain.HttpResponse{StatusCode: 200, Body: []byte(replace.Replace(string(body)))}, nil
	}}, &fakeOidcTokenProvider{token: "fixture"})
	defer p.Close()
	chain := common.NewProviderChain([]common.Provider{p})
	credential, err := chain.GetCredential()
	if err != nil {
		t.Fatal(err)
	}
	client, err := cls.NewClient(credential, "ap-guangzhou", profile.NewClientProfile())
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"first", "second"} {
		client.WithHttpTransport(sdkTestTransport(func(r *http.Request) (*http.Response, error) {
			if !strings.Contains(r.Header.Get("Authorization"), "Credential="+version+"-id/") ||
				r.Header.Get("X-TC-Token") != version+"-token" {
				t.Error("CLS request used an incorrect credential generation")
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"fixture"}}`))}, nil
		}))
		if _, err := client.DescribeTopics(cls.NewDescribeTopicsRequest()); err != nil {
			t.Fatal(err)
		}
		if credential.GetSecretId() != version+"-id" || credential.GetSecretKey() != version+"-key" ||
			credential.GetToken() != version+"-token" {
			t.Fatal("credential getters returned an incorrect generation")
		}
		clock.advance(2 * time.Hour)
	}
	if id, key, token := credential.GetCredential(); id != "" || key != "" || token != "" {
		t.Fatal("credential returned expired values during an outage")
	}
	if c, err := chain.GetCredential(); c != nil || err == nil {
		t.Fatal("a provider chain acquisition must surface the PAM failure")
	}
}

func TestDeveloperEndpointRequestURL(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"pam.example.com", "https://pam.example.com"},
		{" pam.example.com:8443/proxy/ ", "https://pam.example.com:8443/proxy"},
		{"http://localhost:8181/", "http://localhost:8181"},
		{"https://pam.example.com/base", "https://pam.example.com/base"},
	} {
		f := &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) { return okBody(), nil }}
		p := newProviderWithFakes(t, f, &fakeOidcTokenProvider{token: "fixture"}, WithDeveloperApiEndpoint(tc.input))
		if _, err := p.GetCredentials(); err != nil {
			t.Fatal(err)
		}
		if p.GetDeveloperApiEndpoint() != tc.want || f.lastReq.URL != tc.want+"/v2/inst-123/cloudAccountRoles/_/actions/obtainAccessCredential" {
			t.Errorf("endpoint %q produced an incorrect PAM request", tc.input)
		}
		p.Close()
	}
	for _, input := range []string{" ", "ftp://example.com", "https://", "https://u@example.com", "https://example.com?a=b", "https://example.com/#part"} {
		p, err := NewIDaaSPamTencentCloudCredentialsProvider(WithRoleArn("role"), WithIdaasInstanceId("instance"),
			WithOidcTokenProvider(&fakeOidcTokenProvider{}), WithDeveloperApiEndpoint(input))
		if p != nil || err == nil {
			t.Errorf("accepted unsupported endpoint %q", input)
		}
	}
}
