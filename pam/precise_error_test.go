package pam

import (
	"context"
	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
	"testing"
	"time"
)

func TestSTSColdThrottlingAndEmbeddedFailure(t *testing.T) {
	for _, tc := range []struct {
		status     int
		body, code string
		requests   int
	}{
		{400, `{"error_code":"Throttling.Api","Code":"bad","request_id":"reqpre_42:sts"}`, "Throttling.Api", 4},
		{500, `{"Code":"InvalidParameter.OverLimit","request_id":"reqpre_42:sts"}`, "InvalidParameter.OverLimit", 4},
		{500, `{"Code":"UnauthorizedOperation","request_id":"reqpre_42:sts"}`, "UnauthorizedOperation", 1},
		{200, `{"code":401,"request_id":"reqpre_42:sts"}`, "401", 1},
	} {
		response := &sdkdomain.HttpResponse{StatusCode: tc.status, Body: []byte(tc.body), Headers: map[string][]string{"X-IDaaS-Request-Id": {"req-other"}}}
		http := &fakeHttpClient{handler: func(context.Context, *sdkdomain.HttpRequest) (*sdkdomain.HttpResponse, error) { return response, nil }}
		p := newProviderWithFakes(t, http, &fakeOidcTokenProvider{token: "test"})
		p.supplier.WithRetrySleeper(func(context.Context, time.Duration) error { return nil })
		_, err := p.GetCredentials()
		got := sdkerrors.Classify(err)
		status := tc.status
		if status == 200 {
			status = 401
		}
		if got.StatusCode != status || got.ErrorCode != tc.code || got.RequestId != "reqpre_42:sts" || got.IsThrottling != (tc.requests == 4) || http.calls != tc.requests {
			t.Errorf("%s: calls=%d classification=%+v", tc.code, http.calls, got)
		}
	}
}
