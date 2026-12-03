package main

import (
	"fmt"
	"log"
	"os"
)

func main() {
	// 打印当前实现和 OS 字节，签名对不上时一眼能看出是不是口径选错了。
	fmt.Fprintf(os.Stderr, "实现: %s\n\n", BackendInfo())

	hexBody, signCode, err := Generate(SampleRequestBody, DefaultCustomerKey)
	if err != nil {
		log.Fatalf("生成失败: %v", err)
	}

	fmt.Println("hexBody  =", hexBody)
	fmt.Println("signCode =", signCode)
	fmt.Println()
	if signCode == "fcb1cbf3127e2ee1724519322eaa83cf" {
		fmt.Println("✅ 与 Java 基线一致（JDK 22 口径）")
	} else {
		fmt.Println("❌ 与 Java 基线不一致")
	}
}
