package aliyun

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	cas20200407 "github.com/alibabacloud-go/cas-20200407/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
)

type AccessConfig struct {
	KeyId  string
	Secret string
}

type OssConfig struct {
	Endpoint   string
	BucketName string
	Domain     string
}

type CertConfig struct {
	CrtPath string
	KeyPath string
}

func newOSSClient(access AccessConfig, config OssConfig) (*oss.Client, error) {
	if access.KeyId == "" {
		return nil, fmt.Errorf("RAM用户AccessKeyID不能为空")
	}
	if access.Secret == "" {
		return nil, fmt.Errorf("RAM用户AccessKey密钥不能为空")
	}
	if config.Endpoint == "" {
		return nil, fmt.Errorf("OSS配置项服务地址不能为空！详情参考：https://api.aliyun.com/product/Oss")
	}
	if config.BucketName == "" {
		return nil, fmt.Errorf("OSS配置项Bucket名称不能为空")
	}
	if config.Domain == "" {
		return nil, fmt.Errorf("OSS配置项绑定域名不能为空")
	}
	client, err := oss.New(config.Endpoint, access.KeyId, access.Secret)
	if err != nil {
		return nil, fmt.Errorf("创建 OSS 客户端失败: %w", err)
	}
	return client, nil
}

// CheckBinding 只查询 OSS，不读取本地私钥，也不调用 CAS。
func CheckBinding(access AccessConfig, config OssConfig, expected string) error {
	client, err := newOSSClient(access, config)
	if err != nil {
		return err
	}
	return verifyBinding(client, config, expected)
}

func Run(access AccessConfig, config OssConfig, cert CertConfig, version string) error {
	fmt.Println("====================================")
	fmt.Println("阿里云 OSS 证书同步工具 ", version)
	fmt.Println("====================================")
	fmt.Println("")

	ossClient, err := newOSSClient(access, config)
	if err != nil {
		return err
	}
	if cert.CrtPath == "" {
		return fmt.Errorf("域名对应的SSL证书公钥地址不能为空")
	}
	if cert.KeyPath == "" {
		return fmt.Errorf("域名对应的SSL证书私钥地址不能为空")
	}

	casClient, err := newCASClient(access)
	if err != nil {
		return err
	}
	return syncCertificate(ossClient, casClient, config, cert,
		2*time.Second, 4*time.Second, 8*time.Second, 16*time.Second, 30*time.Second)
}

func newCASClient(access AccessConfig) (*cas20200407.Client, error) {
	client, err := cas20200407.NewClient(&openapi.Config{
		AccessKeyId:     tea.String(access.KeyId),
		AccessKeySecret: tea.String(access.Secret),
		Endpoint:        tea.String("cas.aliyuncs.com"),
	})
	if err != nil {
		return nil, fmt.Errorf("创建 CAS 客户端失败: %w", err)
	}
	return client, nil
}

func bucketCertificate(client *oss.Client, config OssConfig) (oss.Certificate, error) {
	result, err := client.ListBucketCname(config.BucketName)
	if err != nil {
		return oss.Certificate{}, fmt.Errorf("查询 Bucket %s 的域名绑定失败: %w", config.BucketName, err)
	}
	for _, cname := range result.Cname {
		if strings.EqualFold(cname.Domain, config.Domain) {
			if cname.Status != "Enabled" {
				return oss.Certificate{}, fmt.Errorf("Bucket %s 的域名 %s 未启用，状态 %q", config.BucketName, config.Domain, cname.Status)
			}
			return cname.Certificate, nil
		}
	}
	return oss.Certificate{}, fmt.Errorf("Bucket %s 未绑定域名 %s", config.BucketName, config.Domain)
}

