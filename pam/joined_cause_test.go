//go:build go1.20

package pam

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	sdkcache "github.com/cloud-idaas/idaas-go-core-sdk/cache"
	sdkconstants "github.com/cloud-idaas/idaas-go-core-sdk/constants"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
)

func TestTencentPublicChainPreservesJoinedDiagnostics(t *testing.T) {
	const private = "private-upstream-message"
	const requestID = "reqpre_fixture"

	transport := sdkerrors.NewHttpError(sdkconstants.ProxyError, private, 502, context.DeadlineExceeded).WithRequestId(requestID)
	backoff := sdkerrors.NewCacheError(sdkcache.ErrRefreshInBackoff.Code, sdkcache.ErrRefreshInBackoff.Message, transport)
	joinedCause := sdkerrors.NewCacheError(sdkcache.ErrRefreshInBackoff.Code, sdkcache.ErrRefreshInBackoff.Message,
		errors.Join(errors.New(private), transport))
	for _, tc := range []struct {
		name        string
		upstream    error
		wantBackoff bool
		wantContext error
	}{
		{"joined backoff", fmt.Errorf("refresh: %w", errors.Join(errors.New(private), backoff)), true, context.DeadlineExceeded},
		{"joined cause", joinedCause, true, context.DeadlineExceeded},
		{"joined transport", errors.Join(errors.New(private), transport, context.Canceled), false, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeHttpClient{}
			p, err := NewIDaaSPamTencentCloudCredentialsProvider(
				WithDeveloperApiEndpoint("https://pam.example.test"),
				WithIdaasInstanceId("instance"),
				WithRoleArn("role-ext-id"),
				WithOidcTokenProvider(&fakeOidcTokenProvider{err: tc.upstream}),
				WithHttpClient(client),
			)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = p.Close() })

			cred, err := p.GetCredentials()
			if cred != nil || err == nil || client.callCount() != 0 {
				t.Fatalf("expected OIDC failure before the PAM call, got %v", err)
			}
			if errors.Is(err, sdkcache.ErrRefreshInBackoff) != tc.wantBackoff ||
				!sdkerrors.HasCode(err, sdkconstants.ProxyError) ||
				sdkerrors.RequestIdOf(err) != requestID ||
				!errors.Is(err, tc.wantContext) {
				t.Errorf("lost joined error diagnostics: %v", err)
			}
			if strings.Contains(fmt.Sprintf("%+v %#v", err, err), private) {
				t.Error("Tencent adapter exposed the upstream error message")
			}
		})
	}
}
