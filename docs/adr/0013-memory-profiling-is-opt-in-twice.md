# 0013：内存采样靠环境变量开启，诊断监听另需构建标签

**Status:** accepted

## Context

内存分析（`.scratch/memory-profiling`）要在用户自己的机器上看 aibo 的内存：Go 运行时、操作系统眼里的进程和它启动的 Agent、工作台加载的会话，以及堆快照。其中两类能力的风险不同：

- **采样**只在本进程里读计数，写进开发者指定的目录。开着它不对外暴露任何东西，但会多一个后台 goroutine 和文件写入。
- **诊断监听**（堆快照、阶段标记、让程序退出）是一个 HTTP 端口。即使只听回环地址，本机的其他程序、借 DNS 重绑定的网页也可能访问它；堆快照还含有函数名和调用栈。

`net/http/pprof` 在 `init` 里把处理器注册到 `http.DefaultServeMux`。只要被链接进来，任何用默认多路复用器的服务都会带上这些端点。

## Decision

1. **采样在所有构建里都有，但默认关闭。** 只有设置 `AIBO_MEMPROF_DIR` 才启动。不设时不起 goroutine、不写文件、不听端口，开销只是启动时读一次环境变量。这样发布版本身也能被采样，排查用户机器上的问题时不必换二进制。
   - 关闭时也不做为采样服务的记账：工作台不记录消息大小（`Options.TrackMemory` 在打开工作台时定下），适配器启动 Agent 进程时只检查一次观察者是否为空（`agent.ObserveProcesses`）。
2. **诊断监听和标准化场景只在 `-tags memprof` 的分析构建里有**（`cmd/aibo/heap_profile.go`），而且还要设置 `AIBO_MEMPROF_ADDR`。普通构建设了这个变量会拒绝启动并说明原因，不会悄悄忽略。
3. 监听只接受回环地址，并校验 `Host` 头。会改变状态的请求（阶段、快照、退出）必须是 POST，且带 `X-Aibo-Memprof: 1` 头。网页跨站发不出这个头。
4. 不链接 `net/http/pprof`。堆、goroutine 等剖面由 `runtime/pprof` 直接写在私有的多路复用器上，也不提供暴露命令行的 `cmdline`。
5. 分析构建在设置了 `AIBO_MEMPROF_DIR` 和 `AIBO_DATA_DIR` 时跳过单实例锁，可以和用户自己的 aibo 并排运行。数据目录锁照旧，所以两者不会写同一份数据。

## Considered Options

- **全部放进 `memprof` 构建标签。** 最保守，但发布版就无法采样，用户遇到的内存问题只能在开发机上复现。
- **全部只靠环境变量。** 最方便，但发布版里会带着一个能拿堆快照、能让程序退出的端口，只差一个环境变量。
- **用 `net/http/pprof`。** 省代码，但它的全局注册与 aibo 里别的 HTTP 服务（MCP）共用默认多路复用器的风险难以排除。

## Consequences

- `scripts/check.sh` 额外对 `-tags memprof` 的 `cmd/aibo` 跑 vet、staticcheck 和测试，否则这些文件不会被检查。
- 开发者用 `scripts/memprof.ps1` 一键构建分析版本并运行。
- `go tool pprof http://127.0.0.1:<port>/debug/pprof/heap` 照样可用：路径和参数（`gc=1`、`debug=1`）与 `net/http/pprof` 一致。
