package pam

import (
	"errors"
	"fmt"
	"testing"

	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	tcerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"
)

func isCLSAuthorizationDenial(err error) bool {
	var serviceErr *tcerrors.TencentCloudSDKError
	if !errors.As(err, &serviceErr) || serviceErr.RequestId == "" {
		return false
	}
	return serviceErr.Code == cls.UNAUTHORIZEDOPERATION || serviceErr.Code == cls.AUTHFAILURE_UNAUTHORIZEDOPERATION
}

func TestCLSProbeAuthorizationDenial(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"denied", tcerrors.NewTencentCloudSDKError(cls.UNAUTHORIZEDOPERATION, "", "request"), true},
		{"wrapped denial", fmt.Errorf("CLS: %w", tcerrors.NewTencentCloudSDKError(cls.AUTHFAILURE_UNAUTHORIZEDOPERATION, "", "request")), true},
		{"missing request ID", tcerrors.NewTencentCloudSDKError(cls.UNAUTHORIZEDOPERATION, "", ""), false},
		{"authentication failure", tcerrors.NewTencentCloudSDKError(cls.AUTHFAILURE, "permission denied", "request"), false},
		{"unknown service error", tcerrors.NewTencentCloudSDKError("InternalError", "Forbidden", "request"), false},
		{"transport error", errors.New("permission denied"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCLSAuthorizationDenial(tc.err); got != tc.want {
				t.Errorf("isCLSAuthorizationDenial() = %v, want %v", got, tc.want)
			}
		})
	}
}
