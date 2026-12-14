# 05: 堆快照采集与差异分析

**What to build:** 开发者可独立对启用现有 pprof 的分析实例采集命名快照，比较两个阶段的分配热点。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [x] 沿用仅限本机的堆分析入口，普通构建不开启服务。支持显式选择是否先 GC，记录时间、版本、平台和 GC 选项。
- [x] 保留原始快照，避免同名覆盖。按后一次减前一次输出存活字节和累计分配字节的热点与差值，说明负值及采样误差。
- [x] 提示主动 GC 对观测的影响，跨进程累计分配差异不可直接解释为区间分配。
- [x] 测试同一实例两次采集、端点不可用、损坏快照及差分方向，附独立操作示例。

## 实现说明

- 堆分析入口：本仓库的工作区里**没有** `cmd/aibo/heap_profile.go`（工作区和 git 里都没有），也没有任何 pprof 代码，所以新写了 `cmd/aibo/heap_profile.go`（`//go:build memprof`）。普通构建使用 `heap_profile_off.go`。监听本身在 `internal/memprof/server.go`：
  - 只在分析构建里存在，并且要设置 `AIBO_MEMPROF_ADDR`；普通构建设了这个变量会拒绝启动。
  - 只能监听回环地址，并校验 `Host` 头，防 DNS 重绑定。会改变状态的请求必须是 POST，且带 `X-Aibo-Memprof: 1` 头。
  - 不链接 `net/http/pprof`（它会注册到全局的 `DefaultServeMux`）。`/debug/pprof/{name}` 由 `runtime/pprof` 直接提供，参数与原来一致（`gc=1`、`debug=1`），`go tool pprof` 可以直接用。

  取舍记在 ADR 0013。
- 快照（`heap.go`）：
  - 按编号用 `O_EXCL` 创建 `NNN-名字.pb.gz`，重名不会覆盖，原始数据原样保留。
  - 旁边的 `.json` 记录时间、构建、平台、GC 选项、PID、进程启动时间、运行标识和来源。
  - `FetchSnapshot` 先问 `/memprof/info`，再取 `/debug/pprof/heap[?gc=1]`。取回的数据先解析校验，不是堆剖面就不保存。
- 差分（`pprofdec.go`、`diff.go`）：
  - 自带一个最小的 profile.proto 解码器，不新增依赖，因为本次只能在仓库内工作，不能动 `go.mod` 或拉取模块。
  - 输出新减旧的 `inuse_space` 和 `alloc_space` 总量，以及变化最大的函数（flat，或 `-cum` 按整条调用栈）。
  - 提示依据快照的 `.json`：来自不同进程时累计分配不能当区间分配看；没有 `.json` 时无从判断；顺序反了；GC 选项不一致、未先 GC 或先 GC 的影响；按剖面的采样周期说明估计误差。负值的含义写在输出抬头和文档里。
- 命令行：`aibo-memprof snapshot` 和 `aibo-memprof diff [-top] [-cum] [-json]`。独立操作示例见 `docs/memory-profiling.md` 的“堆快照与差异”。
- 测试（`heap_test.go`、`server_test.go`）：
  - 同一实例采集两次，中间保留 16 MiB，热点准确落在 `retainForTest`；同名第三次得到新文件；
  - 差分方向（反过来全部反号并给出提示）；
  - 跨进程的提示，以及缺少 `.json` 时的提示；
  - 端点不可用：端口关闭、对方不是 aibo、返回的不是剖面，这几种都不留文件；
  - 快照损坏：截断、空文件、文本；
  - 监听：仅限回环、Host 校验、控制头、未知剖面。

### 验收记录（2026-12-13）

已对真实分析实例生成的冷启动和空闲回收快照做差分。用 Go pprof 读取第二轮初验快照，存活堆总量和前两个热点与工具一致。未单独用 Go pprof 直连运行中的实例。
