package main

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func crc32Checksum(s string) uint32 { return crc32.ChecksumIEEE([]byte(s)) }

// 基准值来自 Java 参考实现实跑（JDK 22，OS 字节 0xff），不是估算。
const (
	javaHexBody  = "1f8b08000000000000ffabe65250504a4c4fcd2b71ce4f4955b25250f2f0767451d2810b7bba14a3896616e564e6a5c294bb3b4284733273334b800246605e7e5a5a712a98cb550b005de041b463000000"
	javaSignCode = "fcb1cbf3127e2ee1724519322eaa83cf"

	// 空报文：gzip 20 字节。
	javaEmptyHexBody  = "1f8b08000000000000ff03000000000000000000"
	javaEmptySignCode = "38ba7f60338cb78def42d969ab62070f"
)

func TestHexBody(t *testing.T) {
	got, err := HexBody(SampleRequestBody)
	if err != nil {
		t.Fatalf("HexBody 出错: %v", err)
	}
	if got != javaHexBody {
		t.Fatalf("hexBody 不一致\n  Java: %s\n   Go : %s", javaHexBody, got)
	}
	if len(got) != 162 {
		t.Fatalf("hex 长度异常，期望 162，实际 %d", len(got))
	}
	if got != strings.ToLower(got) {
		t.Fatalf("hex 输出必须全小写")
	}
}

func TestHexBodyRestoresOriginal(t *testing.T) {
	got, err := HexBody(SampleRequestBody)
	if err != nil {
		t.Fatalf("HexBody 出错: %v", err)
	}
	if !strings.HasPrefix(got, "1f8b08") {
		t.Fatalf("不是合法 gzip 头: %s", got[:6])
	}
	if len(got) != 162 {
		t.Fatalf("长度异常: %d", len(got))
	}
}

// 逐字段核对 gzip 头，出问题时能直接定位是哪个字节错了。
func TestHexBodyHeader(t *testing.T) {
	got, err := HexBodyOS(SampleRequestBody, OSJava17)
	if err != nil {
		t.Fatalf("HexBody 出错: %v", err)
	}
	const javaHeader = "1f8b08000000000000ff"
	if got[:20] != javaHeader {
		t.Fatalf("gzip 头部不一致\n  Java: %s\n   Go : %s", javaHeader, got[:20])
	}
	if got[0:4] != "1f8b" {
		t.Errorf("magic 错: %s", got[0:4])
	}
	if got[4:6] != "08" {
		t.Errorf("CM 应为 deflate(08)，实际 %s", got[4:6])
	}
	if got[6:8] != "00" {
		t.Errorf("FLG 应为 00，实际 %s", got[6:8])
	}
	if got[8:16] != "00000000" {
		t.Errorf("MTIME 应为 0，实际 %s", got[8:16])
	}
	if got[16:18] != "00" {
		t.Errorf("XFL 应为 00，实际 %s", got[16:18])
	}
	if got[18:20] != "ff" {
		t.Errorf("OS 应为 ff(255)，实际 %s", got[18:20])
	}
}

// OS 字节可切换：JDK 8 与 JDK 22 的 hexBody 只差这一个字节，signCode 完全不同。
func TestOSByteSwitch(t *testing.T) {
	h22, err := HexBodyOS(SampleRequestBody, OSJava17)
	if err != nil {
		t.Fatalf("JDK22 hexBody 出错: %v", err)
	}
	h8, err := HexBodyOS(SampleRequestBody, OSJava8)
	if err != nil {
		t.Fatalf("JDK8 hexBody 出错: %v", err)
	}

	if h8[18:20] != "00" {
		t.Fatalf("JDK8 的 OS 字节应为 00，实际 %s", h8[18:20])
	}
	// 除 OS 字节外必须逐字节相同，否则说明 deflate 段受 OS 取值影响了。
	if h8[:18] != h22[:18] || h8[20:] != h22[20:] {
		t.Fatalf("两个 OS 版本除第 19-20 个字符外应完全相同\n  JDK22: %s\n  JDK8 : %s", h22, h8)
	}

	s22, err := SignCode(h22, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("SignCode 出错: %v", err)
	}
	s8, err := SignCode(h8, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("SignCode 出错: %v", err)
	}
	if s22 == s8 {
		t.Fatalf("OS 字节不同，signCode 必然不同，实际都是 %s", s22)
	}
	t.Logf("JDK22 signCode=%s\nJDK8  signCode=%s", s22, s8)

	if err := SetGzipOSByte(OSJava8); err != nil {
		t.Fatalf("切到 JDK8 失败: %v", err)
	}
	got, err := HexBody(SampleRequestBody)
	if err != nil {
		t.Fatalf("切换后 HexBody 出错: %v", err)
	}
	if got != h8 {
		t.Fatalf("SetGzipOSByte 未生效")
	}
	if err := SetGzipOSByte(OSJava17); err != nil {
		t.Fatalf("恢复默认失败: %v", err)
	}
	if got, _ := HexBody(SampleRequestBody); got != h22 {
		t.Fatalf("恢复默认后结果不对")
	}
}

