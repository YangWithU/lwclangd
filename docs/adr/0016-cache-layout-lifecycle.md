# ADR-0016: 缓存目录布局与生命周期

- 状态：已接受
- 日期：2026-12-27
- 阶段：第四期 M0-Pre
- 关联：ADR-0015、`docs/CACHE_LAYOUT_DESIGN.md`、`docs/PHASE4_PLAN.md`

## 背景

ADR-0015 定下了方向（sysroot 全局共享、提供回收命令、测试隔离），落地前还要确定目录布局和生命周期规则。0.3.0 的布局是 `<缓存根>/lwclangd/<工作区路径哈希>/`：每个工作区一份 `index.db` 加一份 sysroot，没有共享层、没有元数据，回收和识别只能靠目录名猜，实测积累到 1264 个目录、约 4.6 GB。

## 决策

做什么：

- 缓存根下分 `workspaces/` 与 `shared/` 两层：工作区缓存固定为 `<根>/workspaces/<工作区键>/`，共享内容固定为 `<根>/shared/`，sysroot 物化到 `<根>/shared/sysroot/`；
- 缓存根解析顺序：`[index] cache_dir` → `$XDG_CACHE_HOME/lwclangd` → 平台用户缓存目录下的 `lwclangd`；`cache_dir` 视为缓存根；
- 每个工作区缓存带 `meta.json`（`layout_version`、`workspace_root`、`created_at`、`last_used_at`、`tool_version`），启动或建索引时更新 `last_used_at`；
- 运行中的实例在工作区缓存目录写 `owner.<pid>` 文件，`prune` 发现存活 PID 就跳过该目录；
- 提供 `lwclangd cache list` 与 `lwclangd cache prune`，并在 `serve`/`index` 启动时按 `[cache]` 配置后台自动清理（默认 30 天未用 / 2048 MB，`auto_prune = true`）；
- 旧布局目录（`<根>/<64 位十六进制>` 直接子目录）与孤儿残留直接删除，不做迁移；
- 测试二进制禁止使用真实用户缓存根（硬守卫），测试必须通过 `cache_dir` 或 `XDG_CACHE_HOME` 指向临时目录。

不做什么：

- 不迁移旧布局的缓存和索引数据库；
- 不为旧版本保留读路径或兼容层；
- 不自动删除未超过阈值、且不属于旧格式或孤儿的工作区缓存；
- 不改变 sysroot 的内容寻址方式（沿用 `sysroot-v1` 与嵌入树摘要）。

## 备选方案与取舍

- 布局 A：保留 `<根>/<哈希>/` 顶层，只新增 `_sysroot/`。优点是 0.3.0 的索引还能直接用；缺点是共享层与工作区层混在同一级，回收要靠命名约定区分，而且旧库没有版本管理，后续 schema/提取版本变化照样要重建。不选。
- 布局 B（选）：`workspaces/` + `shared/`。缺点是升级后每个工作区首次打开要重建索引；优点是共享与专属边界清晰，元数据、回收、版本判断都能统一处理，也符合 `AGENTS.md` 的“不考虑向前兼容”原则。

## 影响与验收

- 影响 `[index] cache_dir` 语义（改为缓存根）、新增 `[cache]` 配置节、新增 `lwclangd cache` 子命令、新增 `internal/cache` 包，以及 `app` 启动路径和 SQLite 关闭路径；
- 验收标准与命令见 `docs/CACHE_LAYOUT_DESIGN.md` 的“验收”一节。
