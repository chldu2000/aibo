# 02 统计 Windows 虚拟内存区域

**What to build:** 在指定阶段按需采集目标 PID 的地址空间分类，帮助定位 Go 指标解释不了的提交量。

**Blocked by:** 无

**Status:** ready-for-agent

遵循[调查规格](../spec.md)的采样和隔离要求。

- [x] 用 VirtualQueryEx 遍历区域，按状态区分提交、保留和空闲，提交区再按 PRIVATE、MAPPED、IMAGE 分类。用独立输出关联运行、PID、阶段和采样时刻。
- [x] 只保存汇总，明确 MEM_PRIVATE 提交量与进程 Private Bytes 的口径差异。权限不足、进程退出、遍历不完整时记录原因，缺失值留空。
- [x] 用固定区域测试分类、边界、重复计数和遍历失败。在 Windows 与受控分配前后的变化交叉核对，其他平台可正常构建。

## Comments

2026-12-15 已验证区域分类、边界、遍历失败、无效 PID 和 128 MiB 受控提交。 见[复跑方法与结果](../../../docs/memory-investigation.md)。
