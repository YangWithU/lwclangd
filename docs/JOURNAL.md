# 决策 Journal

本文件按时间追加记录所有影响项目方向/功能范围/技术选型的决策（包括"不做"）。
只写在聊天里不算决策记录。每条尽量包含：ID、日期、决策、理由/权衡、状态。

状态用：已定 / 待确认 / 已撤销 / 已被替代。

---

## 2026-12-24（第三期需求对齐）

### P3-000 第三期总方向
- **决策**：第三期按"把嵌入式/系统 C 实用场景做扎实"推进：宏展开、构建系统探测（Makefile）、
  真实语料正确率；性能专项优化后置。
- **理由**：用户实际工作环境是"Windows 主机 + Linux 目标 + 递归 Makefile + 混编开源网络代码"，
  这与"再加更多 LSP 功能"相比更痛。
- **状态**：已定。

### P3-001 诊断功能
- **决策**：完全不做诊断；不接外部编译器（gcc/clang）做诊断。
- **理由**：用户平时直接用编译器校验，诊断工作量与误报风险不值得；保持纯 Go 静态分析。
- **状态**：已定。

### P3-002 Hover 分层与 Debug Mode
- **决策**：默认 hover 只显示简洁的签名/类型（宏带 `Expands to:`），不显示定义路径与
  证据元数据；定义位置改由 Ctrl+点击呈现；Debug Mode 打开后才显示完整证据块
  （kind/type/confidence/declared in/definition/flags/guard/origin/other candidates）。
- **理由**：日常开发只要快速确认"这是什么"，详细证据会干扰阅读；保留 Debug Mode 供排障。
- **状态**：已定（开关位置待细化）。

### P3-003 宏展开
- **决策**：支持递归宏展开，函数宏做参数替换（`#`/`##` 按 C 语义处理），hover 展示
  `Expands to:`，行为参考 clangd；展开算法与资源上限在 `docs/MACRO_EXPANSION_DESIGN.md`
  中给出选项与结论。
- **状态**：范围已定；算法与上限（hide-set + caps 方案）待设计文档评审后确认。

### P3-004 自带 Linux/glibc 头
- **决策**：内置 Linux/glibc 系统头作为索引 root，提供默认 Linux 目标 profile
  （预定义 `__linux__`、`__GLIBC__`、架构宏等），Windows 主机上也按 Linux 目标语义解析。
- **理由**：用户在 Windows 上改 Linux 网络设备代码，宿主缺少 Linux 系统头，此前 clangd 因此
  大量解析失败；产品不会在 Windows 构建/运行，故目标语义可固定为 Linux。
- **许可证**：用户明确不关心许可证（自用工具）；仍按惯例保留来源声明。
- **状态**：已定。

### P3-005 公开嵌入式样本
- **决策**：采用组合语料：STM32CubeF4 + libopencm3 + hostapd/libuv 扩展 + 自建"行业形状"合成工程；
  公开语料分析/筛选可外包给子代理，结果报回决策中心。
- **理由**：没有单一公开仓库能覆盖"厂商宏、递归 Makefile、Linux 网络 C"三种形态。
- **状态**：已定。

### P3-006 真实仓库形状
- **决策**：记录并作为第三期需求来源：根 Makefile + 公共 `.mk`（默认 `-O2`）只做递归分发；
  子目录 Makefile 编译 `.c/.h` 为 `.o` 并链接 `.so`/ELF；代码来源 OpenWrt/hostapd/
  freeradius/openldap/winbindd；protobuf + unixsocket 做进程间 RPC；libuv 异步事件循环；
  产品为 Linux AC 控制器。详细描述见根目录 `AGENTS.md`。
- **影响**：现有"仅根 Makefile"的解析在真实仓库中基本无效；第三期必须实现递归 Makefile、
  公共 `.mk` 继承与按目录生效的 flags，不能再用单一全局 flags。
- **状态**：已定。

### P3-007 protobuf-c 生成头
- **决策**：支持对编译机提取的 `*.pb-c.h`（protobuf-c 生成的 Message 结构体/枚举/函数声明）
  进行索引、符号查询与类型推导。
- **状态**：已定（具体接入与测试方案待设计）。

### P3-008 Makefile 执行方式（动态 vs 静态）
- **待评估项**：执行 make（如 `make -n`/`make --print-data-base` 或抓取编译命令）的收益与风险，
  需在计划中给出对比结论；当前实现以纯静态解析为准。
- **状态**：待评估。

### P3-009 跨代理共享约定
- **决策**：根目录 `AGENTS.md`（≤900 行硬限制）记录跨代理共享的项目事实与约定；
  `docs/JOURNAL.md` 记录所有决策（含不做）。后续所有功能/非功能取舍必须落 Journal。
- **状态**：已定。

---

## 2026-12-23（一期/二期）

一期与二期的技术决策已按编号记录在 `docs/IMPLEMENTATION_MAP.md`（D01–D76 及对应设计文档）。
本 Journal 从第三期对齐开始完整逐条记录；历史决策以 IMPLEMENTATION_MAP 为准，不重复抄录。
