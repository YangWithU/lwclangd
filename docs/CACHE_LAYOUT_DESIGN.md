# 缓存目录布局与生命周期设计

状态：已实现（M0-Pre，2026-12-27）。
决策依据：ADR-0015、ADR-0016；阶段计划：`docs/PHASE4_PLAN.md`（M0-Pre）。

## 1. 范围与术语

本文只覆盖**磁盘缓存**：语言服务器解析仓库后落盘的结果，以及与工作区缓存相邻的共享资源。

- **缓存根（cache root）**：某个目录，下面统一放 `workspaces/` 与 `shared/`。
- **工作区缓存**：`<缓存根>/workspaces/<工作区键>/`，存一个工作区的 `index.db`、`meta.json`、`owner.<pid>`。
- **共享缓存**：`<缓存根>/shared/`，目前只有 `sysroot/`（内置 Linux/glibc/x86_64 头文件树的解压结果），所有工作区共用一份。
- **进程内热缓存**（M2 的热缓存）不在本文范围。

缓存的定位：**可再生的派生数据**。删除后不影响正确性，只影响下次启动速度；所以回收、旧格式清理都直接删除，不做迁移。

## 2. 缓存根解析

按优先级取第一个有效项：

1. `.lwclangd.toml` 的 `[index] cache_dir`（非空；相对路径由 `config.Parse` 按配置文件所在目录解析成绝对路径）；
2. `$XDG_CACHE_HOME` → `<值>/lwclangd`；
3. Windows：`%LOCALAPPDATA%\lwclangd`，为空时 `%USERPROFILE%\AppData\Local\lwclangd`；
4. 其他平台：`$HOME/.cache/lwclangd`。

结果统一 `filepath.Abs` + `filepath.Clean`。`cache_dir` 的语义是**缓存根**：设成 `/tmp/mycache` 后，工作区缓存在 `/tmp/mycache/workspaces/<键>/`，共享缓存在 `/tmp/mycache/shared/`。测试用 `cache_dir = <临时目录>` 即可完整隔离。

## 3. 目录树

```
<缓存根>/
  shared/
    sysroot/
      linux-x86_64-<嵌入树摘要>/
        .complete
        include/
        gcc-include/
        VERSIONS
      .linux-x86_64-tmp-*/        ← Materialize 的临时目录，正常会自动 rename 掉
  workspaces/
    <64 位十六进制工作区键>/
      meta.json
      owner.<pid>                 ← 仅运行期存在
      index.db
      index.db-wal                ← 仅运行期存在
      index.db-shm                ← 仅运行期存在
```

`sysroot.Materialize` 的 `cacheRoot` 参数传 `<缓存根>/shared`，于是物化位置自然变成 `<缓存根>/shared/sysroot/<profile>-<摘要>/`，不需要改 `sysroot` 包内部布局。

## 4. 工作区键与 `meta.json`

工作区键：`hex(sha256(workspace.PathKey(绝对工作区路径)))`，与现有实现一致（大小写/斜杠规范化沿用 `workspace.PathKey`），改布局并不改键的算法。

`meta.json` 字段：

| 字段 | 类型 | 含义 |
|---|---|---|
| `layout_version` | 整数 | 缓存布局版本，当前为 `1`；读到不认识的值按旧格式处理（删除重建） |
| `workspace_root` | 字符串 | 工作区根绝对路径，仅供 `cache list` 展示 |
| `created_at` | 字符串 | 首次创建时间，RFC3339 UTC |
| `last_used_at` | 字符串 | 最近一次启动或建索引的时间，RFC3339 UTC |
| `tool_version` | 字符串 | 写入时的 lwclangd 版本 |

写入规则：

- 原子写：写同目录临时文件 `meta.json.tmp-<pid>` 再 `rename` 覆盖；
- 写失败只打印警告，不阻塞启动（缓存不是正确性的前提）；
- 打开工作区缓存时：目录不存在则创建并写 `created_at`；存在则读 `meta.json`，更新 `last_used_at` 与 `tool_version` 后写回；`meta.json` 缺失或 `layout_version` 不符时清空该工作区目录后重建。

## 5. `owner.<pid>` 与运行中保护

- 进入工作区（`serve` 或 `index`）时在 `<缓存根>/workspaces/<键>/` 下创建空文件 `owner.<pid>`，正常关闭时删除；
- 打开工作区时顺手删除同目录下 PID 已不存活的 `owner.*` 文件（上次崩溃的残留）；
- 判断 PID 存活：
  - Linux/macOS：`syscall.Kill(pid, 0)`，返回 `nil` 或 `EPERM` 视为存活；
  - Windows：`syscall.OpenProcess` 打开成功（随后关闭句柄）视为存活；
