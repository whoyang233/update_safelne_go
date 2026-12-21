package main

import (
	"fmt"
	"github.com/joho/godotenv"
	"os"
	"whoyang.cn/update_cert/client/aliyun"
	"whoyang.cn/update_cert/client/safeline"
)

const version = "v0.4"

func main() {

	args := os.Args[1:]
	var updateType = ""
	if len(args) != 0 {
		updateType = args[0]
	}

	if updateType == "--version" {
		fmt.Println(version)
		return
	}

	if updateType == "help" {
		fmt.Println("====================================")
		fmt.Println("证书同步工具", version)
		fmt.Println("====================================")
		fmt.Println("")
		fmt.Println("")
		fmt.Println("all：同步 OSS 和长亭雷池证书，并自动清理 CAS 证书")
		fmt.Println("aliyun：同步 OSS 证书并清理无引用的旧证书和副本")
		fmt.Println("aliyun-cleanup-preview：只读预览将清理的 CAS 证书")
		fmt.Println("aliyun-check [证书ID]：只读查询 OSS 当前证书，可指定完整证书 ID 进行核对")
		fmt.Println("safeline：更新长亭雷池证书")
		fmt.Println("--version：查看工具版本")
		fmt.Println("不填写参数时默认更新长亭雷池证书")
		return
	} else {
		useOSS := updateType == "all" || updateType == "aliyun" || updateType == "aliyun-check" || updateType == "aliyun-cleanup-preview"
		if err := godotenv.Load(".env"); err != nil {
			fmt.Println("加载.env文件异常：", err)
			if useOSS {
				os.Exit(1)
			}
			return
		}
		var ossErr error
		if useOSS {
			access := aliyun.AccessConfig{
				KeyId:  os.Getenv("ALIYUN_ACCESS_KEY_ID"),
				Secret: os.Getenv("ALIYUN_ACCESS_SECRET"),
			}
			config := aliyun.OssConfig{
				Endpoint:   os.Getenv("ALIYUN_OSS_Endpoint"),
				BucketName: os.Getenv("ALIYUN_OSS_BUCKET_NAME"),
				Domain:     os.Getenv("ALIYUN_OSS_DOMAIN"),
			}
			if updateType == "aliyun-cleanup-preview" {
				if err := aliyun.PreviewCleanup(access, config); err != nil {
					fmt.Fprintln(os.Stderr, "CAS 证书清理预览失败：", err)
					os.Exit(1)
				}
				return
			}
			if updateType == "aliyun-check" {
				var expected string
				if len(args) > 1 {
					expected = args[1]
				}
				if err := aliyun.CheckBinding(access, config, expected); err != nil {
					fmt.Fprintln(os.Stderr, "阿里云 OSS 证书核对失败：", err)
					os.Exit(1)
				}
				return
			}
			ossErr = aliyun.Run(access, config, aliyun.CertConfig{
				CrtPath: os.Getenv("CERT_CRT_PATH"),
				KeyPath: os.Getenv("CERT_KEY_PATH"),
			}, version)

			if ossErr != nil {
				fmt.Fprintln(os.Stderr, "阿里云 OSS 证书任务失败：", ossErr)
			}
		}

		if updateType == "" || updateType == "all" || updateType == "safeline" {
			safeline.Run(safeline.ServerConfig{
				Url:      os.Getenv("BASE_SERVER_URL"),
				ApiToken: os.Getenv("API_TOKEN"),
				CertId:   os.Getenv("CERT_ID"),
			}, false, version)

			fmt.Println("")
			fmt.Println("长亭雷池证书更新操作完成")
			fmt.Println("")
		}

		if ossErr != nil {
			os.Exit(1)
		}
	}

}
