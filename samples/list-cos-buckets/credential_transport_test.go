package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	"github.com/cloud-idaas/idaas-go-core-sdk/cache"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
)

type transportClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *transportClock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *transportClock) advance(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type testOIDC struct{}

func (testOIDC) GetOidcToken() (string, error)                           { return "test-oidc", nil }
func (testOIDC) GetOidcTokenWithContext(context.Context) (string, error) { return "test-oidc", nil }

type pamHTTP struct {
	fn func() (*sdkdomain.HttpResponse, error)
}

func (f pamHTTP) ExecuteContext(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
	return f.fn()
}
func (f pamHTTP) Execute(*sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) { return f.fn() }
func (f pamHTTP) Get(string, map[string]string) (*sdkdomain.HttpResponse, error)  { return f.fn() }
func (f pamHTTP) Post(string, map[string]string, interface{}) (*sdkdomain.HttpResponse, error) {
	return f.fn()
}

func testTransport(t *testing.T, base http.RoundTripper, failRefresh bool) (*credentialTransport, *transportClock) {
	t.Helper()
	clock := &transportClock{now: time.Now().UTC().Truncate(time.Second)}
	previous := cache.GetClock()
	cache.SetClock(clock)
	t.Cleanup(func() { cache.SetClock(previous) })
	start := clock.Now()
	provider, err := pam.NewIDaaSPamTencentCloudCredentialsProvider(
		pam.WithRoleArn("test-role"), pam.WithIdaasInstanceId("test-instance"), pam.WithDeveloperApiEndpoint("https://pam.example.com"), pam.WithOidcTokenProvider(testOIDC{}),
		pam.WithHttpClient(pamHTTP{fn: func() (*sdkdomain.HttpResponse, error) {
			generation := "first"
			if clock.Now().After(start) {
				if failRefresh {
					return nil, errors.New("PAM unavailable")
				}
				generation = "second"
			}
			body, _ := json.Marshal(map[string]interface{}{"cloudAccountRoleAccessCredential": map[string]interface{}{"tencentCloudStsToken": map[string]interface{}{
				"tmpSecretId": generation + "-id", "tmpSecretKey": generation + "-key", "token": generation + "-token", "expiration": clock.Now().Add(2 * time.Minute).Format(time.RFC3339),
			}}})
			return &sdkdomain.HttpResponse{StatusCode: 200, Body: body}, nil
		}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	return &credentialTransport{provider: provider, transport: base}, clock
}

func TestCredentialTransportRotatesBeforeFiveMinutes(t *testing.T) {
	var mu sync.Mutex
	tokens := []string{}
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		token := r.Header.Get("X-Cos-Security-Token")
		id := strings.TrimSuffix(token, "-token") + "-id"
		if !strings.Contains(r.Header.Get("Authorization"), "q-ak="+id+"&") {
			t.Error("signing ID and token came from different credential snapshots")
		}
		mu.Lock()
		tokens = append(tokens, token)
		mu.Unlock()
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	transport, clock := testTransport(t, base, false)
	request, _ := http.NewRequest("GET", "https://cos.ap-guangzhou.myqcloud.com/", nil)
	send := func() {
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Error(err)
			return
		}
		response.Body.Close()
	}
	send()
	clock.advance(3 * time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); send() }()
	}
	wg.Wait()
	if len(tokens) != 33 || tokens[0] != "first-token" {
		t.Fatal("initial credential not used")
	}
	for _, token := range tokens[1:] {
		if token != "second-token" {
			t.Fatal("request signed with expired credential")
		}
	}
	if request.Header.Get("Authorization") != "" || request.Header.Get("X-Cos-Security-Token") != "" {
		t.Fatal("transport mutated shared request")
	}
}

func TestCredentialTransportRejectsExpiredCacheBeforeSigning(t *testing.T) {
	calls := 0
	transport, clock := testTransport(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
	}), true)
	request, _ := http.NewRequest("GET", "https://cos.example.com/", nil)
	response, err := transport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	clock.advance(3 * time.Minute)
	if response, err = transport.RoundTrip(request); err == nil || response != nil {
		t.Fatal("expired cache must fail before signing")
	}
	if calls != 1 {
		t.Fatal("expired credential reached downstream transport")
	}
}

func TestCredentialTransportPropagatesTransportError(t *testing.T) {
	want := errors.New("network unavailable")
	transport, _ := testTransport(t, roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, want }), false)
	request, _ := http.NewRequest("GET", "https://cos.example.com/", nil)
	if _, err := transport.RoundTrip(request); !errors.Is(err, want) {
		t.Fatalf("transport error lost: %v", err)
	}
}

func TestCredentialTransportCanceledRequest(t *testing.T) {
	transport, _ := testTransport(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("canceled request reached network")
		return nil, nil
	}), false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request, _ := http.NewRequestWithContext(ctx, "GET", "https://cos.example.com/", nil)
	if response, err := transport.RoundTrip(request); err == nil || response != nil {
		t.Fatal("canceled request must fail")
	}
}

func TestCredentialTransportDefaultTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Cos-Security-Token") != "first-token" || r.Header.Get("Authorization") == "" {
			t.Error("missing signed credential")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	transport, _ := testTransport(t, nil, false)
	request, _ := http.NewRequest("GET", server.URL, nil)
	response, err := transport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d", response.StatusCode)
	}
}
