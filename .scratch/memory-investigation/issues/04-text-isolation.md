# 04 对照 MyGO 与 aibo 的文本排版成本

**What to build:** 新增 `scripts/memprof-text.ps1` 和独立 MyGO 文本探针，测量文本长度对布局内存的影响。

**Blocked by:** 无

**Status:** ready-for-agent

遵循[调查规格](../spec.md)的采样和隔离要求。

- [x] 两端分别一次性加载相同的 1、4、16、64、128、256 KiB 固定纯文本，另设空文本基线和 200 KiB 对照。固定字体、字号、宽度、DPI、换行及可见区域，记录内容摘要和实际渲染路径。
- [x] 确认目标文本完成布局后采集同策略快照。按长度列出存活堆、paragraph 的 flat 与 cum、Glyph 数组估计值和相对空基线的每字节增量。
- [x] 用现有快照或固定样本验证热点提取。按符号和对应版本源码核对分配点，不硬编码行号。无符号或未采到时注明，禁止将 flat 与 cum 相加。

## Comments

2026-12-15 两种路径、八种长度各完成三次。200 KiB 时两组 Glyph 中位数均为 10.94 MiB。 见[复跑方法与结果](../../../docs/memory-investigation.md)。
