package main

import (
	"net/http"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	"github.com/tencentyun/cos-go-sdk-v5"
)

// credentialTransport obtains one credential snapshot for each signed request.
// Fresh credentials come from the provider cache; expired credentials fail before signing.
type credentialTransport struct {
	provider  *pam.IDaaSPamTencentCloudCredentialsProvider
	transport http.RoundTripper
}

func (t *credentialTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	credential, err := t.provider.GetCredentialsWithContext(request.Context())
	if err != nil {
		return nil, err
	}
	transport := t.transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	// Each request owns its signing tuple; concurrent requests share only the connection pool.
	signer := &cos.AuthorizationTransport{
		SecretID: credential.SecretId, SecretKey: credential.SecretKey,
		SessionToken: credential.Token, Transport: transport,
	}
	return signer.RoundTrip(request)
}