func syncCertificate(ossClient *oss.Client, casClient *cas20200407.Client, config OssConfig, cert CertConfig, retryDelays ...time.Duration) error {
	current, err := bucketCertificate(ossClient, config)
	if err != nil {
		return err
	}
	crt, err := os.ReadFile(cert.CrtPath)
	if err != nil {
		return fmt.Errorf("读取证书失败: %w", err)
	}
	// 只比较证书链中的第一张域名证书，上传时保留完整证书链。
	block, _ := pem.Decode(crt)
	if block == nil || block.Type != "CERTIFICATE" {
		return fmt.Errorf("本地证书 %s 不是有效的 PEM 证书", cert.CrtPath)
	}
	local, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return fmt.Errorf("解析本地证书失败: %w", err)
	}
	if current.CertId != "" {
		start, err := time.Parse("Jan _2 15:04:05 2006 GMT", current.ValidStartDate)
		if err != nil {
			return fmt.Errorf("解析 %s 的 OSS 证书生效时间失败: %w", config.Domain, err)
		}
		if !local.NotBefore.After(start) {
			if current.Status != "Enabled" {
				return fmt.Errorf("%s 当前证书 %s 未启用，状态 %q，本地证书没有更新", config.Domain, current.CertId, current.Status)
			}
			fmt.Printf("%s 本地证书生效时间 %s 不晚于 OSS 证书 %s，跳过更新\n", config.Domain, local.NotBefore, start)
			return cleanupCertificates(ossClient, casClient, config, current.CertId, false)
		}
	}
	now := time.Now()
	if now.Before(local.NotBefore) {
		return fmt.Errorf("%s 本地证书尚未生效，生效时间 %s", config.Domain, local.NotBefore)
	}
	if now.After(local.NotAfter) {
		return fmt.Errorf("%s 本地证书已过期，到期时间 %s", config.Domain, local.NotAfter)
	}

	identifier, err := uploadCert(casClient, config, crt, cert.KeyPath)
	if err != nil {
		return err
	}

	// 首次绑定需要 Force。上传期间若已有证书被绑定，不能强制覆盖。
	if current.CertId == "" {
		latest, err := bucketCertificate(ossClient, config)
		if err != nil {
			return err
		}
		if latest.CertId != "" {
			return fmt.Errorf("%s 已绑定证书 %s，停止强制覆盖", config.Domain, latest.CertId)
		}
	}
	request := oss.PutBucketCname{
		Cname: config.Domain,
		CertificateConfiguration: &oss.CertificateConfiguration{
			CertId:         identifier,
			PreviousCertId: current.CertId,
			Force:          current.CertId == "",
		},
	}
	var headers http.Header
	if err := ossClient.PutBucketCnameWithCertificate(config.BucketName, request, oss.GetResponseHeader(&headers)); err != nil {
		return fmt.Errorf("Bucket %s 域名 %s 绑定证书 %s 失败: %w", config.BucketName, config.Domain, identifier, err)
	}
	fmt.Printf("OSS 已接收 %s 证书 %s 的绑定请求，RequestId=%s\n", config.Domain, identifier, headers.Get(oss.HTTPHeaderOssRequestID))
	if err := verifyBinding(ossClient, config, identifier, retryDelays...); err != nil {
		return err
	}
	return cleanupCertificates(ossClient, casClient, config, identifier, false)
}

func verifyBinding(client *oss.Client, config OssConfig, expected string, retryDelays ...time.Duration) error {
	for attempt := 0; ; attempt++ {
		bound, err := bucketCertificate(client, config)
		if err != nil {
			return err
		}
		if bound.CertId != "" && bound.Status == "Enabled" && (expected == "" || bound.CertId == expected) {
			fmt.Printf("已确认 Bucket %s 域名 %s 绑定并启用证书 %s，有效期 %s 至 %s\n",
				config.BucketName, config.Domain, bound.CertId, bound.ValidStartDate, bound.ValidEndDate)
			return nil
		}
		if attempt == len(retryDelays) {
			if bound.CertId == "" {
				if len(retryDelays) == 0 {
					return fmt.Errorf("Bucket %s 域名 %s 未返回证书信息，请核对 OSS 控制台的域名管理", config.BucketName, config.Domain)
				}
				return fmt.Errorf("%s 绑定未确认，期望证书 %s，回查 %d 次后 OSS 仍未返回证书信息，请用 aliyun-check 核对当前绑定", config.Domain, expected, attempt+1)
			}
			if expected == "" {
				return fmt.Errorf("%s 当前证书 %s 未启用，状态 %q", config.Domain, bound.CertId, bound.Status)
			}
			return fmt.Errorf("%s 绑定未确认，期望证书 %q，OSS 返回证书 %q，状态 %q", config.Domain, expected, bound.CertId, bound.Status)
		}
		fmt.Printf("%s 暂未确认新证书，%s 后仅回查 OSS\n", config.Domain, retryDelays[attempt])
		time.Sleep(retryDelays[attempt])
	}
}

func uploadCert(client *cas20200407.Client, config OssConfig, crt []byte, keyPath string) (string, error) {
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return "", fmt.Errorf("读取私钥失败: %w", err)
	}

	upload, err := client.UploadUserCertificate(&cas20200407.UploadUserCertificateRequest{
		Name: tea.String(uploadPrefix(config) + time.Now().Format("20060102150405")),
		Cert: tea.String(string(crt)),
		Key:  tea.String(string(key)),
	})
	if err != nil {
		// 上传请求的 URL 可能包含私钥，不能直接打印网络错误中的完整请求。
		if sdkErr, ok := err.(*tea.SDKError); ok {
			return "", fmt.Errorf("上传 CAS 证书失败: %s %s", tea.StringValue(sdkErr.Code), tea.StringValue(sdkErr.Message))
		}
		return "", fmt.Errorf("上传 CAS 证书失败 (%T)", err)
	}
	if tea.Int64Value(upload.Body.CertId) <= 0 {
		return "", fmt.Errorf("CAS 上传未返回有效的 CertId，停止绑定 %s", config.Domain)
	}
	detail, err := client.GetUserCertificateDetail(&cas20200407.GetUserCertificateDetailRequest{
		CertId:     upload.Body.CertId,
		CertFilter: tea.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("获取 CAS 证书详情失败: %w", err)
	}
	if tea.BoolValue(detail.Body.Expired) {
		return "", fmt.Errorf("%s 上传的证书已过期", config.Domain)
	}
	identifier := tea.StringValue(detail.Body.CertIdentifier)
	if identifier == "" {
		return "", fmt.Errorf("CAS 未返回证书标识 CertIdentifier，停止绑定 %s", config.Domain)
	}
	return identifier, nil
}
