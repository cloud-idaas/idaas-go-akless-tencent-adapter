package cosadapter

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/cloud-idaas/idaas-go-core-sdk/cache"
	"github.com/tencentyun/cos-go-sdk-v5"
)

// PresignURL signs an object URL for a trusted HTTPS bucket origin. The URL
// authorizes its holder until the earlier of ttl and the signing STS expiration.
func (t *Transport) PresignURL(ctx context.Context, bucketURL *url.URL, method, objectKey string, ttl time.Duration) (*url.URL, error) {
	if ctx == nil {
		return nil, errors.New("COS presigning requires a context")
	}
	if bucketURL == nil || bucketURL.Scheme != "https" || bucketURL.Hostname() == "" || bucketURL.User != nil ||
		bucketURL.Opaque != "" || (bucketURL.Path != "" && bucketURL.EscapedPath() != "/") ||
		bucketURL.RawQuery != "" || bucketURL.ForceQuery || bucketURL.Fragment != "" {
		return nil, errors.New("COS presigning requires an HTTPS bucket origin")
	}
	if ttl < time.Second {
		return nil, errors.New("COS signature lifetime must be at least one second")
	}
	if method == "" || objectKey == "" {
		return nil, errors.New("COS presigning requires an HTTP method and an object key")
	}
	if t.provider == nil {
		return nil, errMissingProvider
	}
	credential, err := t.provider.GetCredentialsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	start := cache.GetClock().Now()
	end := start.Add(ttl)
	if credential.Expiration.Before(end) {
		end = credential.Expiration
	}
	if end.Unix() <= start.Unix() {
		return nil, errors.New("COS signing credential expires too soon")
	}
	authTime := &cos.AuthTime{SignStartTime: start, SignEndTime: end, KeyStartTime: start, KeyEndTime: end}
	query := url.Values{"x-cos-security-token": {credential.Token}}
	options := &cos.PresignedURLOptions{Query: &query, AuthTime: authTime}
	client := cos.NewClient(&cos.BaseURL{BucketURL: bucketURL}, nil)
	signed, err := client.Object.GetPresignedURL(ctx, method, objectKey, credential.SecretId, credential.SecretKey, ttl, options)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil || signed.Scheme != "https" || signed.Host != bucketURL.Host || signed.User != nil {
		// An upstream URL error can contain its query, including the STS token.
		return nil, errors.New("could not presign COS object URL")
	}
	return signed, nil
}
