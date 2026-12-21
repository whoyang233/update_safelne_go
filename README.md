# 证书更新工具
## 说明

    1、更新长亭雷池WAF证书
    2、更新阿里云 OSS 域名绑定证书


## 支持服务器
    目前只编译了 linux 的版本，其他版本可以下载编译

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
- 续期时，程序上传证书到 CAS，使用 OSS 当前的完整证书 ID 直接替换绑定，保留旧证书。若有人同时改了绑定，程序会报告冲突。
- 绑定请求成功后，程序记录 OSS 的 `RequestId` 并立即回查。若未读到目标证书或证书还未启用，依次等待 2、4、8、16、30 秒再查。期间只查询，不重复上传或绑定。查询报错时直接返回错误。
- 只有证书 ID 与新证书一致且状态为 `Enabled` 才报告绑定成功。未确认时返回非零退出码，可先使用下面的只读命令核对。若已手动换证，当前 ID 可能与上次同步日志中的 ID 不同。
- RAM 用户需要 CAS 上传和查询权限，以及 OSS 的 [ListCname](https://help.aliyun.com/zh/oss/developer-reference/listcname) 和 [PutCname 及关联证书权限](https://help.aliyun.com/zh/oss/developer-reference/putcname)。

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
./update_safelne

====================================
                证书同步工具
====================================

all：更新同步阿里云OSS证书和长亭雷池证书
aliyun：更新同步阿里云 OSS 证书
aliyun-check [证书ID]：只读核对 OSS 域名绑定证书
safeline：更新长亭雷池证书
不填写默认执行长亭雷池更新的更新操作

```