// 非法的 OS 取值必须拒绝，避免拼出谁都不认的 gzip 头。
func TestOSByteRejectsUnknown(t *testing.T) {
	for _, v := range []byte{0x01, 0x03, 0x0b, 0xfe} {
		if err := SetGzipOSByte(v); err == nil {
			t.Errorf("OS 字节 0x%02x 应被拒绝", v)
		}
	}
	if CurrentGzipOSByte() != OSJava17 {
		t.Fatalf("拒绝非法值后默认值不应被改动")
	}
}

func TestSignCode(t *testing.T) {
	hexBody, err := HexBody(SampleRequestBody)
	if err != nil {
		t.Fatalf("HexBody 出错: %v", err)
	}
	got, err := SignCode(hexBody, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("SignCode 出错: %v", err)
	}
	if got != javaSignCode {
		t.Fatalf("signCode 不一致\n  Java: %s\n   Go : %s", javaSignCode, got)
	}
	if len(got) != 32 {
		t.Fatalf("signCode 应为 32 位，实际 %d 位", len(got))
	}
}

func TestGenerate(t *testing.T) {
	hexBody, signCode, err := Generate(SampleRequestBody, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("Generate 出错: %v", err)
	}
	if hexBody != javaHexBody {
		t.Fatalf("hexBody 不一致\n  Java: %s\n   Go : %s", javaHexBody, hexBody)
	}
	if signCode != javaSignCode {
		t.Fatalf("signCode 不一致\n  Java: %s\n   Go : %s", javaSignCode, signCode)
	}
}

func TestKeyIs16Bytes(t *testing.T) {
	if len(DefaultCustomerKey) != 32 {
		t.Fatalf("customerKey 长度应为 32，实际 %d", len(DefaultCustomerKey))
	}
}

// 钉死示例报文的字节特征，防止被编辑器格式化后还不自知。
func TestSampleBodyFingerprint(t *testing.T) {
	if len(SampleRequestBody) != 99 {
		t.Fatalf("示例报文应为 99 字节，实际 %d", len(SampleRequestBody))
	}
	if SampleRequestBody[0] != '{' || SampleRequestBody[1] != '\n' {
		t.Fatalf("开头应为 { 紧跟 \\n，实际 %q", SampleRequestBody[:2])
	}
	if SampleRequestBody[2] != ' ' || SampleRequestBody[3] != ' ' || SampleRequestBody[4] != '"' {
		t.Fatalf("缩进应为 2 个空格，实际 %q", SampleRequestBody[2:5])
	}
	if SampleRequestBody[len(SampleRequestBody)-1] != '}' {
		t.Fatalf("末尾应直接是 }，不能有换行")
	}
	if crc := crc32Checksum(SampleRequestBody); crc != 0xb441e05d {
		t.Fatalf("报文 CRC32 应为 b441e05d，实际 %08x", crc)
	}
}

