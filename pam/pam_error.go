package pam

import (
	"encoding/json"
	"fmt"

	sdkdomain "github.com/cloud-idaas/idaas-go-core-sdk/domain"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
)

// pamAPIError preserves classification and request ID without echoing response contents.
func pamAPIError(response *sdkdomain.HttpResponse) error {
	code := "PamApiError"
	var payload sdkdomain.ErrResponse
	if err := json.Unmarshal(response.Body, &payload); err == nil && sdkerrors.IsBoundedErrorCode(payload.GetErrorCode()) {
		code = payload.GetErrorCode()
	}
	requestID := response.RequestIdMatching(sdkerrors.IsValidRequestId)
	message := fmt.Sprintf("PAM API returned status %d", response.StatusCode)
	// Older consumers match all PAM HTTP failures as CredentialError(PamApiError).
	legacy := sdkerrors.NewCredentialError("PamApiError", "PAM credential request failed", nil).WithRequestId(requestID)
	if response.StatusCode >= 500 {
		return sdkerrors.NewServerError(code, message, response.StatusCode, legacy).WithRequestId(requestID)
	}
	return sdkerrors.NewClientError(code, message, legacy).WithRequestId(requestID)
}
