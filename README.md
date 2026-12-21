# 证书更新工具
## 说明

    1、更新长亭雷池WAF证书
    2、更新阿里云 OSS 域名绑定证书


## 下载与校验

在 [v0.4 发布页](https://github.com/whoyang233/update_safelne_go/releases/tag/v0.4) 下载 `SHA256SUMS` 和对应的 Linux 程序。运行 `uname -m`，`x86_64` 选择 `update_safelne_linux_amd64_0.4`，`aarch64` 选择 `update_safelne_linux_arm64_0.4`。

在空目录中校验下载的文件。以下以 AMD64 为例，ARM64 请替换文件名。

```shell
sha256sum --ignore-missing -c SHA256SUMS &&
  install -m 755 update_safelne_linux_amd64_0.4 ./update_safelne &&
  ./update_safelne --version
```

**升级提醒**　`aliyun` 和 `all` 默认自动清理 CAS 证书。首次升级建议先在原配置目录执行 `./update_safelne aliyun-cleanup-preview`，核对待删除的证书和新增权限。

#### 在指定目录创建.env文件
```shell
#服务器IP地址
BASE_SERVER_URL=https://127.0.0.1:9443
#长亭雷池WAF用户名
API_TOKEN=
#证书的 ID，可以通过页面开发者工具查看
CERT_ID=1


#阿里云 RAM 用户 AccessKeyId
ALIYUN_ACCESS_KEY_ID=
#阿里云 RAM 用户 AccessKeySecret
ALIYUN_ACCESS_SECRET=

#阿里云 OSS 配置项服务地址 
#详情参考：https://api.aliyun.com/product/Oss
ALIYUN_OSS_Endpoint=https://oss-cn-zhangjiakou.aliyuncs.com
#阿里云 OSS Bucket名称
ALIYUN_OSS_BUCKET_NAME=
#阿里云 OSS 配置项绑定域名 
ALIYUN_OSS_DOMAIN=


#新的证书路径
CERT_CRT_PATH=/live/cert/certificate.crt
#新的证书私钥路径
CERT_KEY_PATH=/live/cert/private.pem
```
#### 更新 OSS 域名证书

先在 Bucket 的域名管理里绑定自定义域名。将 `ALIYUN_OSS_DOMAIN` 设为该域名（不带协议和路径），证书链和私钥使用 PEM 文件。在包含 `.env` 的目录执行：

```shell
./update_safelne aliyun
```

- 域名没有证书时首次绑定。已有证书时，比较本地域名证书的生效时间（`NotBefore`）和 OSS 返回的 `ValidStartDate`。本地生效时间更晚就立即同步，不等旧证书临近到期。相同或更早时跳过，不上传证书。
- PEM 证书链的第一张应为域名证书。程序上传完整证书链，拒绝绑定尚未生效或已过期的证书。
- 续期时，程序先上传证书到 CAS，使用 OSS 当前的完整证书 ID 直接替换绑定。确认新证书启用后才开始清理。若有人同时改了绑定，程序会报告冲突。
- 绑定请求成功后，程序记录 OSS 的 `RequestId` 并立即回查。若未读到目标证书或证书还未启用，依次等待 2、4、8、16、30 秒再查。期间只查询，不重复上传或绑定。查询报错时直接返回错误。
- 只有证书 ID 与新证书一致且状态为 `Enabled` 才报告绑定成功。未确认时返回非零退出码，可先使用下面的只读命令核对。若已手动换证，当前 ID 可能与上次同步日志中的 ID 不同。
- RAM 用户需要 CAS 上传和查询权限，以及 OSS 的 [ListCname](https://help.aliyun.com/zh/oss/developer-reference/listcname) 和 [PutCname 及关联证书权限](https://help.aliyun.com/zh/oss/developer-reference/putcname)。

#### 自动清理 CAS 证书

从 v0.4 开始，`aliyun` 和 `all` 在确认新证书已启用后自动清理。当前绑定已启用、本地证书没有更新时也会清理。**清理会永久删除符合条件的 CAS 记录**，不会删除本地证书文件、解绑域名或吊销证书。上传、绑定或回查失败时不清理。

可先在包含 `.env` 的目录预览。预览依据当前绑定执行相同的检查，不上传、不绑定、不删除。

```shell
./update_safelne aliyun-cleanup-preview
```

- 范围限于当前域名的上传证书。新版名称含 `safelne-` 前缀、Bucket 与域名的摘要及时间戳。旧版没有独立标记，按完整域名加下划线及 12 或 14 位时间戳识别，并核对证书 SAN。其他工具或手动上传的证书若也使用相同命名规则，可能被识别为旧版记录。
- 仅清理已过期的证书、生效时间早于当前绑定的旧证书，以及与当前证书 SHA-256 指纹相同的副本。保留正在使用的证书、更新的待用证书，以及生效时间相同但指纹不同的证书。
- 删除前逐条查询 CAS 云资源引用，重新检查当前 Bucket 全部域名的绑定。查询失败或当前绑定变化时停止清理，已完成的换证不回滚。CAS 只能反映可见的云资源，无法判断未同步的资源或外部部署。
- 除原有权限外，预览和自动清理需要 [yundun-cert:ListUserCertificateOrder](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-listusercertificateorder) 和 [yundun-cert:ListCloudResources](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-listcloudresources)。实际删除还需要 [yundun-cert:DeleteUserCertificate](https://help.aliyun.com/zh/ssl-certificate/developer-reference/api-cas-2020-04-07-deleteusercertificate)。

#### 只读核对 OSS 绑定

在包含 `.env` 的目录执行。只需要 OSS 连接配置和查询域名列表的权限，无需证书文件或私钥。

```shell
./update_safelne aliyun-check
# 如需核对指定证书，用实际的完整证书 ID 替换示例值
./update_safelne aliyun-check 123456-cn-hangzhou
```

此命令仅查询一次 OSS，不会修改绑定。指定 ID 时，若实际 ID 不一致则返回非零退出码。

#### 其他命令
```shell
./update_safelne help

====================================
证书同步工具 v0.4
====================================

all：同步 OSS 和长亭雷池证书，并自动清理 CAS 证书
aliyun：同步 OSS 证书并自动清理 CAS 证书
aliyun-cleanup-preview：只读预览将清理的 CAS 证书
aliyun-check [证书ID]：只读核对 OSS 域名绑定证书
safeline：更新长亭雷池证书
--version：查看工具版本
不填写参数时默认更新长亭雷池证书

```
