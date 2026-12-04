package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type serviceTransport struct{ t *testing.T }

func (s serviceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "service.cos.myqcloud.com" {
		s.t.Fatalf("unexpected COS service endpoint %s", r.URL)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader("<ListAllMyBucketsResult/>"))}, nil
}

func TestListBucketsUsesHTTPSServiceEndpoint(t *testing.T) {
	client := newCOSClient(serviceTransport{t})
	if _, _, err := client.Service.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
}
