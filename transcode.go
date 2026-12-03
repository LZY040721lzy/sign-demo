package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
)

// SampleRequestBody 与题目 Java 的 requestBody 逐字符一致：\n 换行、每层 2 空格缩进、末尾无换行。
// 多一个空格或一个换行，gzip 结果就全变、签名跟着错，别用编辑器重新格式化这个常量。
const SampleRequestBody = "{\n" +
	"  \"agentCode\": \"HKAD\",\n" +
	"  \"agentIDs\": \"HKAD\",\n" +
	"  \"airlineCode\": \"GA\",\n" +
	"  \"limit\": 2,\n" +
	"  \"offset\": 2\n" +
	"}"

// DefaultCustomerKey 题目给定的 customerKey：32 位十六进制 = 16 字节。
const DefaultCustomerKey = "98dad497159e901b45c020d30bff9baf"

// CustomerKeyBytes 协议要求的 key 二进制长度。
const CustomerKeyBytes = 16

// SignCode 生成 signCode。
//
// 算法是普通 MD5(hexBody 字符串字节 ‖ customerKey 解码后的 16 字节)，不是 HMAC，
// 与官方 createSignCode(text, key, "MD5") 等价：数据在前、key 在后，拼接后算一次 MD5。
// 四个易错点：
//  1. 参与摘要的是 hexBody 这串字符本身（ASCII 字节），不是 gzip 压缩后的二进制；
//  2. key 必须先 hex 解码成 16 字节，不能直接拿字符串字节拼；
//  3. 顺序固定 hexBody 在前、key 在后；
//  4. 输出小写 32 位。
func SignCode(hexBody string, customerKey string) (string, error) {
	keyBytes, err := hex.DecodeString(customerKey)
	if err != nil {
		return "", fmt.Errorf("customerKey 不是合法十六进制（长度须为偶数、字符限 0-9a-fA-F）: %w", err)
	}
	// 长度不对直接报错，不能继续签出一个服务端永远校验不过的值。
	if len(keyBytes) != CustomerKeyBytes {
		return "", fmt.Errorf("customerKey 解码后应为 %d 字节，实际 %d 字节（原文 %d 个字符）",
			CustomerKeyBytes, len(keyBytes), len(customerKey))
	}

	h := md5.New()
	if _, err := h.Write([]byte(hexBody)); err != nil {
		return "", fmt.Errorf("写入 hexBody 到摘要器失败: %w", err)
	}
	if _, err := h.Write(keyBytes); err != nil {
		return "", fmt.Errorf("写入 customerKey 到摘要器失败: %w", err)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// Generate 一次算出 hexBody 和 signCode。
// 允许空报文（与 Java 一致，空 body 产出 20 字节 gzip）；业务上禁止空 body 就在上层拦。
func Generate(requestBody, customerKey string) (hexBody string, signCode string, err error) {
	hexBody, err = HexBody(requestBody)
	if err != nil {
		return "", "", err
	}
	signCode, err = SignCode(hexBody, customerKey)
	if err != nil {
		return "", "", err
	}
	return hexBody, signCode, nil
}
