package pam

import "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"

var _ common.Provider = (*IDaaSPamTencentCloudCredentialsProvider)(nil)

// GetCredential implements the Tencent Cloud SDK provider chain. The returned
// credential reads the current signing tuple whenever the SDK signs a request.
// Tencent's signer passes no request context and receives empty fields on refresh
// failure. Use GetCredentialsWithContext for a request-scoped signing snapshot.
func (p *IDaaSPamTencentCloudCredentialsProvider) GetCredential() (common.CredentialIface, error) {
	if _, err := p.GetCredentials(); err != nil {
		return nil, err
	}
	return sdkCredential{p}, nil
}

type sdkCredential struct {
	provider *IDaaSPamTencentCloudCredentialsProvider
}

func (c sdkCredential) GetCredential() (string, string, string) {
	credential, err := c.provider.GetCredentials()
	if err != nil {
		// CredentialIface has no error return. Never sign with an expired tuple.
		return "", "", ""
	}
	return credential.SecretId, credential.SecretKey, credential.Token
}

func (c sdkCredential) GetSecretId() string {
	id, _, _ := c.GetCredential()
	return id
}

func (c sdkCredential) GetSecretKey() string {
	_, key, _ := c.GetCredential()
	return key
}

func (c sdkCredential) GetToken() string {
	_, _, token := c.GetCredential()
	return token
}
