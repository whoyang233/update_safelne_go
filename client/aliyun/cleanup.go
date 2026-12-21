package aliyun

import (
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"strconv"
	"strings"
	"time"

	cas20200407 "github.com/alibabacloud-go/cas-20200407/v4/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
)

// CAS 证书名最多 63 个字符。摘要区分不同 Bucket 和被截断的长域名。
func uploadPrefix(config OssConfig) string {
	domain := strings.ToLower(config.Domain)
	key := sha256.Sum256([]byte(config.BucketName + "/" + domain))
	return fmt.Sprintf("safelne-%.22s-%x_", domain, key[:8])
}

func managedUpload(config OssConfig, cert *cas20200407.ListUserCertificateOrderResponseBodyCertificateOrderList) bool {
	if !tea.BoolValue(cert.Upload) || tea.Int64Value(cert.CertificateId) <= 0 {
		return false
	}
	name := tea.StringValue(cert.Name)
	if stamp, ok := strings.CutPrefix(name, uploadPrefix(config)); ok {
		_, err := time.Parse("20060102150405", stamp)
		return err == nil
	}
	// 旧版使用完整域名和分钟或秒级时间戳。无法确定归属的截断名称不清理。
	host, stamp, ok := strings.Cut(name, "_")
	if !ok || !strings.EqualFold(host, config.Domain) {
		return false
	}
	layout := "20060102150405"
	if len(stamp) == 12 {
		layout = "200601021504"
	}
	if _, err := time.Parse(layout, stamp); err != nil {
		return false
	}
	names := strings.Split(tea.StringValue(cert.Sans), ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	leaf := x509.Certificate{DNSNames: names}
	return leaf.VerifyHostname(config.Domain) == nil
}

func PreviewCleanup(access AccessConfig, config OssConfig) error {
	client, err := newOSSClient(access, config)
	if err != nil {
		return err
	}
	current, err := bucketCertificate(client, config)
	if err != nil {
		return err
	}
	if current.CertId == "" || current.Status != "Enabled" {
		return fmt.Errorf("%s 没有已启用的证书，停止清理预览", config.Domain)
	}
	cas, err := newCASClient(access)
	if err != nil {
		return err
	}
	return cleanupCertificates(client, cas, config, current.CertId, true)
}

// 先读完所有分页，再开始删除，避免列表变短导致后续页面漏项。
func listManagedUploads(client *cas20200407.Client, config OssConfig, activeID int64) ([]int64, error) {
	var ids []int64
	seen := map[int64]bool{activeID: true}
	// 不指定 Status 只返回有效及即将过期的证书。
	for _, status := range []string{"", "EXPIRED"} {
		req := &cas20200407.ListUserCertificateOrderRequest{
			OrderType: tea.String("UPLOAD"),
			ShowSize:  tea.Int64(50),
		}
		if status != "" {
			req.Status = tea.String(status)
		}
		var read int64
		for page := int64(1); ; page++ {
			req.CurrentPage = tea.Int64(page)
			result, err := client.ListUserCertificateOrder(req)
			if err != nil {
				return nil, fmt.Errorf("清理前查询 CAS 上传证书失败: %w", err)
			}
			body := result.Body
			if body.TotalCount == nil || *body.TotalCount < 0 || tea.Int64Value(body.CurrentPage) != page {
				return nil, fmt.Errorf("CAS 证书分页信息异常，停止清理")
			}
			for _, cert := range body.CertificateOrderList {
				id := tea.Int64Value(cert.CertificateId)
				if !seen[id] && managedUpload(config, cert) {
					ids = append(ids, id)
					seen[id] = true
				}
			}
			read += int64(len(body.CertificateOrderList))
			if read >= *body.TotalCount {
				break
			}
			if len(body.CertificateOrderList) == 0 {
				return nil, fmt.Errorf("CAS 证书列表不完整，停止清理")
			}
		}
	}
	return ids, nil
}

func certificateDetail(client *cas20200407.Client, id int64) (*cas20200407.GetUserCertificateDetailResponseBody, error) {
	response, err := client.GetUserCertificateDetail(&cas20200407.GetUserCertificateDetailRequest{
		CertId: tea.Int64(id), CertFilter: tea.Bool(true),
	})
	if err != nil {
		return nil, fmt.Errorf("查询 CAS 证书 %d 失败: %w", id, err)
	}
	if tea.StringValue(response.Body.CertIdentifier) != fmt.Sprintf("%d-cn-hangzhou", id) {
		return nil, fmt.Errorf("CAS 证书 %d 标识不一致，停止清理", id)
	}
	return response.Body, nil
}

func cleanupReason(active, candidate *cas20200407.GetUserCertificateDetailResponseBody) string {
	if tea.BoolValue(candidate.Expired) {
		return "已过期"
	}
	if tea.Int64Value(candidate.NotBefore) <= 0 || *candidate.NotBefore > *active.NotBefore {
		return ""
	}
	if sha := tea.StringValue(candidate.Sha2); len(sha) == 64 && strings.EqualFold(sha, tea.StringValue(active.Sha2)) {
		return "重复副本"
	}
	if *candidate.NotBefore < *active.NotBefore {
		return "旧证书"
	}
	return ""
}

// 删除前重新核对整个 Bucket，避免清理另一域名在用的证书或覆盖人工切换。
func bucketUsesCertificate(client *oss.Client, config OssConfig, expected string, id int64) (bool, error) {
	result, err := client.ListBucketCname(config.BucketName)
	if err != nil {
		return false, fmt.Errorf("清理前核对 OSS 域名失败: %w", err)
	}
	active, used := false, false
	candidate := strconv.FormatInt(id, 10)
	for _, cname := range result.Cname {
		cert := cname.Certificate
		if strings.EqualFold(cname.Domain, config.Domain) {
			active = cname.Status == "Enabled" && cert.Status == "Enabled" && cert.CertId == expected
		}
		number, _, _ := strings.Cut(cert.CertId, "-")
		if number == candidate {
			used = true
		}
	}
	if !active {
		return false, fmt.Errorf("%s 的当前绑定已变化或无法确认，停止清理", config.Domain)
	}
	return used, nil
}

func cleanupCertificates(client *oss.Client, cas *cas20200407.Client, config OssConfig, expected string, preview bool) error {
	number, ok := strings.CutSuffix(expected, "-cn-hangzhou")
	activeID, err := strconv.ParseInt(number, 10, 64)
	if !ok || err != nil || activeID <= 0 {
		return fmt.Errorf("无法确认当前 CAS 证书 ID %q，停止清理", expected)
	}
	ids, err := listManagedUploads(cas, config, activeID)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		fmt.Println("没有符合清理条件的 CAS 上传证书")
		return nil
	}
	active, err := certificateDetail(cas, activeID)
	if err != nil {
		return err
	}
	if active.Expired == nil || *active.Expired || tea.Int64Value(active.NotBefore) <= 0 {
		return fmt.Errorf("无法确认当前 CAS 证书 %s 有效，停止清理", expected)
	}
	fmt.Printf("当前域名 %s 使用证书 %s，核对 %d 条 CAS 上传记录\n", config.Domain, expected, len(ids))
	for _, id := range ids {
		candidate, err := certificateDetail(cas, id)
		if err != nil {
			return err
		}
		reason := cleanupReason(active, candidate)
		if reason == "" {
			fmt.Printf("保留 CAS 证书 %d，未确认是旧证书或重复副本\n", id)
			continue
		}
		// 不按产品过滤，避免漏掉 CDN、负载均衡等其他产品的引用。
		resources, err := cas.ListCloudResources(&cas20200407.ListCloudResourcesRequest{
			CertIds: []*int64{tea.Int64(id)},
		})
		if err != nil {
			return fmt.Errorf("核对 CAS 证书 %d 云资源引用失败，停止清理: %w", id, err)
		}
		if resources.Body.Total == nil || *resources.Body.Total < 0 {
			return fmt.Errorf("CAS 证书 %d 的云资源引用数未知，停止清理", id)
		}
		if *resources.Body.Total != 0 || len(resources.Body.Data) != 0 {
			fmt.Printf("保留 CAS 证书 %d，仍有云资源引用\n", id)
			continue
		}
		used, err := bucketUsesCertificate(client, config, expected, id)
		if err != nil {
			return err
		}
		if used {
			fmt.Printf("保留 CAS 证书 %d，仍有 OSS 域名绑定\n", id)
			continue
		}
		if preview {
			fmt.Printf("预览：将删除 CAS 证书 %d（%s）\n", id, reason)
			continue
		}
		deleted, err := cas.DeleteUserCertificate(&cas20200407.DeleteUserCertificateRequest{CertId: tea.Int64(id)})
		if err != nil {
			return fmt.Errorf("删除 CAS 证书 %d 失败: %w", id, err)
		}
		fmt.Printf("已删除 CAS 证书 %d（%s），RequestId=%s\n", id, reason, tea.StringValue(deleted.Body.RequestId))
	}
	return nil
}
