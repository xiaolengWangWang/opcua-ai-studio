# Linux Web 端口冲突回退实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [x]`) syntax for tracking.

**Goal:** 让 Linux Web 单文件程序在默认或指定端口被占用时自动尝试后续空闲端口，并始终向用户显示真实监听地址。

**Architecture:** 在 `cmd/opcua-web/main.go` 中封装监听器选择逻辑，使用 `net.Listen` 直接尝试绑定；只对 `EADDRINUSE` 递增重试，成功后由 listener 地址生成浏览器 URL。通过可注入的 listen 函数测试冲突、边界和错误分支，不改变回环绑定安全边界。

**Tech Stack:** Go 标准库（`net`、`errors`、`syscall`、`testing`），现有 GitHub Actions 与 Linux 打包脚本。

**Spec:** `docs/superpowers/specs/2026-12-11-linux-web-port-fallback-design.md`

## Global Constraints

- 默认端口为 `8787`。
- `-port N` 从 N 开始尝试，最多尝试 100 个连续端口。
- `-port 0` 只调用一次系统动态端口分配。
- 端口范围不回绕；超过 `65535` 后停止尝试。
- 只有 `EADDRINUSE` 触发重试；其他监听错误立即返回。
- 继续只监听 `127.0.0.1`。
- 浏览器 URL 必须使用成功绑定的 listener 地址。
- 不改变 OPC UA 通信、SQLite 数据格式、Windows 桌面版，不修改版本号、不创建正式 Release。

## Review Focus

- 候选端口全部被占用：必须最多尝试 100 次并给出可操作错误；由 Task 1 的 `TestListenHTTPExhaustedRange` 覆盖。
- 从高端口开始搜索：不得回绕到低端口；由 Task 1 的 `TestListenHTTPStopsAtMaxPort` 覆盖。
- 监听失败不是端口占用（如权限不足）：必须立即停止；由 Task 1 的 `TestListenHTTPDoesNotRetryNonAddressInUse` 覆盖。
- 动态端口分配：必须只调用一次且返回实际 listener；由 Task 1 的 `TestListenHTTPDynamicPort` 覆盖。
- 首选端口空闲及冲突回退：必须优先使用指定端口，冲突后才递增；由 Task 1 的 `TestListenHTTPUsesRequestedPortThenFallback` 覆盖。

---

### Task 1: 为端口选择逻辑添加单元测试

**Files:**
- Create: `cmd/opcua-web/main_test.go`

**Interfaces:**
- Consumes: 计划新增的 `listenHTTPWith(port int, listen func(network, address string) (net.Listener, error)) (net.Listener, error)`。
- Produces: 对端口尝试顺序、重试条件、最大次数、动态端口和边界行为的可重复验证。

- [x] **Step 1: 写端口选择测试**
  - `TestListenHTTPUsesRequestedPortThenFallback`：模拟首选端口返回包装后的 `syscall.EADDRINUSE`，第二个端口返回真实临时 listener；断言尝试地址依次为 `127.0.0.1:9000`、`127.0.0.1:9001`。
  - `TestListenHTTPDynamicPort`：输入 0，断言只尝试 `127.0.0.1:0` 一次且返回 listener 的实际端口大于 0。
  - `TestListenHTTPFallsBackWhenRequestedPortIsOccupied`：使用真实 TCP listener 占用起始端口，验证操作系统返回的真实冲突错误会触发后续端口绑定。
  - `TestListenHTTPExhaustedRange`：9000 起连续 100 次返回 `EADDRINUSE`；断言恰好尝试 100 次并返回包含 `9000-9099` 的错误。
  - `TestListenHTTPDoesNotRetryNonAddressInUse`：返回权限类哨兵错误；断言只调用一次且错误可通过 `errors.Is` 识别。
  - `TestListenHTTPStopsAtMaxPort`：从 65535 开始返回 `EADDRINUSE`；断言只尝试 65535 一次且不回绕。
  - `TestListenHTTPRejectsInvalidPort`：输入 -1 和 65536，断言不调用 listen 并返回错误。

- [x] **Step 2: 运行测试并确认先失败**

  Run: `go test ./cmd/opcua-web -run 'TestListenHTTP' -count=1`

  Expected: FAIL，因为 `listenHTTPWith` 尚未实现。

### Task 2: 实现冲突回退并接入 Web 启动流程

**Files:**
- Modify: `cmd/opcua-web/main.go`
- Test: `cmd/opcua-web/main_test.go`

