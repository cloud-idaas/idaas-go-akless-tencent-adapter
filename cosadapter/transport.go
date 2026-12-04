// Package cosadapter signs Tencent COS requests with credentials from IDaaS PAM.
package cosadapter

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	"github.com/tencentyun/cos-go-sdk-v5"
)

// Transport signs each HTTPS request with one current STS credential snapshot.
type Transport struct {
	provider *pam.IDaaSPamTencentCloudCredentialsProvider
	base     http.RoundTripper
}

var _ cos.TransportIface = (*Transport)(nil)
var _ http.RoundTripper = (*Transport)(nil)

var errMissingProvider = errors.New("missing COS credential provider")

// NewTransport uses provider for credential rotation and base for HTTP requests.
// A nil base uses http.DefaultTransport.
func NewTransport(provider *pam.IDaaSPamTencentCloudCredentialsProvider, base http.RoundTripper) *Transport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &Transport{provider: provider, base: base}
}

// GetTencentCloudCOSCredentialsProvider creates a COS transport from Core factory defaults.
func GetTencentCloudCOSCredentialsProvider(roleArn string, options ...pam.CredentialsProviderOption) (*Transport, error) {
	provider, err := pam.GetTencentCloudCredentialsProviderWithOptions(roleArn, options...)
	if err != nil {
		return nil, err
	}
	return NewTransport(provider, nil), nil
}

// GetCredential implements the COS credential interface. Native COS presigning
// bypasses RoundTrip. Use PresignURL to enforce HTTPS and the STS expiration.
func (t *Transport) GetCredential() (string, string, string, error) {
	if t.provider == nil {
		return "", "", "", errMissingProvider
	}
	c, err := t.provider.GetCredentials()
	if err != nil {
		return "", "", "", err
	}
	return c.SecretId, c.SecretKey, c.Token, nil
}

// RoundTrip signs the request only after validating its destination.
func (t *Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	signer, err := t.signer(request)
	if err != nil {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		return nil, err
	}
	return signer.RoundTrip(request)
}

func (t *Transport) signer(request *http.Request) (*cos.AuthorizationTransport, error) {
	if request.URL == nil || request.URL.Scheme != "https" || request.URL.Hostname() == "" || request.URL.User != nil {
		return nil, errors.New("COS signing requires an HTTPS URL without user information")
	}
	if previous := request.Response; previous != nil {
		if previous.Request == nil || previous.Request.URL == nil || !strings.EqualFold(previous.Request.URL.Host, request.URL.Host) {
			return nil, errors.New("COS signing refused a redirect without a matching source host")
		}
	}
	if t.provider == nil {
		return nil, errMissingProvider
	}
	ctx, cancel := context.WithTimeout(request.Context(), 30*time.Second)
	defer cancel()
	c, err := t.provider.GetCredentialsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &cos.AuthorizationTransport{
		SecretID: c.SecretId, SecretKey: c.SecretKey, SessionToken: c.Token, Transport: t.base,
	}, nil
}

// Close releases resources held by the underlying PAM provider.
func (t *Transport) Close() error {
	if t.provider == nil {
		return errMissingProvider
	}
	return t.provider.Close()
}
