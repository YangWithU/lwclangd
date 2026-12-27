# ADR-0019: M2 写入优化（SQLite 写入路径与 include 延迟收敛）

- 状态：已接受
- 日期：2026-12-27
- 阶段：第四期 M2
- 关联：ADR-0018、`docs/INDEX_WRITE_DESIGN.md` 第 12 节、`docs/PHASE4_PLAN.md`

## 背景

M1 基线（4 核单次）：Linux 内核子集冷索引 475.9 s、峰值 RSS 5.83 GB、`index.db` 4.90 GB；CPU profile 显示 SQLite 写入约 353 s（`insertOccurrences` 208 s、`insertSymbols` 101 s）、include 批钩子重解析约 128 s、解析/提取约 108 s。专项研究在 10,239 文件内核子集、synth-30000 与完整内核上实验后确认三个成本来源：每次 `Exec` 都重新编译 SQL（内核子集 12.6% CPU）、`occurrences` 行数与索引维护（每个文件级写入事务同时维护表与多个索引）、include 收敛被反复触发（内核子集 `generation` 68,009 对 10,873 文件，约 6.2 次写事务/文件，主要由 `ReplaceIncludes` 造成）。

## 决策

做什么：

- 写入路径（schema 5）：
  - 写事务使用按 SQL 文本缓存的预编译语句，不再每次 `Exec` 重新 prepare；
  - 写事务入口改为显式 `BEGIN IMMEDIATE` / `COMMIT` 并用写锁串行化，回滚在独立短超时 context 中执行；
  - 整批批量解析名字（name intern）：整批收集符号名与 occurrence 名，去重后分块查已有名、多行 `INSERT ... ON CONFLICT DO NOTHING` 补缺，符号与 occurrence 共享同一份 name 映射；
  - 注入宏集合缓存：逐字段比较本次与上次注入宏列表，相同则复用上次 `macro_set_id`，避免每文件重复序列化与哈希；
- schema 5：`occurrences` 改 `WITHOUT ROWID`、主键 `(file_id, file_order)`，删除 `id` 列与 `occurrences_by_file`；`occurrences_by_name` 列序改为 `(name_id, ns, file_id, file_order)` 并合并掉 `occurrences_by_occurrence_name_id`；`symbols_by_name` 列序改为 `(name_id, ns)` 并合并掉 `symbols_by_symbol_name_id`；旧库直接丢弃重建；
- pragma 有限调优：writer 连接 `temp_store(MEMORY)`、`cache_size(-16384)`、`wal_autocheckpoint(4000)`；保持 `journal_mode(WAL)`、`synchronous(NORMAL)`、`mmap_size(0)`；reader 连接保持 `temp_store(FILE)` 与较小缓存；
- include 延迟收敛：批量冷索引期间推迟 include 重解析（`NoteIndexedFiles` / `reResolveForNewFile` 不即时执行）；管线排空后执行收敛循环，只处理仍有未解析边（`resolved_file_id IS NULL`）的文件，解析结果变化时用新增的批量接口单事务替换并只 bump 一次 `generation`，循环到稳定（含 lazy sysroot 新提交产生的二次任务）；`Ready` 必须在收敛完成后才为真；`runIndex` 与 `serve` 初始扫描都走这套收敛；增量/服务路径（watcher、`didSave`、单文件提交）保持原有批钩子即时收敛；
- `Store` 接口正式新增：

```go
// IncludeUpdate 是批量替换中一个文件的 include 边更新项。
type IncludeUpdate struct {
    File     model.FileID
    Includes []model.IncludeEdge
}

// UnresolvedIncludeFileIDs 返回仍有未解析 include 边的文件 id，按 id 升序。
UnresolvedIncludeFileIDs(ctx context.Context) ([]model.FileID, error)
// ReplaceIncludesMany 在一个事务内替换多个文件的 include 边，只 bump 一次
// generation；不存在的文件跳过；空更新不 bump。
ReplaceIncludesMany(ctx context.Context, updates []IncludeUpdate) error
```

不做什么：

- 不做 occurrence BLOB / 压缩存储（方向 B）：延后到 M4 之前再评估，届时用真实查询基准（`lwbench query`、高频名 references）验证不回归；
- 不打包 occurrence 的 `kind` / `args` / `write` 为 `attrs` 列（收益约 1 s CPU、12 MB，不值得单独升 schema）；
- 不启用 `synchronous(OFF)`（无收益，掉电可能损坏库且当前 `Open` 不会自动重建损坏库）；
- 不启用 `mmap_size`（几乎无收益，RSS 增加约 150 MB）；
- 不把批大小从 64 文件 / 100 ms 改大（无收益，增大峰值内存与延迟）；
- 不删除 `symbols.usr` / `doc` 空列（只省约 8 MB）；
- 不改 `index.Store` 现有方法签名。

## 备选方案与取舍

- 保留 `sql.Tx`、只把同形状 SQL 合并插入：也能减少 prepare 次数，但需要改所有 `insertChunked` 调用点、语句形状更复杂；实验证明显式事务 + 语句缓存可行且测试通过（含取消、回滚、chunk 失败），选它，并要求正式实现补齐“回滚失败/连接被驱动丢弃后重建语句”的测试。
- include 继续在批钩子里即时收敛：改动小，但同一文件会被多批次反复重解析（约 6～8 次写事务/文件），内核 128 s CPU 无法消除，不选。
- occurrence BLOB 模型（方向 B）：微基准写耗时 −66%、体积 −65%，但会重写 references / rename / highlight 查询路径，且依赖 M2 请求内缓存与 M4 查询设计，本期不做。

## 影响与验收

- 影响 `internal/index`（`Store` 接口新增两个方法与 `IncludeUpdate`）、`internal/index/sqlite`（schema 5、写入实现、pragma、查询列适配）、`internal/workspace`（延迟收敛状态、`Ready`）、`internal/app`（`runIndex` / `serve` 收敛接线）、相关测试与 fake；
- 验收：全部门禁通过（`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发改动加 `-race`）；
- 复测内核子集与 synth-30000 冷/暖索引，M1 基线（475.9 s / 4.90 GB / 640.5 s CPU）目标为冷索引进入 2～3 分钟、DB 与 CPU 明显下降（研究实验值 165.2 s / 3.53 GB / 312.3 s）；
- 符号数、include 总数、未解析 include 数、失败数与 M1 基线一致；`lwbench query` 抽查不回归；正常关闭无 `-wal` / `-shm` 残留。
