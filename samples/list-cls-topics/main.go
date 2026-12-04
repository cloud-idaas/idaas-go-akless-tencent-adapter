package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/cloud-idaas/idaas-go-akless-tencent-adapter/pam"
	"github.com/cloud-idaas/idaas-go-core-sdk/factory"
	cls "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/cls/v20201016"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
)

const requestTimeout = 30 * time.Second

// roleArn / region 从环境变量取，让示例无需改代码即可跑真实环境：
//
//	TENCENT_CLOUD_ROLE_ARN —— PAM 中配置的腾讯云账号角色外部标识
//	TENCENT_CLOUD_REGION   —— 地域，默认 ap-guangzhou
func roleArn() string {
	v := os.Getenv("TENCENT_CLOUD_ROLE_ARN")
	if v == "" {
		log.Fatal("缺 TENCENT_CLOUD_ROLE_ARN：请先 export TENCENT_CLOUD_ROLE_ARN='qcs::cam::uin/<uin>:roleName/<role>'（PAM 中配置的腾讯云账号角色外部标识）")
	}
	return v
}

func region() string {
	if v := os.Getenv("TENCENT_CLOUD_REGION"); v != "" {
		return v
	}
	return "ap-guangzhou"
}

// durationOptions allows the example to request a lifetime within the role's limit.
func durationOptions() []pam.CredentialsProviderOption {
	value := os.Getenv("TENCENT_CLOUD_STS_DURATION_SECONDS")
	if value == "" {
		log.Print("使用 PAM 默认有效期")
		return nil
	}
	seconds, err := strconv.Atoi(value)
	if err != nil {
		log.Fatalf("TENCENT_CLOUD_STS_DURATION_SECONDS must be an integer: %v", err)
	}
	log.Printf("请求 STS 有效期 %d 秒", seconds)
	return []pam.CredentialsProviderOption{pam.WithDurationSeconds(seconds)}
}

// describeConfigSource 说明配置将从哪里加载，排障时第一眼就要看到这个。
func describeConfigSource() string {
	if p := os.Getenv("CLOUD_IDAAS_CONFIG_PATH"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return fmt.Sprintf("%s（CLOUD_IDAAS_CONFIG_PATH，文件不可读：%v）", p, err)
		}
		return p + "（CLOUD_IDAAS_CONFIG_PATH）"
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cloud_idaas/client-config.json") + "（默认路径，未设 CLOUD_IDAAS_CONFIG_PATH）"
}

func newClient(cred common.CredentialIface) (*cls.Client, error) {
	httpProfile := profile.NewHttpProfile()
	// 用地域化 endpoint（集成实测可用）；全局 cls.tencentcloudapi.com 在部分地域不可路由。
	httpProfile.Endpoint = fmt.Sprintf("cls.%s.tencentcloudapi.com", region())
	clientProfile := profile.NewClientProfile()
	clientProfile.HttpProfile = httpProfile

	return cls.NewClient(cred, region(), clientProfile)
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)

	log.Printf("初始化 IDaaS Core SDK，配置来源：%s", describeConfigSource())
	if err := factory.Init(); err != nil {
		log.Fatalf("初始化失败：%v", err)
	}

	provider, err := pam.GetTencentCloudCredentialsProviderWithOptions(roleArn(), durationOptions()...)
	if err != nil {
		log.Fatalf("创建提供者失败：%v", err)
	}
	defer provider.Close()
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	log.Printf("调用 CLS DescribeTopics，地域 %s，包含取凭证在内的时限 %s", region(), requestTimeout)
	response, err := describeTopicsOnce(ctx, provider, newClient)
	if err != nil {
		log.Fatalf("DescribeTopics 失败：%v", err)
	}
	log.Printf("返回 %d 个 topic", len(response.Response.Topics))
	for _, topic := range response.Response.Topics {
		fmt.Printf("TopicId: %s | TopicName: %s | LogsetId: %s\n",
			*topic.TopicId, *topic.TopicName, *topic.LogsetId)
	}
}
