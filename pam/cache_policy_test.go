package pam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	"github.com/cloud-idaas/idaas-go-core-sdk/enums"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
)

func TestCredentialErrorBoundary(t *testing.T) {
	const marker = "synthetic-diagnostic-marker"
	for _, source := range []string{"oidc", "http", "json"} {
		for _, sentinel := range []error{nil, context.Canceled, context.DeadlineExceeded} {
			if source == "json" && sentinel != nil {
				continue
			}
			t.Run(fmt.Sprintf("%s/%v", source, sentinel), func(t *testing.T) {
				var upstream error = errors.New(marker)
				if sentinel != nil {
					upstream = fmt.Errorf("%s: %w", marker, sentinel)
				}
				client := &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
					if source == "json" {
						return &sdkdomain.HttpResponse{StatusCode: 200, Body: []byte(marker)}, nil
					}
					return nil, upstream
				}}
				oidc := &fakeOidcTokenProvider{token: "fixture"}
				p := newProviderWithFakes(t, client, oidc)
				if source == "oidc" {
					oidc.err = upstream
				}
				value, err := p.GetCredentials()
				if value != nil || err == nil || strings.Contains(err.Error(), marker) ||
					errors.Unwrap(err) != sentinel || (sentinel != nil && !errors.Is(err, sentinel)) {
					t.Fatalf("unexpected %s error boundary: error type %T", source, err)
				}
			})
		}
	}
}

func TestProviderFormatting(t *testing.T) {
	const marker = "synthetic-provider-configuration"
	p := &IDaaSPamTencentCloudCredentialsProvider{developerApiEndpoint: marker}
	for _, value := range []interface{}{p, *p} {
		for _, format := range []string{"%v", "%+v", "%#v"} {
			if got := fmt.Sprintf(format, value); strings.Contains(got, marker) {
				t.Fatalf("provider format %s exposed its configuration", format)
			}
		}
	}
}

func TestPAMCredentialExpiration(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second)
	early, late := start.Add(time.Hour), start.Add(2*time.Hour)
	const marker = "invalid-date-test-marker"
	for _, tc := range []struct {
		name   string
		parent interface{}
		text   interface{}
		native interface{}
		want   time.Time
	}{
		{name: "token only", text: late.Format(time.RFC3339), want: late},
		{name: "parent only", parent: early.Unix(), want: early},
		{name: "parent first", parent: early.Unix(), text: late.Format(time.RFC3339), want: early},
		{name: "token first", parent: late.Unix(), text: early.Format(time.RFC3339), want: early},
		{name: "native first", parent: late.Unix(), text: late.Format(time.RFC3339), native: early.Unix(), want: early},
		{name: "native only", native: early.Unix(), want: early},
		{name: "invalid native", text: late.Format(time.RFC3339), native: marker},
		{name: "malformed text", text: marker, parent: early.Unix()},
		{name: "malformed parent", text: late.Format(time.RFC3339), parent: marker},
		{name: "no deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var envelope map[string]map[string]interface{}
			if err := json.Unmarshal(pamSuccessBody(""), &envelope); err != nil {
				t.Fatal(err)
			}
			parent := envelope["cloudAccountRoleAccessCredential"]
			token := parent["tencentCloudStsToken"].(map[string]interface{})
			delete(token, "expiration")
			if tc.text != nil {
				token["expiration"] = tc.text
			}
			if tc.parent != nil {
				parent["accessCredentialExpiresAt"] = tc.parent
			}
			if tc.native != nil {
				token["expiredTime"] = tc.native
			}
			body, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			response := &sdkdomain.HttpResponse{StatusCode: 200, Body: body}
			client := &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
				return response, nil
			}}
			p := newProviderWithFakes(t, client, &fakeOidcTokenProvider{token: "fixture"})
			cred, err := p.GetCredentials()
			if tc.want.IsZero() {
				var parseError *sdkerrors.CredentialError
				if cred != nil || !errors.As(err, &parseError) || parseError.Code != "ParseError" ||
					strings.Contains(err.Error(), marker) || errors.Unwrap(err) != nil {
					t.Fatalf("expected sanitized ParseError, got %T", err)
				}
				return
			}
			if err != nil || cred == nil || !cred.Expiration.Equal(tc.want) {
				t.Fatalf("credential deadline did not match %v (error type %T)", tc.want, err)
			}
		})
	}
}

func TestExplicitFailureMode(t *testing.T) {
	for _, mode := range []enums.FailureMode{enums.FailureModeStrict, enums.FailureModeLenient} {
		t.Run(string(mode), func(t *testing.T) {
			start := time.Now().UTC().Truncate(time.Second)
			clock := withFakeClock(t, start)
			expiration := start.Add(time.Hour).Format(time.RFC3339)
			client := &fakeHttpClient{}
			client.handler = func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) {
				if client.callCount() == 1 {
					return &sdkdomain.HttpResponse{StatusCode: 200, Body: pamSuccessBody(expiration)}, nil
				}
				return &sdkdomain.HttpResponse{StatusCode: 503}, nil
			}
			p := newProviderWithFakes(t, client, &fakeOidcTokenProvider{token: "fixture"}, WithFailureMode(mode))
			if _, err := p.GetCredentials(); err != nil {
				t.Fatal(err)
			}
			clock.advance(59 * time.Minute)
			cred, err := p.GetCredentials()
			if client.callCount() != 2 {
				t.Fatal("expected an awaited refresh")
			}
			if mode == enums.FailureModeStrict {
				var serverError *sdkerrors.ServerError
				if cred != nil || !errors.As(err, &serverError) || serverError.StatusCode != 503 {
					t.Fatalf("STRICT must return the refresh error, got %T", err)
				}
			} else if cred == nil || err != nil {
				t.Fatal("LENIENT must fall back to the still-valid credential")
			}
			clock.advance(time.Minute)
			if cred, err = p.GetCredentials(); cred != nil || err == nil {
				t.Fatal("a credential must not be delivered at hard expiry")
			}
		})
	}
	for _, invalid := range []enums.FailureMode{"", "INVALID"} {
		_, err := NewIDaaSPamTencentCloudCredentialsProvider(WithFailureMode(invalid))
		var configError *sdkerrors.ConfigError
		if !errors.As(err, &configError) || configError.Code != "InvalidParameter" {
			t.Fatalf("invalid failure mode should produce ConfigError, got %T", err)
		}
	}
}

func TestCachePolicyOptionOrder(t *testing.T) {
	legacy := WithStaleValueBehavior(enums.StaleValueBehaviorAllow)
	strict := WithFailureMode(enums.FailureModeStrict)
	cfg := applyCredentialsProviderOptions([]CredentialsProviderOption{legacy, strict})
	if cfg.failureMode == nil || *cfg.failureMode != enums.FailureModeStrict || cfg.staleValueBehavior != "" {
		t.Fatal("the last failure mode must override the legacy policy")
	}
	cfg = applyCredentialsProviderOptions([]CredentialsProviderOption{strict, legacy})
	if cfg.failureMode != nil || cfg.staleValueBehavior != enums.StaleValueBehaviorAllow {
		t.Fatal("the last legacy policy must override the failure mode")
	}
}
