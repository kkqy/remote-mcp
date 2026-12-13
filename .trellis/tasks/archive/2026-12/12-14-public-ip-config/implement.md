# 实施与验证计划

- [x] 在 `internal/config` 增加默认值、关闭参数和英文帮助，核对不传参数与显式关闭两种情况。
- [x] 在 `internal/server` 接入按监听地址族查询公网 IP 的逻辑，复用启动配置编码。检查 `Run` 中开始服务、写入配置、停止服务的顺序，确保查询期间本地连接可用。
- [x] 使用本地替身验证重复地址、地址族不符、超时、取消、回环跳过、查询不带凭据及公网 JSON 的动态端口、TLS 和鉴权。逐份独立解析配置。
- [x] 更新启动说明和配置示例，核对默认外部请求、关闭方法、外部端口及可达性提示。
- [x] 仅对改动的 Go 文件执行 gofmt。将 TMPDIR、TMP、TEMP 及 GOCACHE 指向仓库 `.tmp/` 下的目录，执行以下相关检查，按实际新增用例名称调整筛选条件。

```bash
go vet ./internal/config ./internal/server ./cmd/remote-mcp
go test ./internal/config ./internal/server -run 'Test(Parse|PublicIP|Startup|AnonymousStartup|ExplicitUnusable|Run|AnonymousRun)'
go test -race ./internal/server -run 'Test(PublicIP|Startup|Run|AnonymousRun)'
```

- [x] 复核 stdout 只有备选 JSON，stderr 无 Token，未发起真实公网查询。若默认查询影响现有部署，可用 `--public-ip=false` 恢复原行为。

## 验收记录

Linux amd64 上，相关文件的 gofmt、git diff --check、上述 go vet、定向普通测试及竞态测试通过。使用本地 HTTP 替身模拟 ipify，真实回环 MCP 初始化覆盖查询进行中和查询失败后两个时点。未验证外部服务实时响应或公网入口可达性。多平台编译按用户要求安排在提交及推送步骤之后。
