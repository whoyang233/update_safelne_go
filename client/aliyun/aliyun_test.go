package aliyun

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cas20200407 "github.com/alibabacloud-go/cas-20200407/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
)

func testCertificatePEM(t *testing.T, start, end time.Time) string {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"files.example.com"},
		NotBefore:    start,
		NotAfter:     end,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestSyncCertificate(t *testing.T) {
	const domain = "files.example.com"
	const oldID = "123-cn-hangzhou"
	const newID = "456-cn-hangzhou"
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-24 * time.Hour)
	leaf := testCertificatePEM(t, start, now.Add(90*24*time.Hour))
	chain := leaf + testCertificatePEM(t, now.AddDate(-1, 0, 0), now.AddDate(1, 0, 0))
	files := CertConfig{CrtPath: filepath.Join(t.TempDir(), "crt"), KeyPath: filepath.Join(t.TempDir(), "key")}
	if err := os.WriteFile(files.CrtPath, []byte(chain), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.KeyPath, []byte("test\nkey\n"), 0600); err != nil {
		t.Fatal(err)
	}

	const layout = "Jan 2 15:04:05 2006 GMT"
	oldCert := oss.Certificate{
		CertId: oldID, Status: "Enabled",
		ValidStartDate: start.Add(-time.Second).Format(layout),
		ValidEndDate:   now.Add(30 * 24 * time.Hour).Format(layout),
	}
	same := oldCert
	same.ValidStartDate = start.Format(layout)
	newer := oldCert
	newer.ValidStartDate = start.Add(time.Second).Format(layout)
	newer.ValidEndDate = now.Add(time.Hour).Format(layout)
	invalidDate := oldCert
	invalidDate.ValidStartDate = "invalid"
	updated := oss.Certificate{CertId: newID, Status: "Enabled"}
	disabled := oss.Certificate{CertId: newID, Status: "Disabled"}
	manual := same
	manual.CertId = "789-cn-hangzhou"

	const complete = "list upload detail bind list"
	const initial = "list upload detail list bind list"
	for _, tc := range []struct {
		name                 string
		before, after        oss.Certificate
		wantCalls, wantError string
	}{
		{"首次绑定", oss.Certificate{}, updated, initial, ""},
		{"上传时已手动绑定", oss.Certificate{}, manual, "list upload detail list", "停止强制覆盖"},
		{"首次回查无证书随后生效", oss.Certificate{}, updated, initial + " list", ""},
		{"回查一直无证书", oss.Certificate{}, oss.Certificate{}, initial + " list list", "未返回证书信息"},
		{"回查先返回旧证书再生效", oldCert, updated, complete + " list", ""},
		{"回查权限不足", oldCert, updated, complete, "AccessDenied"},
		{"OSS还剩30天本地更新立即替换", oldCert, updated, complete, ""},
		{"生效时间相同不重复上传", same, same, "list", ""},
		{"OSS即将过期也不回退到旧证书", newer, newer, "list", ""},
		{"无法解析生效时间", invalidDate, oldCert, "list", "生效时间"},
		{"本地证书未生效", oldCert, oldCert, "list", "尚未生效"},
		{"本地证书已过期", oss.Certificate{}, oss.Certificate{}, "list", "已过期"},
		{"本地证书格式错误", oldCert, oldCert, "list", "PEM"},
		{"域名未绑定", oss.Certificate{}, oss.Certificate{}, "list", "未绑定域名"},
		{"上传缺少ID", oldCert, oldCert, "list upload", "CertId"},
		{"新证书已过期", oldCert, oldCert, "list upload detail", "已过期"},
		{"缺少新证书标识", oldCert, oldCert, "list upload detail", "CertIdentifier"},
		{"绑定冲突", oldCert, oldCert, "list upload detail bind", "InvalidArgument"},
		{"回查仍是旧证书", oldCert, oldCert, complete + " list list", "绑定未确认"},
		{"新证书未启用", oldCert, disabled, complete + " list list", "Disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := files
			var invalid string
			switch tc.name {
			case "本地证书未生效":
				invalid = testCertificatePEM(t, now.Add(time.Hour), now.Add(24*time.Hour))
			case "本地证书已过期":
				invalid = testCertificatePEM(t, start, now.Add(-time.Hour))
			case "本地证书格式错误":
				invalid = "invalid"
			}
			if invalid != "" {
				input.CrtPath = filepath.Join(t.TempDir(), "invalid.crt")
				if err := os.WriteFile(input.CrtPath, []byte(invalid), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			bound := false
			checks := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("X-Acs-Action") {
				case "ListUserCertificateOrder":
					calls = append(calls, "orders")
					fmt.Fprint(w, `{"TotalCount":0,"CurrentPage":1,"CertificateOrderList":[]}`)
				case "UploadUserCertificate":
					calls = append(calls, "upload")
					name := r.FormValue("Name")
					upload := &cas20200407.ListUserCertificateOrderResponseBodyCertificateOrderList{
						Name: tea.String(name), Upload: tea.Bool(true), CertificateId: tea.Int64(456),
					}
					if len(name) > 63 || !managedUpload(OssConfig{BucketName: "test-bucket", Domain: domain}, upload) ||
						managedUpload(OssConfig{BucketName: "other-bucket", Domain: domain}, upload) {
						t.Errorf("上传证书的归属标记错误 %q", name)
					}
					if r.FormValue("Cert") != chain || r.FormValue("Key") != "test\nkey\n" {
						t.Error("上传时需保留 PEM 换行")
					}
					if tc.name == "上传缺少ID" {
						fmt.Fprint(w, `{"RequestId":"test"}`)
					} else {
						fmt.Fprint(w, `{"CertId":456}`)
					}
				case "GetUserCertificateDetail":
					calls = append(calls, "detail")
					if r.FormValue("CertId") != "456" {
						t.Error("未查询刚上传的证书")
					}
					id := newID
					if tc.name == "缺少新证书标识" {
						id = ""
					}
					fmt.Fprintf(w, `{"CertIdentifier":%q,"Expired":%t}`, id, tc.name == "新证书已过期")
				case "":
					if r.URL.Path != "/test-bucket/" || !r.URL.Query().Has("cname") {
						t.Errorf("请求的 Bucket 或操作错误: %s", r.URL.Path)
					}
					if r.Method == http.MethodGet {
						current := tc.before
						calls = append(calls, "list")
						if bound {
							checks++
							if tc.name == "回查权限不足" {
								w.WriteHeader(http.StatusForbidden)
								fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
								return
							}
							if tc.name == "首次回查无证书随后生效" && checks == 1 {
								fmt.Fprint(w, "<ListCnameResult><Cname><Domain>files.example.com</Domain><Status>Enabled</Status></Cname></ListCnameResult>")
								return
							}
							if tc.name != "回查先返回旧证书再生效" || checks > 1 {
								current = tc.after
							}
						} else if tc.name == "上传时已手动绑定" && len(calls) > 1 {
							current = tc.after
						}
						cnames := []oss.Cname{{Domain: "other.example.com", Status: "Enabled", Certificate: newer}}
						if tc.name != "域名未绑定" {
							cnames = append(cnames, oss.Cname{Domain: domain, Status: "Enabled", Certificate: current})
						}
						if err := xml.NewEncoder(w).Encode(oss.ListBucketCnameResult{Cname: cnames}); err != nil {
							t.Error(err)
						}
						return
					}
					calls = append(calls, "bind")
					bound = true
					w.Header().Set(oss.HTTPHeaderOssRequestID, "test-request")
					var req oss.PutBucketCname
					if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						return
					}
					if r.Method != http.MethodPost || r.URL.Query().Get("comp") != "add" || req.Cname != domain {
						t.Errorf("绑定操作或域名错误: %s %s", r.Method, req.Cname)
					}
					c := req.CertificateConfiguration
					if c == nil || c.DeleteCertificate || c.CertId != newID || c.PreviousCertId != tc.before.CertId || c.Force != (tc.before.CertId == "") {
						t.Errorf("证书替换参数错误: %+v", c)
					}
					if tc.name == "绑定冲突" {
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, "<Error><Code>InvalidArgument</Code><Message>PreviousCertId mismatch</Message></Error>")
					}
				default:
					t.Errorf("非预期的 CAS 操作 %s", r.Header.Get("X-Acs-Action"))
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()

			ossClient, err := oss.New(server.URL, "test", "test")
			if err != nil {
				t.Fatal(err)
			}
			casClient, err := cas20200407.NewClient(&openapi.Config{
				Protocol:        tea.String("http"),
				Endpoint:        tea.String(strings.TrimPrefix(server.URL, "http://")),
				AccessKeyId:     tea.String("test"),
				AccessKeySecret: tea.String("test"),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = syncCertificate(ossClient, casClient, OssConfig{BucketName: "test-bucket", Domain: domain}, input, 0, 0)
			if (err == nil) != (tc.wantError == "") || (err != nil && !strings.Contains(err.Error(), tc.wantError)) {
				t.Errorf("期望错误 %q，实际 %v", tc.wantError, err)
			}
			want := tc.wantCalls
			if tc.wantError == "" {
				want += " orders orders"
			}
			if got := strings.Join(calls, " "); got != want {
				t.Errorf("调用顺序 %q，期望 %q", got, want)
			}
		})
	}
}

func TestCheckBinding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !r.URL.Query().Has("cname") || r.URL.Query().Has("comp") {
			t.Error("只读核对只能查询域名列表")
		}
		fmt.Fprint(w, `<ListCnameResult><Cname><Domain>files.example.com</Domain><Status>Enabled</Status>
			<Certificate><CertId>789-cn-hangzhou</CertId><Status>Enabled</Status>
			<ValidStartDate>Nov 3 00:00:00 2026 GMT</ValidStartDate><ValidEndDate>Feb 1 23:59:59 2027 GMT</ValidEndDate></Certificate>
			</Cname></ListCnameResult>`)
	}))
	defer server.Close()
	access := AccessConfig{KeyId: "test", Secret: "test"}
	config := OssConfig{Endpoint: server.URL, BucketName: "test-bucket", Domain: "files.example.com"}
	for _, expected := range []string{"", "789-cn-hangzhou"} {
		if err := CheckBinding(access, config, expected); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckBinding(access, config, "456-cn-hangzhou"); err == nil || !strings.Contains(err.Error(), "789-cn-hangzhou") {
		t.Errorf("核对不一致时应报告当前手动绑定的 ID，实际 %v", err)
	}
}
