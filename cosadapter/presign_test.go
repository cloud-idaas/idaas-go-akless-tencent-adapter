package cosadapter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"
)

func TestPresignUsesOneCredentialAndCapsLifetime(t *testing.T) {
	transport, clock := testTransport(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("presigning issued a network request")
		return nil, nil
	}), false)
	bucket, _ := url.Parse("https://bucket-1234567890.cos.ap-guangzhou.myqcloud.com")
	for _, tc := range []struct {
		advance, ttl, want time.Duration
		generation         string
	}{
		{0, time.Minute, time.Minute, "first"},
		{0, time.Hour, 2 * time.Minute, "first"},
		{3 * time.Minute, time.Hour, 2 * time.Minute, "second"},
	} {
		clock.advance(tc.advance)
		signed, err := transport.PresignURL(context.Background(), bucket, http.MethodGet, "folder/object name", tc.ttl)
		if err != nil {
			t.Fatal(err)
		}
		q := signed.Query()
		start, end := clock.Now(), clock.Now().Add(tc.want)
		wantWindow := fmt.Sprintf("%d;%d", start.Unix(), end.Unix())
		official := cos.NewClient(&cos.BaseURL{BucketURL: bucket}, &http.Client{Transport: &cos.AuthorizationTransport{
			SecretID: tc.generation + "-id", SecretKey: tc.generation + "-key", SessionToken: tc.generation + "-token",
		}})
		want, err := official.Object.GetPresignedURL2(context.Background(), http.MethodGet, "folder/object name", tc.want, &cos.PresignedURLOptions{
			AuthTime: &cos.AuthTime{SignStartTime: start, KeyStartTime: start, SignEndTime: end, KeyEndTime: end},
		})
		if err != nil {
			t.Fatal("official COS signing failed")
		}
		if signed.Scheme != "https" || signed.Host != bucket.Host || signed.Path != "/folder/object name" ||
			q.Get("q-sign-time") != wantWindow || q.Get("q-key-time") != wantWindow ||
			q.Get("q-ak") != tc.generation+"-id" || q.Get("x-cos-security-token") != tc.generation+"-token" ||
			q.Get("q-header-list") != "host" || q.Get("q-signature") == "" || q.Get("q-signature") != want.Query().Get("q-signature") {
			t.Fatal("incorrect COS target, credential generation or signature window")
		}
	}
}

func TestPresignRejectsInvalidInputAndExpiredCredentials(t *testing.T) {
	bucket, _ := url.Parse("https://bucket.example.com")
	missing := NewTransport(nil, nil)
	for _, input := range []string{"http://bucket.example.com", "https://test@bucket.example.com", "https://bucket.example.com/path", "https://bucket.example.com?param=x", "https://bucket.example.com/#fragment"} {
		u, _ := url.Parse(input)
		if signed, err := missing.PresignURL(context.Background(), u, http.MethodGet, "object", time.Hour); signed != nil || err == nil || errors.Is(err, errMissingProvider) {
			t.Error("invalid bucket origin reached credential retrieval")
		}
	}
	if signed, err := missing.PresignURL(context.Background(), bucket, http.MethodGet, "object", time.Millisecond); signed != nil || err == nil || errors.Is(err, errMissingProvider) {
		t.Error("invalid lifetime reached credential retrieval")
	}
	transport, clock := testTransport(t, nil, true)
	if _, err := transport.PresignURL(context.Background(), bucket, http.MethodGet, "object", time.Minute); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if signed, err := transport.PresignURL(canceled, bucket, http.MethodGet, "object", time.Minute); signed != nil || err == nil {
		t.Error("canceled caller received a signed URL")
	}
	clock.advance(3 * time.Minute)
	if signed, err := transport.PresignURL(context.Background(), bucket, http.MethodGet, "object", time.Minute); signed != nil || err == nil {
		t.Error("presigned with expired credentials")
	}
}
