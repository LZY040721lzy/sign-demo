package main

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"fmt"
	"time"
)

// HexBodyStd 是对照实现：整条链路交给 Go 标准库 compress/gzip，不能用于线上签名。
//
// 它的压缩是 Go 的 flate，Java 用的是 zlib，两套算法输出必然不同。对题目那份 99 字节报文实测：
//
//	Java（zlib level 6）      deflate 63 字节，gzip 81 字节
//	Go 标准库 level<=6        走 stored 未压缩块，deflate 105 字节，开头 00 63 00 9c ff
//	Go 标准库 level 7~9       deflate 65 字节，尾部匹配方式不同
//	zlib1.dll compress2(6)    deflate 63 字节，与 Java 完全一致 ✅
//
// 保留它只为在测试里做直观对照，证明「标准库这条路走不通」。
func HexBodyStd(requestBody string) (string, error) {
	if len(requestBody) > maxInputBytes {
		return "", fmt.Errorf("报文长度 %d 字节超过上限 %d 字节", len(requestBody), maxInputBytes)
	}

	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return "", fmt.Errorf("创建 gzip 写入器失败: %w", err)
	}

	// 头字段对齐：ModTime 零值表示不写时间戳；OS 保持默认 255(unknown)，与 Java 一致。
	zw.Header.ModTime = time.Time{}
	zw.Header.Name = ""
	zw.Header.Comment = ""
	zw.Header.Extra = nil

	if _, err := zw.Write([]byte(requestBody)); err != nil {
		_ = zw.Close()
		return "", fmt.Errorf("写入 gzip 失败: %w", err)
	}
	// Close 写 CRC32 和 ISIZE，对应 Java 的 out.finish()。
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("关闭 gzip 失败: %w", err)
	}

	return hex.EncodeToString(buf.Bytes()), nil
}
