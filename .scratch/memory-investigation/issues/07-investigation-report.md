# 07 一键运行调查并生成可复查的基线

**What to build:** 提供 `pwsh scripts/memprof-investigate.ps1 -Repeat 3`，复用已有报告与回归比较能力。

**Blocked by:** 01、02、03、04、05、06

**Status:** ready-for-agent

遵循[调查规格](../spec.md)的采样和隔离要求。

- [x] 支持选择实验、重复次数和输出目录，顺序运行，独立保存原始结果。输出 summary.json、summary.csv、离线 report.html 及排除数据目录、日志和二进制程序的归档。
- [x] 按实验列出单次结果、中位数、范围、相邻差值和热点。核对平台、场景版本、输入、窗口条件、GC 策略及采样配置。失败、缺测、不可比均明确标注，不计为通过。
- [x] 用固定数据测试统计、缺测和不兼容配置。实际跑一轮完整调查并复跑基线，在 docs/memory-investigation.md 记录命令、实测结果、未决问题及何时需用 VMMap 或 WPR 追踪。

## Comments

2026-12-20 已实现 scripts/memprof-investigate.ps1 和 aibo-memprof investigation。两次完整运行各一轮，另用历史三轮数据核验统计。未重新采集全套三轮。见[实测记录](../../../docs/memory-investigation.md)。
