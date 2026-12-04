package pam

import (
	"math"
	"time"

	adapterconstants "github.com/cloud-idaas/idaas-go-akless-tencent-adapter/constants"
	sdkerrors "github.com/cloud-idaas/idaas-go-core-sdk/errors"
)

// credentialExpiration uses the earliest supplied deadline and rejects malformed fields.
func credentialExpiration(parent, token map[string]interface{}) (time.Time, error) {
	var earliest time.Time
	hasDeadline := false
	if raw, ok := token[adapterconstants.TencentCloudExpiration]; ok {
		text, valid := raw.(string)
		if !valid {
			return time.Time{}, sdkerrors.NewCredentialError(adapterconstants.ParseError, "invalid expiration", nil)
		}
		parsed, err := parseUTCDate(text)
		if err != nil {
			return time.Time{}, sdkerrors.NewCredentialError(adapterconstants.ParseError, "invalid expiration", nil)
		}
		earliest = parsed
		hasDeadline = true
	}
	for _, field := range []struct {
		object map[string]interface{}
		name   string
	}{{parent, "accessCredentialExpiresAt"}, {token, "expiredTime"}} {
		raw, ok := field.object[field.name]
		if !ok {
			continue
		}
		seconds, valid := raw.(float64)
		if !valid || seconds != math.Trunc(seconds) || seconds < -62135596800 || seconds > 253402300799 {
			return time.Time{}, sdkerrors.NewCredentialError(adapterconstants.ParseError, "invalid "+field.name, nil)
		}
		deadline := time.Unix(int64(seconds), 0).UTC()
		if !hasDeadline || deadline.Before(earliest) {
			earliest = deadline
		}
		hasDeadline = true
	}
	if !hasDeadline {
		return time.Time{}, sdkerrors.NewCredentialError(adapterconstants.ParseError, "PAM response has no expiration", nil)
	}
	return earliest, nil
}