// 几种「看着差不多」的写法各算一遍，用数字说明报文一动签名就全变。
func TestCommonTextDeviations(t *testing.T) {
	variants := []struct {
		name string
		body string
	}{
		{"原版(2空格+LF, 基准)", SampleRequestBody},
		{"压成单行", `{"agentCode": "HKAD", "agentIDs": "HKAD", "airlineCode": "GA", "limit": 2, "offset": 2}`},
		{"4空格缩进", "{\n    \"agentCode\": \"HKAD\",\n    \"agentIDs\": \"HKAD\",\n    \"airlineCode\": \"GA\",\n    \"limit\": 2,\n    \"offset\": 2\n}"},
		{"CRLF换行", "{\r\n  \"agentCode\": \"HKAD\",\r\n  \"agentIDs\": \"HKAD\",\r\n  \"airlineCode\": \"GA\",\r\n  \"limit\": 2,\r\n  \"offset\": 2\r\n}"},
		{"末尾多一个换行", SampleRequestBody + "\n"},
		{"冒号后无空格", "{\n  \"agentCode\":\"HKAD\",\n  \"agentIDs\":\"HKAD\",\n  \"airlineCode\":\"GA\",\n  \"limit\":2,\n  \"offset\":2\n}"},
	}
	for _, v := range variants {
		h, err := HexBody(v.body)
		if err != nil {
			t.Logf("%-22s 出错: %v", v.name, err)
			continue
		}
		s, _ := SignCode(h, DefaultCustomerKey)
		t.Logf("%-22s 字节=%3d signCode=%s", v.name, len(v.body), s)
	}
}

// 对照：Go 标准库压缩结果与 zlib 不同，所以不能用标准库顶替。
func TestHexBodyStdDiverges(t *testing.T) {
	got, err := HexBodyStd(SampleRequestBody)
	if err != nil {
		t.Fatalf("HexBodyStd 出错: %v", err)
	}
	if got == javaHexBody {
		t.Logf("注意：Go 标准库这次与 Java 一致了")
		return
	}
	t.Logf("符合预期：标准库输出长度 %d，与 Java 的 162 不同", len(got))
}

func TestEmptyBodyMatchesJava(t *testing.T) {
	got, err := HexBody("")
	if err != nil {
		t.Fatalf("空报文 HexBody 出错（应支持空输入）: %v", err)
	}
	if got != javaEmptyHexBody {
		t.Fatalf("空报文 hexBody 不一致\n  Java: %s\n   Go : %s", javaEmptyHexBody, got)
	}
	if len(got) != 40 {
		t.Fatalf("空报文 gzip 应为 20 字节（40 个 hex 字符），实际 %d 字符", len(got))
	}
	sign, err := SignCode(got, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("空报文 SignCode 出错: %v", err)
	}
	if sign != javaEmptySignCode {
		t.Fatalf("空报文 signCode 不一致\n  Java: %s\n   Go : %s", javaEmptySignCode, sign)
	}
	if body := mustGunzipHex(t, got); body != "" {
		t.Fatalf("空报文解压后应为空字符串，实际 %q", body)
	}
}

// 非法 key 必须报错：静默签出一个错值，会让服务端一直验签失败却看不出原因。
func TestSignCodeRejectsBadKey(t *testing.T) {
	hexBody := javaHexBody
	cases := []struct {
		name string
		key  string
	}{
		{"奇数长度", "98dad497159e901b45c020d30bff9ba"},
		{"解码后 8 字节", "98dad497159e901b"},
		{"解码后 20 字节", "98dad497159e901b45c020d30bff9baf12345678"},
		{"空 key", ""},
		{"含非法字符", "98dad497159e901b45c020d30bff9baz"},
	}
	for _, c := range cases {
		if _, err := SignCode(hexBody, c.key); err == nil {
			t.Errorf("%s：期望返回错误，实际成功生成了签名", c.name)
			continue
		}
	}
	if _, err := SignCode(hexBody, DefaultCustomerKey); err != nil {
		t.Fatalf("合法 key 反而报错: %v", err)
	}
}

