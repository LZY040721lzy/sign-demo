# 报文转码 + 签名（纯 Go 实现）

目标：复刻 Java `GZIPOutputStream` 的行为，做到**逐字节一致**，让两端算出同一个 `signCode`。

## 流程

```
原始 JSON (UTF-8)
  → gzip 压缩（对标 Java GZIPOutputStream，level 6）
  → 小写 hex 字符串        ← 这就是 hexBody
  → hexBody 的字符串字节 + customerKey(hex 解码后 16 字节)
  → MD5（普通 MD5，不是 HMAC）
  → 小写 32 位            ← 这就是 signCode
```

## 三个关键设计

### 1. 不依赖任何动态库，纯 Go

deflate 段是自己实现的（`deflate_pure.go`），照 zlib 的 `deflate.c` / `trees.c` 移植：
哈希链、一步延迟匹配、`TOO_FAR=4096`、level 6 参数、Huffman 建树与码长溢出修正、
每 16383 个符号切一个块，全部按 zlib 的算法走。

因此：不需要 `zlib1.dll`，不需要 cgo，Windows / Linux / macOS 输出完全一致。
只要装了 Go，任何机器上 `go test` 都能跑出同一个签名。

### 2. OS 字节可切换（JDK 8 与 JDK 17/22 的差异）

gzip 头第 9 个字节是 OS 字段，这个字节要参与签名：

| 对端 JDK | OS 字节 | hexBody 头 20 个字符 |
|---|---|---|
| JDK 8 及更早 | `0x00` | `1f8b0800000000000000` |
| JDK 17 / 22 | `0xff` | `1f8b08000000000000ff` |

同一份报文的 deflate 段完全相同，只差这一个字节，`signCode` 却完全不同：

- JDK 22：`fcb1cbf3127e2ee1724519322eaa83cf`
- JDK 8 ：`de768d5ccddb8baeaeb7f0523e8604d6`

用法：

```go
HexBody(body)              // 用全局默认（默认 JDK22 的 0xff）
HexBodyOS(body, OSJava8)   // 显式指定 JDK8 口径
SetGzipOSByte(OSJava8)     // 改全局默认
```

**上线前必须确认服务端实际用的 JDK 版本**。写错这一个字节，签名永远验不过，而且现象只是"接口一直返回验签失败"，很难查到根因。

### 3. 不用 Go 标准库的原因

Go 的 `compress/gzip` 与 zlib 是两套实现，同一份数据压出来的字节不同：

- 99 字节示例报文：Java 压出 81 字节；Go 标准库在低级别走 stored（未压缩）块，长度翻倍
- 标准库自己的输出还不稳定：同一份代码，Windows 上是 248 个 hex 字符，Linux 上是 172 个

`hexbody_std.go` 保留标准库实现只为做对照，测试里 `TestHexBodyStdDiverges` 专门证明这条路走不通。

## 文件说明

| 文件 | 作用 |
|---|---|
| `transcode.go` | 主流程：`Generate` / `SignCode` 入口、key 长度校验 |
| `hexbody.go` | gzip 封装：拼头尾、OS 字节切换、输入上限 |
| `deflate_pure.go` | 纯 Go 的 deflate 编码器（zlib level 6 兼容） |
| `hexbody_std.go` | 标准库对照实现，仅供测试对比，生产不走这里 |
| `transcode_test.go` | 16 个测试用例，含 Java 黄金值对拍 |
| `main.go` | 运行示例，打印实现信息、hexBody、signCode |
| `testdata/` | 空 body、长报文（1.38 MB）的输入与期望输出 |
| `.vscode/tasks.json` | 编辑器任务：跑测试、跑示例 |
| `运行测试.ps1` | 一键跑全部测试 |

## 运行

```powershell
# 跑测试
go test -count=1 -v ./...

# 看签名
go run .
```

依赖：只要 Go 1.21+，无其他依赖。

## 验证

- **黄金值对拍**：99 字节示例报文 → hexBody 162 字符、`signCode=fcb1cbf3127e2ee1724519322eaa83cf`，与 Java 输出一致
- **长报文对拍**：1.38 MB 报文 → gzip 71359 字节，hexBody 与 signCode 与 Java 一致（多块 + 动态 Huffman）
- **跨系统实测**：Windows 与 Linux 上 16 项测试全过，输出逐字节相同
- **OS 字节双口径**：JDK 8 与 JDK 22 只差一个字节，两个签名都能算出来
- **反向断言**：一旦换成标准库实现，测试立刻失败
- **边界覆盖**：空 body、1.38 MB 长报文、非法 key、超限输入
- **往返验证**：gzip 能被标准库解压回原文，覆盖中文、二进制、高重复内容