- `prune` 遍历到一个目录时，只要其中存在任一存活 PID 的 `owner.<pid>` 就跳过并记为 `in use`。

已知局限：PID 会被系统复用，极少数情况下会误判“仍在使用”；此时只是少删一个目录（保守），下次清理可再删。

## 6. 命令设计

### 6.1 `lwclangd cache list`

```
lwclangd cache list
```

- 缓存根：当前目录有 `.lwclangd.toml` 且设了 `cache_dir` 时用该根，否则用用户默认缓存根；
- 输出一张表，包含工作区缓存、遗留格式目录、孤儿目录与共享 sysroot：

```
CACHE ROOT  /home/yang/.cache/lwclangd
KIND       KEY/NAME                 WORKSPACE                        SIZE     LAST USED   IN USE
workspace  9f3a...                  /home/yang/proj/hostapd          203 MB   2 days ago  no
workspace  1c77...                  /home/yang/proj/libuv             41 MB    12 days ago no
legacy     5b02...                  (old layout)                     180 MB   -           no
orphan     e9d1...                  -                                12 MB    -           no
sysroot    linux-x86_64-4a0e...     (shared)                         15 MB    -           -
```

- `IN USE` 只对工作区缓存和孤儿目录有意义：目录里存在存活的 `owner.<pid>` 即为 `yes`；
- `LAST USED` 读 `meta.json` 的 `last_used_at`，缺失显示 `-`。

### 6.2 `lwclangd cache prune`

```
lwclangd cache prune [--older-than DUR] [--max-size SIZE] [--all] [--dry-run]
```

- 无参数：按 `[cache]` 配置（`max_age_days`、`max_size_mb`）执行，与自动清理同一套规则；
- `--older-than DUR`：覆盖 `max_age_days`；`0` 表示不按时间删；
- `--max-size SIZE`：覆盖 `max_size_mb`；`0` 表示不按体积删；
- `--all`：删除所有未在使用的工作区缓存，忽略时间与体积阈值（仍跳过 `in use`）；
- `--dry-run`：只打印将要删除/跳过的条目，不实际删除；末行汇总显示 `would free <大小>`；
- `DUR` 接受 `90m`、`12h`、`30d`（`d` 为 24 小时）；`SIZE` 接受 `B`、`KB`、`MB`、`GB` 后缀，大小写不敏感，按 1024 进制；
- 退出码：`0` 正常完成（含跳过的 `in use`）；`1` 执行失败（配置错误、目录读写失败）；`2` 命令行参数错误（与其他子命令的参数解析错误一致）；
- 输出每个处理过的条目和原因，末行汇总：

```
removed  /home/yang/.cache/lwclangd/workspaces/5b02... (legacy, 180 MB)
skipped  /home/yang/.cache/lwclangd/workspaces/9f3a... (in use, 203 MB)
removed  /home/yang/.cache/lwclangd/workspaces/1c77... (older than 30d, 41 MB)
freed 221 MB
```

### 6.3 清理顺序

一次 `prune` 按下列顺序处理：

1. **旧格式**：缓存根下直接的 64 位小写十六进制子目录（0.3.0 布局），整体删除；
2. **孤儿**：`workspaces/` 下缺少 `meta.json`、`meta.json` 非法、`layout_version` 不符的目录；没有 `index.db` 却残留 `index.db-wal` / `index.db-shm` 的目录；`shared/sysroot/` 下超过 1 小时的 `.linux-x86_64-tmp-*` 临时目录；
3. **旧 sysroot**：`shared/sysroot/` 下不是当前嵌入版本摘要的目录；
4. **按时间与体积**：工作区缓存先删除 `last_used_at` 早于时间阈值的，再按 `last_used_at` 从旧到新删除直到总量不超过体积上限；过程中跳过 `in use`。

第 1～3 类不参与时间/体积判断，始终清理（`--dry-run` 可先看）；`--all` 不影响它们的规则。

## 7. 自动清理与 `[cache]` 配置

新增配置节：

```toml
[cache]
auto_prune = true       # 启动时后台清理；false = 只手动执行 cache prune
max_age_days = 30       # 超过天数未使用的工作区缓存可删；0 = 不按时间删
max_size_mb = 2048      # 工作区缓存总量上限（MB）；0 = 不按体积删
```