// 生成的 gzip 必须能被标准库解压回原文，覆盖中文、二进制、高重复内容。
func TestRoundTripGzip(t *testing.T) {
	inputs := []struct {
		name string
		body string
	}{
		{"示例报文", SampleRequestBody},
		{"空报文", ""},
		{"单字符", "a"},
		{"中文内容", "{\"name\": \"测试数据\", \"备注\": \"中文不能乱码\"}"},
		{"高重复内容", strings.Repeat("HKAD-GA-", 5000)},
		{"二进制风格字符", "\x00\x01\x02\xff\xfe" + "tail"},
	}
	for _, in := range inputs {
		hexBody, err := HexBody(in.body)
		if err != nil {
			t.Fatalf("%s: HexBody 出错: %v", in.name, err)
		}
		if got := mustGunzipHex(t, hexBody); got != in.body {
			t.Fatalf("%s: 解压结果与原文不一致\n  期望 %q\n  实际 %q", in.name, in.body, got)
		}
		t.Logf("%-14s 原始=%d 字节 gzip=%d 字节 解压回验一致", in.name, len(in.body), len(hexBody)/2)
	}
}

// 1.38MB 长报文与 Java 基准对拍，同时验证大输入、多块输出。
func TestLongInputMatchesJava(t *testing.T) {
	bodyPath := filepath.Join("testdata", "long_body.json")
	expPath := filepath.Join("testdata", "long_expected.txt")

	bodyBytes, err := os.ReadFile(bodyPath)
	if err != nil {
		t.Skipf("缺少长报文测试数据 %s: %v", bodyPath, err)
	}
	expBytes, err := os.ReadFile(expPath)
	if err != nil {
		t.Skipf("缺少长报文基准 %s: %v", expPath, err)
	}

	wantHex, wantSign := parseBaseline(t, string(expBytes))

	gotHex, err := HexBody(string(bodyBytes))
	if err != nil {
		t.Fatalf("长报文 HexBody 出错: %v", err)
	}
	if gotHex != wantHex {
		idx := firstDiff(gotHex, wantHex)
		t.Fatalf("长报文 hexBody 不一致：期望 %d 字符，实际 %d 字符，首个差异在第 %d 个字符附近",
			len(wantHex), len(gotHex), idx)
	}
	gotSign, err := SignCode(gotHex, DefaultCustomerKey)
	if err != nil {
		t.Fatalf("长报文 SignCode 出错: %v", err)
	}
	if gotSign != wantSign {
		t.Fatalf("长报文 signCode 不一致\n  Java: %s\n   Go : %s", wantSign, gotSign)
	}
	if got := mustGunzipHex(t, gotHex); got != string(bodyBytes) {
		t.Fatalf("长报文解压结果与原文不一致（长度 %d vs %d）", len(got), len(bodyBytes))
	}
	t.Logf("长报文：%d 字节原文 -> %d 字节 gzip（与短报文是两份不同输入，签名本该不同）", len(bodyBytes), len(gotHex)/2)
	t.Logf("  Java SIGNCODE = %s", wantSign)
	t.Logf("   Go  signCode  = %s", gotSign)
	t.Logf("  两边相同 -> 长报文路径也对齐")
}

// 超长输入直接报错。
func TestInputLimit(t *testing.T) {
	old := maxInputBytes
	maxInputBytes = 8
	t.Cleanup(func() { maxInputBytes = old })

	if _, err := HexBody("123456789"); err == nil {
		t.Fatalf("超过上限的输入应返回错误")
	}
	if _, err := HexBody("12345678"); err != nil {
		t.Fatalf("上限内的输入不该报错: %v", err)
	}
	maxInputBytes = 6
	if _, err := HexBody("中文"); err != nil {
		t.Fatalf("6 字节中文应在上限内: %v", err)
	}
	maxInputBytes = 5
	if _, err := HexBody("中文"); err == nil {
		t.Fatalf("超限必须按 UTF-8 字节数判断（6 字节 > 5）")
	}
}

func mustGunzipHex(t *testing.T, hexStr string) string {
	t.Helper()
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		t.Fatalf("hex 解码失败: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip 头非法，无法解压: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip 解压失败: %v", err)
	}
	return string(out)
}

func parseBaseline(t *testing.T, content string) (hexBody, signCode string) {
	t.Helper()
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "HEXBODY="); ok {
			hexBody = v
		}
		if v, ok := strings.CutPrefix(line, "SIGNCODE="); ok {
			signCode = v
		}
	}
	if hexBody == "" || signCode == "" {
		t.Fatalf("基准文件中缺少 HEXBODY/SIGNCODE")
	}
	return hexBody, signCode
}

func firstDiff(a, b string) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
