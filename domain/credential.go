package domain

import "time"

// TencentCloudCredential 腾讯云 STS 临时凭证。
//
// 字段可被调用方读取（腾讯云 SDK 需要 SecretId/SecretKey/Token 明文），
// 但**打印**默认脱敏，见 String。
type TencentCloudCredential struct {
	SecretId   string
	SecretKey  string
	Token      string
	Expiration time.Time
}

func (c *TencentCloudCredential) GetSecretId() string {
	return c.SecretId
}

func (c *TencentCloudCredential) GetSecretKey() string {
	return c.SecretKey
}

func (c *TencentCloudCredential) GetToken() string {
	return c.Token
}

func (c *TencentCloudCredential) GetExpiration() time.Time {
	return c.Expiration
}

// String includes only the expiration time in diagnostics.
func (c TencentCloudCredential) String() string {
	return "TencentCloudCredential{expiration=" + c.Expiration.Format(time.RFC3339) + "}"
}

// GoString 同样脱敏：%#v 常被用于"打印完整结构体"的调试路径，只实现 String()
// 会被 %#v 绕过。
func (c TencentCloudCredential) GoString() string {
	return c.String()
}
