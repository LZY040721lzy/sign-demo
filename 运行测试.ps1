# 一键跑测试，窗口保持打开方便截图
$d = Split-Path -Parent $PSCommandPath
Set-Location -LiteralPath $d

Write-Host "目录: $d" -ForegroundColor Cyan
Write-Host "开始运行全部测试（纯 Go，无需 DLL）..." -ForegroundColor Cyan
Write-Host ""

# 优先用 PATH 里的 go，找不到再退回本机绝对路径
$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go) { $go = "D:\go\bin\go.exe" }

& $go test -count=1 -v ./...

Write-Host ""
if ($LASTEXITCODE -eq 0) {
    Write-Host "================ 全部通过 ================" -ForegroundColor Green
    Write-Host "最后一行 ok  sign-demo 即全部 PASS" -ForegroundColor Green
    Write-Host ""
    Write-Host "再跑一次示例看签名:  go run ." -ForegroundColor Yellow
} else {
    Write-Host "有测试失败，往上翻红字" -ForegroundColor Red
}
