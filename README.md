# 雷池与阿里云 OSS 证书同步工具

将本地已有的 PEM 证书链和私钥同步到长亭雷池 WAF 或阿里云 OSS 自定义域名。工具不申请或续签证书。请先用现有的签发工具更新本地文件，再运行同步命令。

> [!WARNING]
> **v0.4 的 `aliyun` 和 `all` 会自动清理阿里云数字证书管理服务（CAS）中的记录，删除后无法通过本工具恢复。** 即使本次跳过换证，也可能执行清理。已有绑定时，建议先运行 `aliyun-check` 和 `aliyun-cleanup-preview`。首次绑定前请先阅读[自动清理规则](#自动清理规则)。

[安装与升级](#安装与升级) · [配置文件](#配置文件) · [OSS 操作](#oss-操作) · [雷池操作](#雷池操作) · [定时执行](#定时执行) · [故障排查](#故障排查) · [源码构建](#源码构建)

## 命令速查

以下示例统一将下载的程序命名为 `update_safelne`。**不带参数会执行雷池更新**，查看用法请用 `help`。

| 命令 | 用途 | 是否修改云端或雷池 |
| --- | --- | --- |
| `./update_safelne --version` | 输出 `v0.4` | 否，无需 `.env` |
| `./update_safelne help` | 查看可用命令 | 否，无需 `.env` |
| `./update_safelne aliyun-check` | 查询 OSS 当前证书 ID、启用状态和有效期 | 否 |
| `./update_safelne aliyun-check 123456-cn-hangzhou` | 核对完整证书 ID，示例值需替换 | 否 |
| `./update_safelne aliyun-cleanup-preview` | 依据当前绑定预览 CAS 待删除记录 | 否 |
| `./update_safelne aliyun` | 同步一个 Bucket 的一个自定义域名，并自动清理 CAS | 是 |
| `./update_safelne safeline` | 更新指定 ID 的雷池证书，等同于不带参数 | 是 |
| `./update_safelne all` | 先执行 OSS 同步和清理，再执行雷池更新 | 是 |

## 安装与升级

在 Linux 上运行 `uname -m` 选择程序，另下载同一版本的 [SHA256SUMS](https://github.com/whoyang233/update_safelne_go/releases/download/v0.4/SHA256SUMS)。完整变更见 [v0.4 发布页](https://github.com/whoyang233/update_safelne_go/releases/tag/v0.4)。

| `uname -m` 输出 | 下载 |
| --- | --- |
| `x86_64` | [update_safelne_linux_amd64_0.4](https://github.com/whoyang233/update_safelne_go/releases/download/v0.4/update_safelne_linux_amd64_0.4) |
| `aarch64` | [update_safelne_linux_arm64_0.4](https://github.com/whoyang233/update_safelne_go/releases/download/v0.4/update_safelne_linux_arm64_0.4) |

### 首次安装

也可直接复制下面的命令。示例使用 Bash、curl、awk 和 GNU coreutils。请将 `/opt/updateCert` 换成运行账户可写的**新目录**。脚本先校验，再安装。目标程序已存在时会停止。

```bash
(
  set -eu
  case "$(uname -m)" in
    x86_64)  arch=amd64 ;;
    aarch64) arch=arm64 ;;
    *) echo "当前架构请从源码构建" >&2; exit 1 ;;
  esac
  dir=/opt/updateCert
  mkdir -p "$dir"
  cd "$dir"
  test ! -e ./update_safelne || { echo "程序已存在，请按升级步骤操作" >&2; exit 1; }
  base=https://github.com/whoyang233/update_safelne_go/releases/download/v0.4
  file="update_safelne_linux_${arch}_0.4"
  curl -fL "$base/$file" -o "$file"
  curl -fL "$base/SHA256SUMS" -o SHA256SUMS
  awk -v f="$file" '$2 == f' SHA256SUMS | sha256sum -c -
  install -m 755 "$file" ./update_safelne
  ./update_safelne --version
)
```

手动下载时，将程序和校验文件放在同一空目录，执行 `sha256sum --ignore-missing -c SHA256SUMS`，确认目标文件显示 `OK` 后再安装。

### 从旧版升级

1. 暂停原有定时任务，记录运行目录、程序文件名和参数。保留原来的 `.env` 和证书文件，不要用示例配置覆盖。
2. 将新版程序和校验文件下载到单独目录，按上面的方式校验。以下假设已将通过校验的 AMD64 程序放入原运行目录。ARM64 请替换文件名。
3. 在原目录试运行新版。若旧程序名为 `update_safelne-linux-amd64`，替换时沿用原名，或同步调整定时任务里的路径。

```bash
cd /opt/updateCert
install -m 755 update_safelne_linux_amd64_0.4 ./update_safelne.new
./update_safelne.new --version
# 仅在已配置 OSS 且有已启用证书时执行以下两条只读命令
./update_safelne.new aliyun-check
./update_safelne.new aliyun-cleanup-preview
```

核对预览、权限和配置后，备份旧程序并切换。下面假设旧程序名为 `update_safelne`，备份文件尚不存在。

```bash
test ! -e ./update_safelne.bak &&
  cp -p ./update_safelne ./update_safelne.bak &&
  mv ./update_safelne.new ./update_safelne &&
  ./update_safelne --version
```

确认版本和手动执行结果后再恢复定时任务。如需回退，暂停任务并执行 `cp -p ./update_safelne.bak ./update_safelne`。回退程序不会撤销已完成的换证，也不会恢复已删除的 CAS 记录。

## 配置文件

除 `help` 和 `--version` 外，程序从**当前工作目录**加载 `.env`。即便使用程序的绝对路径，也要先切到配置目录。进程中已有的同名环境变量优先于文件内容。

```bash
cd /opt/updateCert
umask 077
test -e .env || touch .env
chmod 600 .env
```

编辑 `.env`，只保留要使用的配置段。将示例值替换为实际值。密钥、Token 和私钥不要提交到仓库或粘贴到公开日志。

```dotenv
# 两种同步共用，建议填写绝对路径
CERT_CRT_PATH=/live/cert/fullchain.pem
CERT_KEY_PATH=/live/cert/privkey.pem

# 阿里云 OSS
ALIYUN_ACCESS_KEY_ID=
ALIYUN_ACCESS_SECRET=
ALIYUN_OSS_Endpoint=https://oss-cn-zhangjiakou.aliyuncs.com
ALIYUN_OSS_BUCKET_NAME=example-bucket
ALIYUN_OSS_DOMAIN=files.example.com

# 长亭雷池
BASE_SERVER_URL=https://127.0.0.1:9443
API_TOKEN=
CERT_ID=1
```

| 使用场景 | 需要的配置 |
| --- | --- |
| OSS 核对或预览 | OSS 段的 5 个变量，无需本地证书和私钥 |
| OSS 同步 | OSS 段和两个文件路径 |
| 雷池同步 | 雷池段和两个文件路径。地址和 ID 有默认值，建议显式填写 |
| `all` | 全部配置，两个目标共用一套证书和私钥 |

- `CERT_CRT_PATH` 指向 PEM 证书链文件，第一张应为域名证书，后面依次放中间证书。`CERT_KEY_PATH` 指向与其匹配的 PEM 私钥。运行账户需能读取两个文件。
- **注意变量名大小写**，程序读取 `ALIYUN_OSS_Endpoint` 和 `ALIYUN_ACCESS_SECRET`。Endpoint 使用 Bucket 所在地域的 OSS 服务地址，不拼接 Bucket 名、业务域名或路径。
- `ALIYUN_OSS_DOMAIN` 只填已绑定的域名，如 `files.example.com`。多域名或两端使用不同证书时，为每组配置建立独立目录，分别切换到对应目录运行同一程序。

## OSS 操作

### 准备域名与权限

在 OSS 控制台选中目标 Bucket，在域名管理中添加并启用自定义域名，按控制台提示完成验证和 DNS 解析。工具只处理已绑定域名的证书，不创建域名或修改 DNS。若使用 CDN 加速，公网 HTTPS 还需检查 [CDN 的证书配置](https://help.aliyun.com/zh/oss/user-guide/access-oss-by-https-protocol)。

使用专用 RAM 用户的 AccessKey。下表按操作列出权限，执行完整的 `aliyun` 或 `all` 需要覆盖全部步骤。仅核对 OSS 时只需第一行。

| 操作 | RAM Action |
| --- | --- |
| [查询 Bucket 域名](https://help.aliyun.com/zh/oss/developer-reference/listcname) | `oss:ListCname` |
| 预览清理，另需[列举上传记录](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-listusercertificateorder)、[查询证书详情](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-getusercertificatedetail)和[查询云资源引用](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-listcloudresources) | `yundun-cert:ListUserCertificateOrder`、`yundun-cert:GetUserCertificateDetail`、`yundun-cert:ListCloudResources` |
| [上传本地证书到 CAS](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-uploadusercertificate) | `yundun-cert:UploadUserCertificate` |
| [绑定或替换 OSS 证书](https://help.aliyun.com/zh/oss/developer-reference/putcname) | `oss:PutCname`、`yundun-cert:DescribeCertificatePrivateKey`、`yundun-cert:DescribeSSLCertificatePublicKeyDetail`、`yundun-cert:CreateSSLCertificateWithName` |
| [实际删除 CAS 记录](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-deleteusercertificate) | `yundun-cert:DeleteUserCertificate` |

### 首次绑定与日常换证

先在 `.env` 所在目录核对当前状态。以下两条命令只读。

```bash
./update_safelne aliyun-check
./update_safelne aliyun-cleanup-preview
```

- **已有证书**时，核对 Bucket、域名、完整证书 ID、有效期及预览结果。若希望保留某条待删除记录，先不要执行 `aliyun` 或 `all`。v0.4 没有关闭自动清理的参数。
- **首次绑定**时，若已确认域名已启用且尚未配置证书，核对会提示没有证书信息，预览也无法建立比较基准。请先在控制台检查历史上传记录。若提示域名未绑定、未启用或权限不足，应先处理对应错误。

确认后执行同步，再查询实际绑定。同步会上传证书和私钥，可能永久删除符合条件的 CAS 记录。

```bash
./update_safelne aliyun && ./update_safelne aliyun-check
```

核对成功时，输出类似下面的内容。

```text
已确认 Bucket example-bucket 域名 files.example.com 绑定并启用证书 123456-cn-hangzhou，有效期 Nov  3 00:00:00 2026 GMT 至 Feb  1 23:59:59 2027 GMT
```

也可执行 `./update_safelne aliyun-check 123456-cn-hangzhou`，将示例替换为日志中的完整 ID。核对只查询一次。ID 不一致、未启用或未读到证书时返回非零退出码。手动换证后，当前 ID 可能与上次上传的 ID 不同。

| OSS 当前状态 | 程序行为 |
| --- | --- |
| 域名已启用，未绑定证书 | 上传到 CAS 后再次检查域名。若此时已有人绑定证书，停止强制覆盖 |
| 本地证书 `NotBefore` 晚于 OSS 的 `ValidStartDate` | 立即换证，不等待到期。携带旧证书完整 ID 直接替换，不先解绑 |
| 生效时间相同或本地更早 | 当前证书已启用时跳过上传，仍检查清理。即使本地文件修改时间或到期时间更晚，也不会触发换证 |
| 待上传证书尚未生效、已过期或无法解析 | 停止同步，不执行清理 |

OSS 接收绑定请求后，程序记录 `RequestId` 并立即回查。若尚未确认，依次等待 2、4、8、16、30 秒再查，最多查询 6 次。期间不重复上传或绑定。接口报错会立即停止。只有目标 ID 一致且状态为 `Enabled` 才确认绑定成功。

### 自动清理规则

清理只针对 CAS 上传记录，不删除本地文件、不解绑域名，也不吊销证书。同步或绑定核对失败时不执行清理。

1. **识别归属。** 新版名称含 `safelne-` 前缀、Bucket 和域名的摘要及时间戳。旧版按完整域名、下划线和 12 或 14 位时间戳识别，并检查证书 SAN 是否覆盖该域名。其他工具或手动上传的同规则记录可能被识别为旧版记录。
2. **筛选记录。** 排除当前 ID，清理已过期的证书、生效时间更早的旧证书（包括仍有效的旧证书）以及与当前证书 SHA-256 指纹相同的副本。保留更新的待用证书、生效时间相同但指纹不同的证书。
3. **复核引用。** 逐条查询 CAS 可见的云资源，并重新检查当前 Bucket 的全部域名绑定。有引用就保留。查询异常或当前绑定变化会中止清理，已完成的换证和删除不会回滚。

预览依据**当前**绑定，不会模拟切换到本地新证书后的状态。换证后，原来在用的证书也可能进入清理范围。CAS 无法发现未同步的云资源和外部部署，请单独确认这些用途。

### 验证公网证书

`aliyun-check` 读取 OSS 配置。要确认用户访问时收到的证书，可用 [OpenSSL](https://docs.openssl.org/3.0/man1/openssl-s_client/) 比较本地与公网证书的 SHA-256 指纹和有效期。替换示例域名和文件路径后执行。

```bash
domain=files.example.com
openssl x509 -in /live/cert/fullchain.pem -noout -dates -sha256 -fingerprint
openssl s_client -connect "$domain:443" -servername "$domain" \
  -verify_hostname "$domain" -verify_return_error </dev/null |
  openssl x509 -noout -dates -sha256 -fingerprint
```

直连 OSS 时两组指纹应一致。若域名前有 CDN、WAF 或负载均衡，先确认由哪一层终止 HTTPS。若握手或主机名校验报错，不能仅凭指纹判断服务正常。

## 雷池操作

1. 将 `BASE_SERVER_URL` 设为管理端地址，包含协议与端口，不带末尾的 `/` 和 API 路径。留空时使用 `https://127.0.0.1:9443`。v0.4 跳过管理端 TLS 证书校验，建议仅通过本机或可信管理网络连接。
2. 在雷池控制台创建有证书查询和更新权限的 Open API Token，将令牌值填入 `API_TOKEN`，不要填登录用户名。部分版本可从[通用设置中的控制台管理](https://rivers.chaitin.cn/discussion/cvrr9sj1s5rjh65rsscg)找到 API Token。
3. 在证书管理中打开目标证书。若页面未显示 ID，可打开浏览器开发者工具的网络面板，重新打开证书详情，从 `/api/open/cert/<数字ID>` 或证书列表响应中按域名核对 `id`。将数字填入 `CERT_ID`。留空默认使用 `1`，请确认目标后再运行。这里填写雷池证书 ID，不填站点 ID 或 CAS ID。
4. 配置两个本地文件路径，执行 `./update_safelne safeline`。工具更新已有证书记录，不会新建站点。完成后在雷池后台核对目标域名和有效期，并验证业务域名的公网证书。

**雷池仍保留 72 小时限制。** 按程序计算，剩余时间大于 72 小时会打印“证书还在有效期，暂不更新”并以非零状态退出。进入更新窗口后直接提交本地文件，不比较两张证书的生效时间，请提前确认文件已经续签。

如需同时更新两端，使用 `./update_safelne all`。OSS 返回错误后程序仍会尝试雷池流程，任一端的操作都不会回滚另一端。若两端证书或执行周期不同，建议分别运行。

## 定时执行

先手动核对配置和运行结果。可在本地证书续签成功后触发同步，或使用运行账户的 `crontab -e` 定时检查。以下示例需要 `flock`，每天 03:15 执行 OSS 同步。如需雷池任务，可另加第二行。按实际目录调整，确保运行账户可以读取证书并写入锁和日志文件。

```cron
15 3 * * * cd /opt/updateCert && flock -n .sync.lock ./update_safelne aliyun >> oss.log 2>&1
45 3 * * * cd /opt/updateCert && flock -n .sync.lock ./update_safelne safeline >> safeline.log 2>&1
```

两项任务共用锁，上一项未结束时下一项会跳过。不要再为同一目标同时安排 `all`。限制日志读取权限并定期轮转，雷池成功日志包含公开证书内容。

- **OSS** 同步、核对、预览或清理报错会返回非零状态。换证成功但清理失败也会报错，先用 `aliyun-check` 核对绑定。
- **雷池** 未到更新窗口会返回非零状态，而部分缺少配置的情况可能返回零。请结合日志、后台证书有效期和公网核验判断，不能只看退出码或“操作完成”。

## 故障排查

| 现象 | 排查方法 |
| --- | --- |
| 加载 `.env` 异常，或改了配置仍用旧值 | 用 `pwd` 确认运行目录，检查文件名、读取权限和同名环境变量。定时任务中先 `cd` |
| `Permission denied` 或 `Exec format error` | 分别检查程序执行权限和 `uname -m` 对应的安装包，重新核对 SHA-256 |
| OSS 域名未绑定或未启用 | 核对 Endpoint 地域、Bucket、纯域名和控制台域名状态。域名已绑定与证书已绑定是两项独立配置 |
| `AccessDenied` | 根据失败步骤核对 RAM 权限。能上传证书不代表能绑定、查询资源或删除证书 |
| 本地 PEM 解析失败、尚未生效或已过期 | 核对证书链顺序、系统时间及证书起止日期，确认私钥与域名证书匹配 |
| 已上传但“绑定未确认”、ID 为空或仍是旧证书 | 记录 `RequestId`、域名及预期 ID，稍后用 `aliyun-check` 核对。先查明实际绑定，避免连续重跑产生重复上传 |
| OSS 已启用新证书，公网仍显示旧证书 | 核对 DNS 指向及 CDN、WAF、负载均衡的 HTTPS 配置，比较公网指纹 |
| 提示无法确认当前 CAS 证书 ID | v0.4 清理要求完整 ID 为 `数字-cn-hangzhou`。其他格式会停止清理，请勿自行拼接 ID 删除记录 |
| 雷池获取列表或详情失败 | 核对管理端连通性、Token、证书数字 ID，以及当前版本是否支持 `/api/open/cert` 接口 |

反馈问题时请提供工具版本、子命令和脱敏后的报错。不要附上 `.env`、AccessKey、Token、私钥或完整请求头。

## 源码构建

项目使用 Go 1.23，`go.mod` 指定工具链 Go 1.23.8。以下示例在仓库根目录执行，构建当前平台程序。交叉编译 Linux ARM64 时，将示例中的 `amd64` 改为 `arm64`。

```bash
go test ./...
go vet ./...
go build -trimpath -o ./build/update_safelne .
./build/update_safelne --version
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ./build/update_safelne_linux_amd64 .
```
