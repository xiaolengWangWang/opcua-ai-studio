# 工业调试工具系列 SQLite 统一数据库设计报告

**v1.6 · 技术评审稿 · 2026-12-05**

> 仓库归档副本。本文是统一数据库设计基准，不是 OPC UA AI Studio 当前实现或发布验收证明；具体实现状态见 [`docs/validation/sqlite-v1.6-implementation-audit.md`](../validation/sqlite-v1.6-implementation-audit.md)。

合并 v1.4 的实现接口、外部工具和迁移清单，以及 v1.5 的数据一致性、故障处理和验收口径。本文为设计稿，未代表四个仓库已实施或通过验收。

适用于 `modbus-ai-studio`、`s7-ai-studio`、`opcua-ai-studio` 和 `serial-tool`（CommBox）的桌面应用与 Web 服务端。

## 一、设计决策与适用边界

四个项目拟统一采用纯 Go 驱动 `modernc.org/sqlite v1.60.1`（驱动名 `sqlite`），使用本机文件系统上的 WAL 数据库、单写连接和有界读池。驱动统一的主要收益是简化跨平台构建。目标平台逐项编译并运行记录器测试；Web 模式指服务器持有本地数据库。参见[驱动版本文档](https://pkg.go.dev/modernc.org/sqlite@v1.60.1)和 [SQLite WAL 文档](https://sqlite.org/wal.html)。

采集优先。队满允许拒收，新入队记录由进程内缓冲暂存，事务提交后才计为已写入。进程崩溃可能损失尚在内存的记录。`synchronous=NORMAL` 在 WAL 模式下还可能在掉电时损失最近提交的事务；有掉电耐久要求的部署采用 FULL 并单独压测。参见[同步级别说明](https://sqlite.org/pragma.html#pragma_synchronous)。

| 项目 | 初始设计值 | 验证口径 |
| --- | --- | --- |
| 突发输入 | 10,000 条/秒 | 记录突发时长、帧长分布、实际提交速率、拒收量及提交延迟 |
| 滚动阈值 | 50 MB（50,000,000 字节） | 按批提交后检查逻辑页数 × 页大小，允许跨过阈值；另监测主库、WAL 和临时文件的实际占用 |
| 压缩与打开时间 | 默认 gzip，可选 zstd | 用各协议真实样本分别报告压缩比、冷解压和热缓存打开耗时 |
| AI 诊断包 | 默认最多 100,000 字节 | 按最终 UTF-8 序列化字节计数；截断时保留统计和截断标记 |

### 版本差异与统一口径

| 事项 | v1.6 采用的规则 |
| --- | --- |
| 吞吐、锁等待和打开速度 | 保留每秒 10,000 条的突发测试目标；旧稿中的驱动速度倍数、压缩后 5–10 MB、毫秒级打开和“零锁冲突”均不作保证。 |
| 队列、提交和关闭 | 队满只拒收新记录并可见计数；已接收不等于已提交，不忽略写入或关闭错误。 |
| 切库与封存 | 先准备并验证新卷，再切换；旧卷检查点受阻时保留原库和 WAL，不先关旧库再尝试新建。 |
| 保留上限 | 归档默认 10 份，解压缓存默认 3 份；测试时可将归档上限设为 3，二者不是同一个配置。 |
| AI 和数据保护 | 保留 `.ai.json` 与只读追查能力；默认不发送设备地址或原始载荷，用受限查询接口替代任意 SQL。 |
| RTT | UTC 事件时间继续用毫秒；时长独立用微秒整数 `rtt_us`，保留现场亚毫秒读数。 |

## 二、连接池与在线查询

| 配置 | 写池 | 桌面读池 | Web 服务端读池 |
| --- | --- | --- | --- |
| 最大连接数 | 1 | min(4, CPU 数) | min(8, CPU 数) |
| 最大空闲数 | 1 | min(2, 最大连接数) | min(4, 最大连接数) |
| 空闲回收 | 关闭 | 5 分钟 | 3 分钟 |

三个池均不设连接寿命上限。先用文件 URI 编码绝对路径，再由驱动 DSN 为每条连接设置 `busy_timeout=5000` 等连接级选项。写池开启外键，初始化时验证实际 journal_mode 为 wal 并完成迁移；随后以 `mode=ro` 和 `query_only=ON` 打开读池。两个池均须用有超时的 PingContext 验证后再对外服务。Windows 初始配置显式关闭 mmap，Linux 服务端的 64 MiB mmap 作为压测选项。

**连接初始化与边界。** 在打开任何连接前启用 `sqlite.StrictPragmas(true)`，DSN 的连接级选项仅由代码中的固定选项和校验后的配置生成。建议初始写/读缓存分别为 `cache_size(-16000)` / `cache_size(-8000)`，`temp_store=MEMORY` 为可测默认值，Web 压测需计入多连接累计内存。配置生效和连接验证失败时关闭已打开的池并停止启动。参见[固定驱动版本的 StrictPragmas API](https://pkg.go.dev/modernc.org/sqlite@v1.60.1#StrictPragmas)。

读回调持有当前分卷的读锁直至消费并关闭 Rows，检查迭代错误，默认限时 3 秒。所有写事务也必须持有对应分卷的使用权直至提交或回滚。记录池等待次数和等待时长的区间增量、长读事务、WAL 大小及检查点结果。单写池可以串行化本进程写入，外部进程和长读事务仍可能引起锁等待。

DBeaver、Navicat、DB Browser for SQLite、DataGrip 等外部工具按目标版本测试，以只读方式连接；活跃库遇到权限或 WAL 文件组访问问题时，优先打开经过校验的快照或已封存的只读副本，不直接复制活跃库主文件。在线导出使用独立维护连接在同一分卷使用期内执行参数化的 `VACUUM INTO ?`，写入新建的临时目标；校验成功后发布，失败则清理临时文件。导出期间监测 WAL 增长与入队拒收量。参见[一致性快照说明](https://sqlite.org/lang_vacuum.html#vacuuminto)。

## 三、批量写入与关闭

1. 默认队列容量 4,096 条，累计 100 条或距上次刷新 150 毫秒时提交。事件、原始载荷和触发器维护的计数共用一个事务。Enqueue 返回已接收、队满或已关闭，让调用方能够区分拒收原因。
2. 仅在确认提交后释放批次。已确认回滚的瞬时错误可有限退避重试；重试用尽或遇到磁盘满时保留失败批次、停止接受新数据并上报原因和条数。提交结果不确定时停止自动重放，按稳定采集标识核对后恢复，避免重复写入。
3. 关闭时先在同一同步机制内停止接收，再排空已接收记录、提交末批、等待写协程退出，最后关闭连接。超时或写入失败时向调用方返回错误及未提交条数。正常关闭后应满足“已接收 = 已提交”，故障退出时分别展示已提交、确认未提交和结果待核对数量。

建议记录 `accepted`、`rejected_full`、`rejected_closed`、`committed`、`uncommitted`、`outcome_unknown` 及队列水位和提交延迟。若选用稳定采集标识做自动对账，必须在试点中确认持久化标识、重启后定位方式和唯一性规则；在该能力验收前，将提交结果不确定的批次留待人工核对，不自动重放。

## 四、数据模型、检索与视图

`session_uid` 标识跨卷业务会话，整数 `session_id` 和 `event_id` 只在卷内有效。持久化游标和按需加载载荷须携带分卷 ID。时间存 UTC Unix 毫秒；界面可按本地时区显示。RTT 用 `rtt_us INTEGER`（微秒）；未测量存 NULL，实测 0 µs 参与统计。界面可按量级显示 µs 或 ms。迁移旧库：已确认是整数毫秒的旧 RTT 乘以 1,000；原 NULL 保持 NULL，不虚构旧库已丢掉的亚毫秒精度。原始字节单独存放，列表只查热表，详情页才读取 BLOB。

下列 DDL 针对新库。记录器对 events 采用追加写入，计数表示本卷事件条数（含 SYS），异常表示 status 不等于 SUCCESS。历史修复如需逐条删除或修改事件，须在同一事务重算受影响会话的计数。跨卷汇总按 session_uid 合并，平均 RTT 按有效 RX 样本数加权。

```sql
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS sessions (
    id           INTEGER PRIMARY KEY,
    session_uid  TEXT    NOT NULL UNIQUE,
    protocol     TEXT    NOT NULL CHECK (protocol IN ('modbus','s7','opcua','serial','tcp','udp','http')),
    target       TEXT    NOT NULL,
    config_json  TEXT    NOT NULL DEFAULT '{}',
    started_at   INTEGER NOT NULL,
    ended_at     INTEGER,
    total_frames INTEGER NOT NULL DEFAULT 0,
    error_frames INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE IF NOT EXISTS events (
    id          INTEGER PRIMARY KEY,
    session_id  INTEGER NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    request_id  TEXT    NOT NULL DEFAULT '',
    direction   TEXT    NOT NULL CHECK (direction IN ('TX','RX','SYS')),
    status      TEXT    NOT NULL DEFAULT 'SUCCESS',
    created_at  INTEGER NOT NULL,
    rtt_us      INTEGER CHECK (rtt_us >= 0),
    payload_len INTEGER NOT NULL DEFAULT 0,
    summary     TEXT    NOT NULL DEFAULT '',
    meta_json   TEXT    NOT NULL DEFAULT '{}'
) STRICT;

CREATE TABLE IF NOT EXISTS event_payloads (
    event_id  INTEGER PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
    raw_bytes BLOB    NOT NULL
) STRICT;
```

### 索引

```sql
CREATE INDEX IF NOT EXISTS idx_sessions_proto_start ON sessions(protocol, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_events_sess_id       ON events(session_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_events_created_id    ON events(created_at, id);
CREATE INDEX IF NOT EXISTS idx_events_sess_req      ON events(session_id, request_id) WHERE request_id != '';
CREATE INDEX IF NOT EXISTS idx_events_sess_err      ON events(session_id, id DESC) WHERE status != 'SUCCESS';
CREATE INDEX IF NOT EXISTS idx_events_sess_dir      ON events(session_id, direction, id DESC);
```

### 全文检索与分卷计数

```sql
CREATE VIRTUAL TABLE IF NOT EXISTS events_fts USING fts5(
    summary,
    content='events',
    content_rowid='id',
    tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS trg_events_fts_ai AFTER INSERT ON events BEGIN
    INSERT INTO events_fts(rowid, summary) VALUES (new.id, new.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_fts_ad AFTER DELETE ON events BEGIN
    INSERT INTO events_fts(events_fts, rowid, summary) VALUES ('delete', old.id, old.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_fts_au AFTER UPDATE OF summary ON events BEGIN
    INSERT INTO events_fts(events_fts, rowid, summary) VALUES ('delete', old.id, old.summary);
    INSERT INTO events_fts(rowid, summary) VALUES (new.id, new.summary);
END;

CREATE TRIGGER IF NOT EXISTS trg_events_session_cnt AFTER INSERT ON events BEGIN
    UPDATE sessions
    SET total_frames = total_frames + 1,
        error_frames = error_frames + CASE WHEN new.status != 'SUCCESS' THEN 1 ELSE 0 END
    WHERE id = new.session_id;
END;
```

### 数据访问契约

| 接口 | 统一行为 |
| --- | --- |
| `InsertEventsBatch(ctx, batch)` | 一批使用同一事务，提交前不确认写入；每卷按 `session_uid` 解析卷内 ID。 |
| `QueryEventsCursor(ctx, filter)` | 游标包含卷 ID 和事件 ID；支持会话、方向、异常及时间筛选，热表查询不读 BLOB。 |
| `GetEventPayload(ctx, volumeID, eventID)` | 只有详情或经授权的导出读取冷表；按卷定位，不把相同整数 ID 跨卷混用。 |
| `SearchEventsFTS(ctx, filter)` | 将查询作为绑定值传入并限制结果与执行时间；导入旧卷后先执行 FTS rebuild。 |
| `OpenUnifiedDB` / `WithRead` | 初始化、迁移、读写池验证顺序固定；在回调内消费游标、关闭 Rows，引用不得逃出回调。 |
| `ExportSnapshot` / `OpenArchiveReadOnly` | 导出和归档打开统一经快照/解压校验，临时路径与活跃数据库隔离。 |

### 管理工具视图

```sql
CREATE VIEW IF NOT EXISTS v_events_readable AS
SELECT
    e.id, s.session_uid, s.protocol, s.target,
    datetime(e.created_at / 1000, 'unixepoch', 'localtime') || '.' || printf('%03d', e.created_at % 1000) AS local_time,
    e.request_id, e.direction, e.status, e.rtt_us, e.payload_len, e.summary, e.meta_json,
    COALESCE(hex(p.raw_bytes), '') AS payload_hex
FROM events e
JOIN sessions s ON s.id = e.session_id
LEFT JOIN event_payloads p ON p.event_id = e.id;

CREATE VIEW IF NOT EXISTS v_session_stats AS
SELECT
    s.id AS session_id, s.session_uid, s.protocol, s.target,
    datetime(s.started_at / 1000, 'unixepoch', 'localtime') AS started_time,
    s.total_frames, s.error_frames,
    CASE WHEN s.total_frames > 0 THEN round(s.error_frames * 100.0 / s.total_frames, 2) ELSE 0.0 END AS error_rate_pct,
    round(AVG(e.rtt_us), 2) AS avg_rtt_us,
    MAX(e.rtt_us) AS max_rtt_us
FROM sessions s
LEFT JOIN events e ON e.session_id = s.id AND e.direction = 'RX'
GROUP BY s.id;

CREATE VIEW IF NOT EXISTS v_recent_errors AS
SELECT
    e.id, s.session_uid, s.protocol, s.target,
    datetime(e.created_at / 1000, 'unixepoch', 'localtime') AS local_time,
    e.status, e.rtt_us, e.summary
FROM events e
JOIN sessions s ON s.id = e.session_id
WHERE e.status != 'SUCCESS'
ORDER BY e.id DESC
LIMIT 500;
```


列表按 session_id 和 id 倒序游标翻页；异常筛选使用与部分索引相同的谓词。FTS5 查询绑定参数。旧库创建外部内容索引后执行 rebuild 并验证历史数据可检索。外部工具对普通视图、STRICT 表和 FTS5 的支持按具体版本验收。

## 五、分卷切换、封存与恢复

1. 单一写协程在批次提交后决定是否切库。在切换锁内复查当前卷与阈值，用唯一卷 ID 和独占创建生成候选文件，避免同秒重名。建立连接、迁移、为所有活跃 session_uid 创建本卷记录，并取得新整数 ID。初始化失败时继续使用旧卷，报告失败。
2. 读写回调均完成后，在独占锁内原子发布新的活跃卷清单并切换内存引用。排队记录携带业务会话标识，写入时解析当前卷 ID。旧卷进入待封存队列；重启按持久化清单选择活跃卷，未发布的候选卷单独核对。
3. 旧卷停止写入后，关闭应用读池，用有超时的 QueryRowContext 读取 `PRAGMA wal_checkpoint(TRUNCATE)` 的 busy、log、checkpointed 三列。遇到错误或 busy 非零时，保留旧库及 WAL 文件组并重试。仅在检查点成功、连接正常关闭并确认旧卷无其他写入者时，才可将主文件作为独立归档源。[检查点结果语义](https://sqlite.org/pragma.html#pragma_wal_checkpoint)
4. 有界后台任务将归档写入同目录临时文件，关闭压缩流、同步落盘并验证解压校验和与源文件一致，再原子发布。只有在归档持久化并登记后才淘汰旧源库。重启时按卷 ID 恢复待封存任务。默认保留最近 10 个成功归档，清理同步处理配套摘要，跳过正在使用的卷。
5. 打开归档时流式解压，设置大小上限并验证校验和。相同归档的并发请求共用一次解压；缓存默认保留最近 3 个，读句柄释放后才可淘汰。磁盘预算包含活跃卷、待封存卷、压缩临时文件及解压缓存。

如启动时发现已有旧版超大单库，先识别 schema 和 WAL 状态。将其按旧版历史卷只读保留；若需整理为独立文件，使用一致性快照或经验证的检查点。不得复制或删除仍在使用的 WAL 文件组。到达归档占用上限时先清理可安全淘汰的归档，不能淘汰时报告磁盘压力，不删除仍有读者或待校验的数据。

## 六、AI 诊断包与查询边界

封存成功或由用户手动发起时，可在本地生成 `.ai.json`；生成不等于外发。适用时在归档清单记录摘要文件与卷 ID 的对应关系。每个包包含格式版本、分卷 ID、UTC 时间范围、会话统计、按频次排序的前 20 个异常组，以及最多 10 个故障窗口。按本卷全量 events 统计异常组及首次、末次时间；v_recent_errors 仅供界面浏览最近 500 条。窗口限制在同一会话，取异常前后各 5 条事件，优先使用 request_id 关联请求与响应。

默认隐藏设备地址和原始载荷，显式选择后按字段和字节限额加入。诊断接口提供参数化的会话统计、异常分组、游标翻页和故障窗口查询；每次限制分卷、会话、查询时长、200 行及响应字节数。证据不足时返回缺少的记录，诊断结论应能定位到卷 ID 和事件 ID。

## 七、四仓库迁移

以下依赖现状沿用原稿，实施时以各仓库当前 go.mod、构建标签和 CI 配置为准。

| 仓库 | 依赖与代码改造 | CI / 构建同步改动 |
| :--- | :--- | :--- |
| `modbus-ai-studio` | `mattn/go-sqlite3` 替换为 `modernc.org/sqlite v1.60.1`；接入桌面/Web 分档连接池、整型 `session_id`、冷热分离表、`RotatingStore` 与 `.ai.json` | `test.yml` 的 `nocgo-only`（Linux ARM64）加入 `internal/recorder` 测试 |
| `s7-ai-studio` | 移除 `mattn/go-sqlite3` 与双驱动条件编译分叉；接入统一连接池、视图、分卷与压缩与 `.ai.json` | 桌面端与 `CGO_ENABLED=0` 共用同一套 `recorder` 测试 |
| `opcua-ai-studio` | 移除 `mattn/go-sqlite3`，统一用 `modernc.org/sqlite` 内置 FTS5；接入外部内容表、`ProfileWebServer` 读池与 `.ai.json` | 移除 `test.yml` / `publish-release.yml` 中 Windows 专用的 `-tags "fts5"` 分叉 |
| `serial-tool` | `modernc.org/sqlite` 升至 `v1.60.1`；接入 `ProfileDesktop` 连接池、冷热分离表、50 MB 切库压缩与 `.ai.json`（对接 `commbox-ai-analyze`） | 配合新增 `ci.yml` 在 Linux `-race` 与 Windows 上跑通记录器单测 |

先用各仓库旧版样库制作一致性备份，记录会话数、事件数、异常数和载荷校验和。新卷使用新结构；历史卷按版本只读打开。需要转换历史数据时，在副本内按旧会话键建立整数 ID 映射，完成复制、FTS 重建、计数核对及 foreign_key_check 后才发布。保留旧版可读副本作为回退入口；回退前封存新版本产生的卷并单独登记，避免覆盖新增记录。

### 推荐落地顺序

优先用已采用纯 Go 驱动的 CommBox 验证记录器，在真实项目路径及测试数据上跑通关闭对账、切库恢复和外部工具只读。若 S7 已有进行中的改造分支，先按本规范核对差异，避免重复做驱动迁移。随后在每个仓库的独立分支实施并验收；Modbus 和 OPC UA 单独追加 Web 并发和跨平台安装包验收。

## 八、验收与发布条件

| 场景 | 操作 | 通过条件 |
| --- | --- | --- |
| 亚毫秒精度 | 写入 82 µs、104 µs、0 µs 和未测量样本 | 分别保留原值和 NULL；统计按有效 RX 样本，未测量不计入。 |
| 构建与兼容 | 各仓库运行 go vet、CGO_ENABLED=0 记录器测试，并在支持的平台单独运行 race 测试 | 每个发布目标通过构建；目标机器可建库、写入、全文检索并读取旧样库 |
| 数据一致性 | 并发采集和关闭，注入队满、事务失败、磁盘满 | 正常排空后逐条对账；故障可见且待核对批次可定位，无静默丢弃 |
| 切库与重启 | 将阈值降至 1 MB，多会话跨卷持续读写；在候选卷初始化、清单发布、压缩各阶段中断 | 恢复后仅一个活跃卷，跨卷会话可追踪，已提交事件无遗漏和重复 |
| 检查点受阻 | 外部只读连接保持旧快照，切库后再释放 | 受阻期间保留源文件组；释放后归档可独立打开，末批记录和载荷一致 |
| 查询与性能 | 各协议样本以 10,000 条/秒输入，记录持续时长、设备、磁盘、PRAGMA、帧长和并发数 | 报告提交吞吐、拒收数、p95/p99 延迟、WAL 峰值和空间占用；用 EXPLAIN QUERY PLAN 验证分页和异常索引 |
| 外部工具与 AI | 以目标版本管理工具读取活跃库及解压归档；构造超过 500 条异常和超长载荷 | 三个视图可读，全卷统计与基础表一致，包大小符合上限，默认导出无原始载荷，结论可回到具体事件 |

## 九、来源与评审待确认

- [v1.4 原始设计报告](https://docs.google.com/document/d/1bp9M4k4OPLctpuOQQO-R4e3a5kk6aEv3/edit)：沿用连接池分档、核心 API、外部工具视图、滚动压缩和四仓迁移要求。原稿中的并发示例不直接复用，以本文事务和分卷交接契约为准。
- [v1.5 技术评审稿](https://chatgpt.com/library?file_id=libfile_ac5a75e37134819190c41f527fcd68e1&account_id=personal)：沿用提交语义、WAL 检查点、只读旧库迁移、全卷异常统计和默认脱敏。
- 实施前定案：各仓实际发布平台与旧库样本；各协议实际帧长和突发时长；磁盘峰值与拒收预算；是否有部署必须使用 `synchronous=FULL`。分别记录通过基准，不替未实测平台承诺兼容。