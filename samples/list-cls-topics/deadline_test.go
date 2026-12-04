package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	sdkhttp "github.com/cloud-idaas/idaas-go-core-sdk/http"
	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
)

type fixtureOIDC struct{}

func (fixtureOIDC) GetOidcToken() (string, error)                           { return "fixture", nil }
func (fixtureOIDC) GetOidcTokenWithContext(context.Context) (string, error) { return "fixture", nil }

type fixturePAM struct {
	sdkhttp.HttpClient
	respond func(context.Context) (*sdkdomain.HttpResponse, error)
}

func (p fixturePAM) ExecuteContext(ctx context.Context, _ *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
	return p.respond(ctx)
}

type fixtureCLS func(*http.Request) (*http.Response, error)

func (f fixtureCLS) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDescribeTopicsOnceUsesCallerContext(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	p, err := pam.NewIDaaSPamTencentCloudCredentialsProvider(
		pam.WithRoleArn("role"), pam.WithIdaasInstanceId("instance"), pam.WithDeveloperApiEndpoint("https://pam.example.test"),
		pam.WithOidcTokenProvider(fixtureOIDC{}), pam.WithHttpClient(fixturePAM{respond: func(ctx context.Context) (*sdkdomain.HttpResponse, error) {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return nil, errors.New("released")
			}
		}}))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := describeTopicsOnce(ctx, p, func(common.CredentialIface) (*cls.Client, error) {
			return nil, errors.New("unexpected CLS client creation")
		})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("credential refresh did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("caller cancellation was lost while fetching credentials")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("caller waited for the shared PAM refresh")
	}
}

func TestDescribeTopicsOnceSignsAndCancelsCLS(t *testing.T) {
	expiration := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	body := fmt.Sprintf(`{"cloudAccountRoleAccessCredential":{"tencentCloudStsToken":{"tmpSecretId":"fixture-id","tmpSecretKey":"fixture-key","token":"fixture-token","expiration":%q}}}`, expiration)
	p, err := pam.NewIDaaSPamTencentCloudCredentialsProvider(
		pam.WithRoleArn("role"), pam.WithIdaasInstanceId("instance"), pam.WithDeveloperApiEndpoint("https://pam.example.test"),
		pam.WithOidcTokenProvider(fixtureOIDC{}), pam.WithHttpClient(fixturePAM{respond: func(context.Context) (*sdkdomain.HttpResponse, error) {
			return &sdkdomain.HttpResponse{StatusCode: 200, Body: []byte(body)}, nil
		}}))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, cancelRequest := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		observed := false
		response, err := describeTopicsOnce(ctx, p, func(credential common.CredentialIface) (*cls.Client, error) {
			client, err := newClient(credential)
			if err != nil {
				return nil, err
			}
			client.WithHttpTransport(fixtureCLS(func(r *http.Request) (*http.Response, error) {
				observed = true
				if !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-id/") || r.Header.Get("X-TC-Token") != "fixture-token" {
					t.Error("CLS did not sign with the acquired snapshot")
				}
				if cancelRequest {
					cancel()
					if !errors.Is(r.Context().Err(), context.Canceled) {
						t.Error("CLS request did not inherit the caller's cancellation")
					}
					return nil, context.Canceled
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"fixture"}}`))}, nil
			}))
			return client, nil
		})
		cancel()
		if !observed || (cancelRequest && err == nil) || (!cancelRequest && (err != nil || response == nil)) {
			t.Error("unexpected CLS request result")
		}
	}
}