**Interfaces:**
- Consumes: Task 1 的端口选择行为测试。
- Produces: `listenHTTP(port int) (net.Listener, error)` 及可注入测试入口 `listenHTTPWith(port int, listen func(network, address string) (net.Listener, error)) (net.Listener, error)`。

- [x] **Step 1: 实现 `listenHTTPWith`**
  - 校验端口范围为 0..65535。
  - 端口 0 只执行一次 `listen("tcp4", "127.0.0.1:0")`。
  - 端口 N 大于 0 时从 N 开始尝试，最多 100 次，候选端口不得超过 65535。
  - 每次都直接调用注入的 listen 函数；成功立即返回 listener。
  - 仅当错误属于地址占用时继续；Linux/macOS 使用 `errors.Is(err, syscall.EADDRINUSE)`，Windows 兼容 Winsock `WSAEADDRINUSE`（10048）；其他错误立即包装候选端口并返回。
  - 全部候选端口被占用时，返回包含实际尝试范围、`-port` 和 `-port 0` 建议的错误。

- [x] **Step 2: 实现 `listenHTTP` 并修改 `run`**
  - `listenHTTP` 使用 `net.Listen` 作为实际绑定函数。
  - `run` 通过 `listenHTTP(port)` 获取 listener；继续使用 `listener.Addr().String()` 构造 host 和 URL。
  - 启动提示打印请求端口、实际端口、浏览器 URL；实际端口从 `listener.Addr()` 解析，不能使用请求端口推算。
  - 自动打开浏览器仍使用实际 URL；保留 `127.0.0.1` 监听。

- [x] **Step 3: 运行端口测试**

  Run: `go test ./cmd/opcua-web -run 'TestListenHTTP' -count=1`

  Expected: PASS，覆盖全部端口选择分支。

### Task 3: 更新使用说明并执行完整验证

**Files:**
- Modify: `README.md`
- Test: 全仓库 Go 测试与 Linux Web 打包

**Interfaces:**
- Consumes: Task 2 的实际端口选择与启动提示。
- Produces: 用户可按实际分配端口启动、访问及配置 SSH 转发的说明。

- [x] **Step 1: 更新 Linux Web 文档**
  - 说明默认 8787 被占用时从 8787 开始最多连续尝试 100 个端口。
  - 增加 `./opcua-ai-studio -port 9000` 和 `./opcua-ai-studio -port 0` 示例。
  - 说明以程序输出的“实际端口”和访问 URL 为准；SSH 隧道本地端口与远端端口应使用实际监听端口。

- [x] **Step 2: 运行针对性与全量测试**

  Run: `go test ./cmd/opcua-web -count=1`

  Run: `go test -tags ci -count=1 ./...`

  Expected: 两条命令均 PASS。通过仓库 push CI 执行全量测试，`cmd/opcua-web` 测试包含在 `go test -tags "ci no_emoji" -count=1 -timeout 10m ./...` 中。

- [x] **Step 3: 运行静态检查**

  Run: `go vet -tags ci ./...`

  Expected: PASS，无新增诊断。

- [x] **Step 4: 验证 Linux Web 构建**

  Run: `bash build/linux.sh 1.1.4 amd64`

  Expected: 使用当前源码版本 1.1.4 构建成功，生成 Linux amd64 单文件程序归档及 SHA-256 校验文件；此处仅验证构建，不创建标签或 Release。版本 1.2.0 不在本次变更中提前设置。

- [x] **Step 5: 检查变更并提交**

  检查仅涉及 `cmd/opcua-web/main.go`、`cmd/opcua-web/main_test.go`、`README.md` 及本次设计/计划文档；确认未修改版本号和数据库结构后提交分支。


## 执行结果

- RED：测试先于生产代码提交；首次 Linux CI 因 `listenHTTPWith` 未实现而按预期失败。
- GREEN：修复后 GitHub Actions run `48797714912` 全部成功，Windows/Linux 测试通过；Linux Race、纯 Go SQLite/Web 集成、CLI 构建及 Linux amd64 单文件启动冒烟通过。
- Windows 实际 socket 冲突测试发现并验证了 Winsock `WSAEADDRINUSE` 兼容处理。
- 运行环境没有本地 GitHub 网络访问，因此没有声称本地 `go test` 已运行；验证由仓库 GitHub Actions 完成。
- 未修改程序版本号，未合并 main，未创建正式 Release。
