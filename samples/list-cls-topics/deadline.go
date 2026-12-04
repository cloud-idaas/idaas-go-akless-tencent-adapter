package main

import (
	"context"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
)

// describeTopicsOnce uses one deadline for both credential acquisition and the
// CLS request. Pass newClient as makeClient and reuse the PAM provider across calls.
func describeTopicsOnce(
	ctx context.Context,
	provider *pam.IDaaSPamTencentCloudCredentialsProvider,
	makeClient func(common.CredentialIface) (*cls.Client, error),
) (*cls.DescribeTopicsResponse, error) {
	credential, err := provider.GetCredentialsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	// This client holds one STS snapshot and is used only for this operation.
	client, err := makeClient(common.NewTokenCredential(credential.SecretId, credential.SecretKey, credential.Token))
	if err != nil {
		return nil, err
	}
	return client.DescribeTopicsWithContext(ctx, cls.NewDescribeTopicsRequest())
}
