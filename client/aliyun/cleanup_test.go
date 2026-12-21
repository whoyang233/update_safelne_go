package aliyun

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	cas20200407 "github.com/alibabacloud-go/cas-20200407/v4/client"
	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
)

func TestCleanupCertificates(t *testing.T) {
	for _, tc := range []struct {
		name        string
		preview     bool
		wantDeletes []string
		wantError   string
	}{
		{"允许删除旧证书副本和过期证书", false, []string{"102", "103", "101"}, ""},
		{"预览只读", true, nil, ""},
		{"当前证书已过期", false, nil, "停止清理"},
		{"云资源权限不足", false, nil, "AccessDenied"},
		{"云资源未提供总数", false, nil, "引用数未知"},
		{"人工换证后中止", false, nil, "绑定已变化"},
		{"删除被拒绝", false, []string{"102"}, "AccessDenied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := OssConfig{BucketName: "test-bucket", Domain: "files.example.com"}
			prefix := uploadPrefix(config)
			var deletes []string
			var expiredPageRead bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id := r.FormValue("CertId")
				deny := func() {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"Code":"AccessDenied","Message":"test","RequestId":"test"}`)
				}
				switch action := r.Header.Get("X-Acs-Action"); action {
				case "ListUserCertificateOrder":
					if r.FormValue("OrderType") != "UPLOAD" {
						t.Error("必须限定为上传记录")
					}
					page, _ := strconv.Atoi(r.FormValue("CurrentPage"))
					entry := func(id int, name string) map[string]any {
						return map[string]any{"CertificateId": id, "Name": name, "Upload": true, "Sans": "example.com, *.example.com"}
					}
					records := []map[string]any{
						entry(100, prefix+"20260101000000"),            // 在用
						entry(102, "files.example.com_20260102030405"), // 旧版秒级名称
						entry(103, prefix+"20260103000000"),            // 副本
						entry(104, prefix+"20260104000000"),            // 更新的待用证书
						entry(105, prefix+"20260105000000"),            // 同时生效的另一张证书
						entry(106, prefix+"20260106000000"),            // 其他 OSS 域名引用
						entry(107, prefix+"20260107000000"),            // 其他产品引用
						entry(108, "manual"),
						entry(109, "other.example.com_20260109000000"),
						entry(110, prefix+"20260110000000"),
						entry(111, "files.example.com_20261311120000"),
						entry(112, "files.example.com_20260112000000"),
					}
					records[9]["Upload"] = false
					records[11]["Sans"] = "other.example.com"
					total := len(records)
					switch {
					case r.FormValue("Status") == "EXPIRED":
						expiredPageRead = true
						records = []map[string]any{entry(101, "files.example.com_202501011230")}
						total = 1
					case page == 1:
						records = records[:2]
					case page == 2:
						records = records[2:]
					default:
						t.Error("异常分页")
						deny()
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"CertificateOrderList": records, "TotalCount": total, "CurrentPage": page})
				case "GetUserCertificateDetail":
					if r.FormValue("CertFilter") != "true" {
						t.Error("不应请求私钥")
					}
					start := 1
					sha := strings.Repeat("a", 64)
					switch id {
					case "100", "103":
						start = 2
					case "105":
						start = 2
						sha = strings.Repeat("b", 64)
					case "104":
						start = 3
					case "101", "102", "106", "107":
						sha = strings.Repeat("c", 64)
					default:
						t.Errorf("不应处理证书 %s", id)
					}
					expired := id == "101" || (id == "100" && tc.name == "当前证书已过期")
					fmt.Fprintf(w, `{"CertIdentifier":"%s-cn-hangzhou","NotBefore":%d,"Expired":%t,"Sha2":%q}`, id, start, expired, sha)
				case "ListCloudResources":
					switch tc.name {
					case "云资源权限不足":
						deny()
						return
					case "云资源未提供总数":
						fmt.Fprint(w, `{"Data":[]}`)
						return
					}
					switch r.FormValue("CertIds") {
					case "[107]":
						fmt.Fprint(w, `{"Total":1,"Data":[{"CertId":107,"CloudProduct":"CDN"}]}`)
					case "[101]", "[102]", "[103]", "[106]":
						fmt.Fprint(w, `{"Total":0,"Data":[]}`)
					default:
						t.Errorf("错误的引用查询范围 %q", r.FormValue("CertIds"))
						deny()
					}
				case "":
					if r.Method != http.MethodGet || !r.URL.Query().Has("cname") {
						t.Error("清理不能修改 OSS 绑定")
					}
					active := "100"
					if tc.name == "人工换证后中止" {
						active = "900"
					}
					fmt.Fprintf(w, `<ListCnameResult>
					<Cname><Domain>files.example.com</Domain><Status>Enabled</Status><Certificate><CertId>%s-cn-hangzhou</CertId><Status>Enabled</Status></Certificate></Cname>
					<Cname><Domain>other.example.com</Domain><Status>Enabled</Status><Certificate><CertId>106-cn-hangzhou</CertId><Status>Enabled</Status></Certificate></Cname>
					</ListCnameResult>`, active)
				case "DeleteUserCertificate":
					if !expiredPageRead {
						t.Error("未查询完所有分页就删除")
					}
					deletes = append(deletes, id)
					if tc.name == "删除被拒绝" {
						deny()
						return
					}
					fmt.Fprint(w, `{"RequestId":"deleted"}`)
				default:
					t.Errorf("意外请求 %s", action)
					deny()
				}
			}))
			defer server.Close()
			client, err := oss.New(server.URL, "test", "test")
			if err != nil {
				t.Fatal(err)
			}
			cas, err := cas20200407.NewClient(&openapi.Config{
				Protocol: tea.String("http"), Endpoint: tea.String(strings.TrimPrefix(server.URL, "http://")),
				AccessKeyId: tea.String("test"), AccessKeySecret: tea.String("test"),
			})
			if err != nil {
				t.Fatal(err)
			}
			err = cleanupCertificates(client, cas, config, "100-cn-hangzhou", tc.preview)
			if (err == nil) != (tc.wantError == "") || (err != nil && !strings.Contains(err.Error(), tc.wantError)) {
				t.Errorf("期望错误 %q，实际 %v", tc.wantError, err)
			}
			if !reflect.DeepEqual(deletes, tc.wantDeletes) {
				t.Errorf("删除请求 %v，期望 %v", deletes, tc.wantDeletes)
			}
		})
	}
}
