package main

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"sync"
)

// 纯 Go 的 gzip 封装：deflate 段由 deflate_pure.go 生成，这里只负责拼头和尾。
// 不依赖任何动态库、不需要 cgo，Windows / Linux / macOS 输出完全一致。

// gzip 头的 OS 字段跟随 JDK 版本变化，而这个字节是要参与签名的：
// 同一份报文，JDK 8 和 JDK 22 算出来的 hexBody 只差这一个字节，signCode 却完全不同。
// 所以它不能写死，必须按对端实际使用的 JDK 选择。
const (
	OSJava8  byte = 0x00 // JDK 8 及更早版本
	OSJava17 byte = 0xff // JDK 17 / 22 实测值，255 = unknown
)

var (
	osMu       sync.RWMutex
	gzipOSByte byte = OSJava17
)

// maxInputBytes 单次压缩允许的最大输入（1 GiB）。
var maxInputBytes = 1 << 30

// MaxInputBytes 返回当前输入上限。
func MaxInputBytes() int { return maxInputBytes }

// SetGzipOSByte 设置 gzip 头的 OS 字节，取值只有 OSJava8 / OSJava17 两种实际场景。
func SetGzipOSByte(v byte) error {
	if v != OSJava8 && v != OSJava17 {
		return fmt.Errorf("不支持的 OS 字节 0x%02x：JDK 8 用 0x00，JDK 17/22 用 0xff", v)
	}
	osMu.Lock()
	gzipOSByte = v
	osMu.Unlock()
	return nil
}

// CurrentGzipOSByte 返回当前生效的 OS 字节。
func CurrentGzipOSByte() byte {
	osMu.RLock()
	defer osMu.RUnlock()
	return gzipOSByte
}

// BackendInfo 说明当前压缩实现，替代原来的 DLL 路径/版本/哈希三元组。
func BackendInfo() string {
	return "pure-go deflate (zlib level 6 compatible), no external DLL, OS byte 0x" +
		fmt.Sprintf("%02x", CurrentGzipOSByte())
}

// HexBody 用当前默认 OS 字节生成 hexBody。
func HexBody(requestBody string) (string, error) {
	return HexBodyOS(requestBody, CurrentGzipOSByte())
}

// HexBodyOS 指定 OS 字节生成 hexBody，用于同时对接不同 JDK 版本的服务端。
func HexBodyOS(requestBody string, osByte byte) (string, error) {
	body := []byte(requestBody)
	if len(body) > maxInputBytes {
		return "", fmt.Errorf("报文长度 %d 字节超过上限 %d 字节", len(body), maxInputBytes)
	}

	raw := deflateLevel6(body)

	out := make([]byte, 0, 10+len(raw)+8)
	out = append(out,
		0x1f, 0x8b, // ID1/ID2
		0x08,                   // CM=8 deflate
		0x00,                   // FLG=0
		0x00, 0x00, 0x00, 0x00, // MTIME=0：Java 写死 0，不写时间
		0x00, // XFL=0
		osByte,
	)
	out = append(out, raw...)

	// 尾 8 字节：CRC32(原文, 小端) + ISIZE(原文长度, 小端)。
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], crc32.ChecksumIEEE(body))
	out = append(out, tmp[:]...)
	binary.LittleEndian.PutUint32(tmp[:], uint32(len(body)))
	out = append(out, tmp[:]...)

	return hex.EncodeToString(out), nil
}