- 校验：`auto_prune` 为布尔；`max_age_days`、`max_size_mb` 为非负整数，负数报配置错误；
- 触发时机：进程进入 `serve` 或 `index` 时启动后台 goroutine 执行一次（不阻塞启动、不阻塞索引）；`init`、`version`、`cache` 子命令不触发；
- 失败只打印一次警告，不影响主流程；
- `lwclangd init` 生成的模板注释里补上 `[cache]` 节默认值；`[index] cache_dir` 的注释改为“空 = 用户缓存根”。

## 8. 共享 sysroot

- `applyBundledSysroot` 调 `sysroot.Materialize(ctx, <缓存根>/shared)`；
- 目录名仍是 `linux-x86_64-<嵌入树摘要>`，多个工作区、多个 lwclangd 进程对同一摘要目录并发物化由现有的临时目录 + `rename` 逻辑保证安全；
- 升级后旧摘要目录由 `prune`（自动或手动）删除。

## 9. SQLite WAL/SHM

- `sqlite` 打开时保持 `journal_mode(WAL)` 与 `wal_autocheckpoint(1000)` 不变；
- `Close` 时先执行 `PRAGMA wal_checkpoint(TRUNCATE)`（尽力而为，失败不阻止关闭），再关闭连接，正常关闭后不残留 `index.db-wal` / `index.db-shm`；
- 异常退出留下的 `-wal` / `-shm` 由 SQLite 下次打开自动恢复；没有对应 `index.db` 的残留由 `prune` 当孤儿清理。

## 10. 测试隔离守卫

- 位置：`internal/cache` 的缓存根解析；
- 规则：当进程是测试二进制（`os.Args[0]` 以 `.test` 或 `.test.exe` 结尾），且既没有显式 `cache_dir` 也没有设置 `XDG_CACHE_HOME` 时，缓存根解析直接返回错误，错误信息说明需要用 `cache_dir` 或 `XDG_CACHE_HOME` 指向临时目录；
- 辅助函数：`internal/testkit` 提供 `IsolateCache(t)`，把 `XDG_CACHE_HOME` 设为 `t.TempDir()` 并返回该目录（`testkit` 仍只允许测试代码引用，沿用现有架构测试约束）；
- 现有测试里显式写 `cache_dir` 的用法继续有效（它现在是缓存根）。

## 11. 实现影响面

| 位置 | 改动 |
|---|---|
| `internal/cache`（新增） | 纯标准库叶子包：缓存根解析（含测试守卫）、`Root.WorkspaceDir` / `SharedDir`、`Meta` 读写与 `Touch`、`List`、`Prune`、`AcquireOwner`、`IsAlive`（平台分文件） |
| `internal/app` | `cacheDir` 改为走 `cache` 包；`applyBundledSysroot` 传共享目录；工作区缓存目录、`index.db` 路径、`meta.json` 更新、`owner` 获取与释放、启动后台自动清理；新增 `cache` 子命令 |
| `cmd/lwclangd` | usage 增加 `cache`；解析 `cache list` / `cache prune` 二级参数与 flags |
| `internal/config` | 新增 `CacheConfig` 与 `[cache]` 解析、默认值、校验 |
| `internal/app/init.go` | 模板注释更新 `cache_dir` 语义与 `[cache]` 节 |
| `internal/index/sqlite/open.go` | `Close` 增加 checkpoint |
| `internal/testkit` | 新增 `IsolateCache` |
| `docs/IMPLEMENTATION_MAP.md` 附录 C | `cache_dir` 注释同步新语义 |
| 现有测试 | `internal/app` 中按旧路径断言 `index.db` 的位置随布局调整 |

## 12. 验收

- 门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；`internal/cache` 与 `internal/app` 并发相关改动加 `-race`；
- 运行完整测试后，真实用户缓存目录（`$XDG_CACHE_HOME/lwclangd` 或 `~/.cache/lwclangd`）不新增工作区目录；
- 两个不同工作区（含各自 `cache_dir` 指向同一临时根）只物化一份 `shared/sysroot/`；
- 每个工作区目录存在 `meta.json`，`last_used_at` 在再次启动后更新；
- 正常关闭（`serve` 退出）后工作区目录不残留 `index.db-wal` / `index.db-shm` 与 `owner.<pid>`；
- 运行中实例存在时，`lwclangd cache prune --all` 跳过该工作区并打印 `in use`；
- `--older-than 30d`、`--max-size`、`--dry-run` 行为与上文描述一致；
- 旧布局目录（`<根>/<64 位十六进制>/`）在启动自动清理或 `cache prune` 后被删除。
