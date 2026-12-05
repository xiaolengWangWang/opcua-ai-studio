# CI 优化 v1.0.1

仅 CI 基础设施变更，不改变 v1.0.0 应用版本或当前发布任务。

## 基线

v1.0.0 GUI CI (run 47478171554): Windows 110 s, Linux 240 s; Linux race 114 s, pure Go 43 s, go test 35 s, smoke 23 s。以上为实际耗时而非未来保证。

## 调度

- 非 main 的 push / PR / 手动测试调用 test.yml；main push 统一由 publish-release.yml 校验并调用同一测试矩阵。普通 main push 不发布，只有 release-request.json 发生变化或手动选择 publish 才发布。
- 普通 CGO 两平台、Race、纯 Go 并行执行。显式 go vet 后普通 go test 关闭重复 vet；仍强制执行测试，不使用测试结果缓存。
- Go 模块缓存按 OS/架构/Go 版本/依赖哈希共享，编译缓存按 lane 隔离。保留 CGO / no_emoji、race、pure Go 的不同编译缓存。
- 正式发布版本校验通过后，测试与四个架构打包任务并行；发布任务必须等所有验证与构建成功。
- 普通 CI 对 amd64 做独立冒烟；发布 CI 对正式 amd64 归档运行相同脚本，不重复构建用于冒烟的包。
- 产物名按 OS/架构隔离，避免上传冲突；最终仍校验全部六个产物的 SHA256，保留正式 Release 的最小写权限。
- 发布验证不因后续 push 取消；普通分支 CI 保留自动取消。
- 本轮独立分支验证仅验证普通测试；正式打包与 main 触发分支逻辑需下一次真实发版验证。冷缓存、Runner 配额或排队可能影响收益。
