# 图片识别结果采集与人工纠错

## 启用与部署

配置了 `db.database` 时，图片 API 默认开启结果采集。也可在 `[image.filter]` 显式设置 `recordResults=true` 或 `false`。仅采集成功且调用方提供了 `url` 的 `POST /api/image/filter` 请求；CLI、仅上传文件的请求、失败的推理均不写入结果表。

审核页面使用独立 Basic Auth，第三方检测 API 的 Bearer Token 无法查看或修改审核数据。在 `.app.toml` 中配置：

```toml
[db.table]
prefix="ifk"

[image.filter]
model="/path/to/artwork_fp32"
recordResults=true

[image.review]
enabled=true
username="image-review-admin"
password="替换为至少16个字符的独立管理密码"
```

数据库连接继续使用已有 `[db]` 配置。审核用户名最长 128 个字符，不能包含冒号或首尾空白；密码为 16–256 个字符。通过 HTTPS 访问管理页面。默认 `image.review.enabled=false`，关闭审核页面不会停止已启用的结果采集；关闭采集也可继续审核已保存的历史记录。

首页 `/`、图片检测 `/image-filter` 和 OCR `/ocr` 也使用同一组 `image.review.username/password` 进行 Basic Auth。即使 `image.review.enabled=false` 或未配置数据库，这组账号仍用于保护页面；账号缺失或不合法时这些页面返回 503，服务和对外 API 仍可运行。配置中心继续使用自己的 `configcenter.username/password`。已有 `/api/*` 的 Bearer Token 和 `/config-center/api/runtime/*` 的 `X-API-Key` 鉴权保持原有行为，页面密码不能替代接口凭据。修改账号后重启应用生效。

首次部署或尚未应用既有表迁移时，先执行迁移；已有完整结果表的十分类升级无需新增迁移。前端及 Go 二进制按以下顺序构建：

```bash
atlas migrate validate --env local
atlas migrate apply --env local
cd storage/ui
npm ci
npm run build
cd ../..
go build
```

Atlas 命令需要对应的 `DB_DEV_*` / `DB_LOCAL_*` 环境变量。仓库的 Atlas HCL 当前使用 `ifk_` 表前缀，必须与应用的 `[db.table].prefix="ifk"` 一致；其他前缀需同步调整 HCL，再生成迁移。生产环境使用对应的 `--env prod`。

迁移目录保留空 baseline，随后由 `20261104100407_config_center.sql` 创建配置中心的三张表，由 `20261104100450_image_review.sql` 创建图片结果表。当前 Atlas 只管理这四张业务表，不包含认证占位表。空库按顺序应用即可。**对于已经通过其他方式创建配置中心表、尚未采用此迁移历史的数据库**，先核对其配置中心表与 `config_center` 迁移完全一致，随后才可使用下面的 baseline 方式跳过配置中心表创建、应用图片结果表迁移：

```bash
atlas migrate apply --env local --baseline 20261104100407
```

不要在缺少基础表或结构不一致的数据库上直接设置此 baseline。启用采集但未迁移结果表时，服务启动检查会失败。`serve` 和 `image-filter serve` 均支持采集；后者继续不初始化 Redis / Queue。无数据库的纯推理部署可显式关闭 `recordResults`。

`20261104114005_drop_prediction_json.sql` 删除冗余的 `prediction_json` 列，保留原始类别、置信度及所有人工标注。已有环境升级时先备份该表，停止旧服务，执行迁移后启动新二进制；旧版本仍会读写该列，不能与此次删列同时使用。历史初始化迁移保持原样，新环境按完整迁移顺序创建后删除该列。

这次清理调整的是尚未发布的初始化迁移草稿。此前在本地验证时创建的认证占位表继续保留，移除 HCL 不会执行删除表的 SQL。若其他环境已应用旧草稿，需备份并核对迁移记录后再同步历史；已经发布的迁移不应照此重写，也不要通过删除业务表来绕过校验。

## 数据与写入规则

结果表为 `ifk_image_predictions`，通过 GORM 的全局数据库连接池访问。

应用连接同时设置驱动 `loc=UTC` 和 MySQL 会话 `time_zone='+00:00'`，每个新建连接均生效；数值偏移不依赖 MySQL 时区表。`TIMESTAMP` 时间按 UTC 读取并通过带时区的 JSON 返回，页面再按浏览器本地时区显示。升级后需重启应用以重建连接池，无需修改 MySQL 全局时区或执行表结构迁移。

| 列 | 用途 |
| --- | --- |
| `id`、`created_at`、`updated_at` | 记录标识与时间 |
| `url`、`url_sha256` | 调用方提供的来源 URL 及其哈希 |
| `sha256` | 实际检测的原始图片字节 SHA-256 |
| `model_sha256` | 默认 libvips 路径为模型 SHA-256；显式 Go 比较路径使用模型与预处理 profile 的组合摘要，区分检测身份 |
| `label`、`confidence` | 模型预测及获胜类别概率；仅显式历史重新分类任务允许覆盖 |
| `correction` | 独立人工标签；空字符串表示未标注 |
| `reviewer`、`reviewed_at`、`revision` | 管理员用户名、标注时间（Unix 毫秒）、并发修改版本号 |

每个 `(URL 哈希, 图片内容哈希, 模型哈希)` 组合只保存一次，重复调用或命中推理缓存仍会执行一次幂等插入，保证采集不受缓存影响。重复插入保留首次预测，不覆盖已有人工标签。相同 URL 的图片内容或模型版本变化时会产生新记录。

通过 CLI 参数或 API 路径选择后端时，每个请求都携带独立的检测身份，避免两条路径的不同预测被合并；两个后端的启动日志 `prediction_sha256` 对应表中身份，`model_sha256` 对应实际 ONNX 文件摘要，组合规则见[图片预处理后端对比](IMAGE_PREPROCESS_BACKENDS.md)。

上传文件与 URL 同时提交时，继续使用**上传文件的字节**进行检测和哈希计算，URL 仅为来源标识，不会为推理再次下载。仅提交 URL 时下载一次并复用该次推理结果入库。

启用采集后，带 URL 的 API 请求只有写入成功才返回 HTTP 200；存储失败返回 HTTP 503，提示 `image result storage unavailable`。客户端可有限次数退避重试，唯一索引避免重复记录。写入为一个原子 INSERT，无额外预读、无逐请求模型初始化、无后台丢失窗口；数据库操作受请求上下文及五秒上限约束。采集与审核的 SQL 日志使用参数占位符，不输出来源 URL 或管理员信息。

数据库继续通过现有的 `label`、`confidence` 等字段保存结果，不保存 `class_id`、`label_id`、`class_name`，也不保存完整推理 JSON 或各类别概率向量。列表与单图详情读取原有类别和置信度，页面按标签映射中文名称。第三方检测 API 和 CLI 的实时响应仍包含类别编号、名称、完整标签和概率。审核类型统一由 `services/imagereview.Labels()` 定义，当前为下列十类；旧 `0_invalid` / `1_valid` 记录和人工标签保持不变，筛选仍可选择旧类别，旧客户端提交这些标签也继续被接受。

以下是实时推理响应的类别映射参考，不代表新增数据库列：

| 数组索引 `class_id` | 业务编号 `label_id` | `label` | `class_name` |
| --- | --- | --- | --- |
| 0 | 0 | `00_invalid` | 无效 |
| 1 | 1 | `01_valid` | 有效 |
| 2 | 3 | `03_childish` | 幼稚 |
| 3 | 4 | `04_paper` | 纸绘 |
| 4 | 5 | `05_other_app` | 其它绘画APP |
| 5 | 6 | `06_professional` | 专业 |
| 6 | 7 | `07_stolen` | 盗图 |
| 7 | 8 | `08_screenshot` | 截图 |
| 8 | 9 | `09_sensitive` | 敏感图 |
| 9 | 10 | `10_photo` | 普通照片 |

十分类升级不修改数据表，不新增迁移。新推理直接将 `00_invalid`、`03_childish` 等实际类别写入现有 `label` 列，保留原来的唯一索引、幂等写入和人工标注规则；不回填、不重命名或重新分类历史记录。

只保存来源与结果，不存原始图片文件。页面从来源 URL 加载预览，不执行新的模型推理。请使用稳定的图片地址；URL 失效或内容变化可能影响人工复核，后续生成训练集时应将下载内容与保存的 `sha256` 核对。文件附带的 URL 来自调用方，服务不会验证它与远端内容一致。

## 页面操作

- `/image-review`：图片网格列表。支持模型预测类型、人工标注类型、置信度上下限、未标注 / 已标注筛选；支持最新、最早、置信度升序、置信度降序。每张卡片直接提供全部十类的快捷纠正按钮和独立的「采用模型结果」，点击即保存，并仅高亮一个当前分类（人工标注优先，未标注时使用模型预测），其余分类按钮为中性样式；成功后就地更新同 URL 的卡片，保持当前筛选、分页和滚动位置。点击图片可打开大图预览与审核弹窗。
- `/image-review/review`：单图标注。使用相同筛选条件选择范围，每次只显示一张图片，提供十类纠错按钮；保存成功后自动切换下一张。「采用模型结果」会将当前显示的模型类别保存为人工标签并记录为已审核，保存成功后才进入下一张，不再使用「跳过此图」的歧义名称。分类工作台也支持十类概率及历史筛选，其它类别使用中性样式，不自动视为有效或无效。

人工标注类型独立于预测类型，两个条件同时选择时取交集。选择具体人工类型会将页面状态切换为「已标注」；改选「未标注」时清空人工类型，修改草稿后仍需点击应用筛选。人工筛选只匹配 `correction`，不使用未标注图片的模型预测作为替代；通过「采用模型结果」保存的人工标签也包括在内。支持当前十类及历史二分类标签，按保存的原始标签精确匹配。例如 `?correction=10_photo` 查看人工标为普通照片的记录，`?label=00_invalid&correction=10_photo` 查看模型预测无效、人工标为普通照片的交集。分页、页码跳转和「逐张标注」链接保留已应用的人工类型。纠正后不再匹配该人工类型的同 URL 卡片会在保存成功后移除，保存失败时保留原卡片。

概率输入使用 0–100%，对应原始预测的 `confidence`，上下限均包含边界。它是模型获胜类别的概率，不会随着人工纠错改变。列表每页 24 条，连续上一页 / 下一页使用游标分页，置信度相同时以 ID 确定顺序。支持输入页码跳转，按当前筛选计算 `offset=(页码−1)×24`，前后端均限制 `offset≤20000`，因此最多直接跳至第 834 页（offset=19992）；更深记录可继续使用下一页，游标浏览不受此页码范围限制。跳转起点前一页使用同样受限的 offset 定位。每次仅执行一个 SELECT，最多返回 25 条来判断是否还有下一页，不进行全量 COUNT；超出当前数据范围时显示空页，可返回上一页或改用其他页码。标注或其他写入会改变筛选结果，页码定位反映查询时的数据，不提供冻结快照。

逐张页支持快捷键：数字 `1–9`、`0` 按按钮显示顺序选择十个类别，`Enter` 采用模型结果。编辑筛选输入框、选择框、可编辑文本、操作按钮或按住修饰键时不会触发全局标注快捷键；保存和加载期间也不会重复提交。数字提示显示在对应分类按钮旁。

列表点击图片在当前页面打开大图与类型选择弹窗，打开、取消、Escape 或点击遮罩关闭不写数据。弹窗内保存成功后关闭。点击「逐张标注」可在整个筛选范围中逐一处理。确认模型判断正确时，可使用列表的「采用模型结果」或逐张页的「采用模型结果」：两者均将所选记录的原始模型类别写入独立人工标签，记录为已审核，逐张页随后切换下一张。在「未标注」筛选下，同 URL 已完成的卡片会一起移除。

操作结果通过右上角悬浮 Toast 显示，不占用列表或弹窗的布局空间。成功提示三秒后自动消失；连续操作更新同一条提示。失败提示保留至关闭或重新加载，提供重新加载入口；大图弹窗内也能显示。

每次标注只更新人工列，提交时携带读取到的 `revision`。同一完整 URL（按 `url_sha256` 匹配）的所有已有识别记录在同一事务内覆盖 `correction`、`reviewer`、`reviewed_at`，并分别递增 `revision`；重复标记、纠错与采用模型结果均遵循此规则，不新增审核记录，保留各自的模型预测与内容摘要。不同 URL 独立审核，不合并查询参数或大小写。同 URL 后续采集到的新内容或新模型记录仍是未标注记录，下一次审核时统一更新。

审核事务先查询同 URL 的最早 ID，再以该主键加排他锁，随后对所选记录执行版本条件更新，最后批量更新其余同 URL 记录。所有审核入口遵循同一锁顺序；该锁依赖识别记录不删除、不修改身份字段。任一步失败整体回滚，数据库上下文保留五秒上限，无外部调用。现有身份唯一索引的 URL 哈希前缀支持查找与更新，无需修改表结构。

如果其他管理员已经修改该 URL 的记录，返回 HTTP 409 并保留当前图片；点击 Toast 中的「重新加载本页」或「重新加载记录」获取新版本后再决定是否修改。写入失败不跳到下一张。写入成功但下一张加载失败时，页面明确提示标注已保存，可重试加载，不重复写入上一条标注。

人工复核后的训练候选可从独立字段查询，例如：

```sql
SELECT url, sha256, model_sha256, label AS predicted_label,
       confidence, correction AS training_label, reviewer, reviewed_at
FROM ifk_image_predictions
WHERE correction <> '';
```

## 人工标注数据集统计

`/image-review` 顶部显示各人工标签和已标注总量，**按完整图片 URL 的 SHA256 去重**，同一 URL 的不同内容 / 模型历史记录不重复计数。只统计 `correction` 中支持的当前十类及历史二分类，不使用模型标签补足未标注图片。统计为全库快照，不随列表筛选、排序或分页变化，采用模型结果生成的人工标签也包括在内。类别分别去重，总数通过全局 DISTINCT 汇总；若导入的历史数据存在同 URL 标签冲突，总数仍只计该 URL 一次。

`GET /image-review/api/statistics` 返回 `data.statistics`，含 `total`、`classes`（`label` / `count`）及 `generated_at`，继续使用审核 Basic Auth 和 HTTP no-store。统计单独加载，失败时不会阻止列表或把已成功的标注报告为失败。当前页面连续标注后等待 350ms 合并一次统计刷新，也可点击「刷新统计」。

冷缓存执行一个仅引用 `correction`、`url_sha256` 的聚合 SELECT：`COUNT(DISTINCT url_sha256)`，按 `correction WITH ROLLUP` 同时生成类别和全局去重总数。[MySQL 分组汇总说明](https://dev.mysql.com/doc/refman/8.0/en/group-by-modifiers.html)。新增 `(correction, url_sha256)` 覆盖索引 `idx_image_prediction_correction_url`，保留已有 `(correction, confidence)` 索引服务分页筛选；两个索引的第二列不同，不能相互代替。不读取 URL 文本、图片、人工审核人或概率向量。

升级前应用新增迁移 **`20261123090000_image_statistics_index.sql`**（默认 `ifk_` 表前缀）。本次只增加索引，不新增列、不重写已有标注。迁移由项目已有 Atlas MySQL HCL 差异 / 规划器离线生成，并通过目录校验；未连接数据库执行迁移或 EXPLAIN。实际访问计划和生产 30 万条数据的耗时仍需在部署数据库验证，预期使用新增覆盖索引；不能把 LIMIT 或缓存命中耗时作为冷查询扫描成本。

每个 `ImageStore`（进程内共享）仅缓存一个全局结果，TTL 30 秒，不连接 Redis。并发未命中合并为一个请求拥有的查询，数据库查询、等待及重试共用最多 5 秒上下文；错误不缓存，空数据结果正常缓存。缓存持有最多 12 类及一个汇总，返回时复制数组，过期按访问惰性刷新，无后台定时器或无界 key 集合。

标注事务提交成功后立即递增缓存版本并失效；冲突、回滚或提交失败不失效。失效期间尚未完成的旧查询不能回填缓存，读取会在原超时预算内重新获取。失效不执行 SQL 统计，不增加标注事务时长或提交后的额外数据库往返。普通图片采集只插入未标注行，历史重新分类不修改人工标签，因此两者不触发无意义的统计失效。

本地缓存不跨进程同步：其他容器或外部 SQL 修改最多受 30 秒 TTL 影响，刷新页面 / 统计会读取所在进程的当前缓存。需要所有副本立即可见时，应采用另行设计的共享失效机制；此功能按要求仅使用进程本地缓存。

## 管理接口

以下接口均位于独立 Basic Auth 管理范围，使用标准 `status/message/data` 响应封装：

| 方法与路径 | 用途 |
| --- | --- |
| `GET /image-review/api/statistics` | 返回按 URL 去重的全局人工标注数量 |
| `GET /image-review/api/results` | 返回 `data.page.items` 及 `data.page.has_more` |
| `GET /image-review/api/results/:id` | 返回 `data.record` |
| `PUT /image-review/api/results/:id/annotation` | 保存人工标签，返回 `data.saved=true` |

列表参数：`label`（模型预测标签）、`correction`（人工标注标签，留空不限制）、`min_confidence`（默认 0）、`max_confidence`（默认 1）、`review=all\|pending\|reviewed`、`sort=newest\|oldest\|confidence_asc\|confidence_desc`、`limit`（1–100，默认 24）。下一页使用上一页最后一条记录的 `after_id`、`after_confidence`，保持其原始精度，并保持相同筛选与排序。

人工类型 `correction` 须属于页面支持的当前或历史标签集合，未知类型返回 400。接口条件按 AND 组合，直接同时指定非空 `correction` 与 `review=pending` 不会匹配记录；页面通过筛选联动避免这种冲突。人工筛选复用既有 `correction` 字段及索引，不增加表结构或查询次数。

列表接口另接受可选的 `offset` 参数（0–20000，含边界），不得与非零 `after_id` 同时使用；非法偏移、整数溢出或混用分页模式返回 400。连续浏览继续只传 `after_id` / `after_confidence`。

标注请求须使用 `Content-Type: application/json`、`X-Requested-With: XMLHttpRequest`，JSON 为 `{"label":"0_invalid","revision":0}`。人工标签必须属于审核类型集合；管理员身份由 Basic Auth 获取。浏览器 Origin 存在时必须与本站点一致，反向代理应正确传递外部 Host 和 `X-Forwarded-Proto`。缺少管理凭据返回 401，跨站写入返回 403，参数错误返回 400，记录不存在返回 404，并发版本冲突返回 409，数据库失败返回 503。

## 验证

```bash
go test ./...
golangci-lint run ./...
golangci-lint run --enable-only=dupl ./...
cd storage/ui && npm run build
```

设置 `IMAGE_REVIEW_TEST_DATABASE=1` 和 `DB_LOCAL_*` 后，`go test ./db -run 'TestImage|TestConcurrentImage' -v` 额外验证真实 MySQL 的去重、模型隔离、同 URL 重复标注覆盖、同 URL 不同记录并发冲突、人工标注与四种游标排序。常规测试从已迁移的 `ifk_image_predictions` 克隆连接私有的临时表，使用单独连接池和回滚事务；并发测试使用独立随机命名的测试表及多个连接，完成后删除测试表。不写应用结果表。生产构建包含页面行为测试与生成 CSS 检查。

## 页面触发历史图片重新分类

访问 `/image-review`，点击导航中的 **历史重新分类**，或直接访问 `/image-review/reclassify`。使用现有审核管理员账号登录。此功能随审核页面和已加载的图片分类模型启用，不需要额外 CLI 命令，也不修改结果表或增加数据库列。页面必须勾选覆盖确认后才能开始。

任务只更新 `label`、`confidence` 和 `updated_at`；`correction`、`reviewer`、`reviewed_at`、`revision` 完整保留。保留每行原有的 URL、内容 SHA256、模型身份 SHA256 以及唯一键，避免多个历史模型版本产生唯一键冲突。因此，**任务更新后的 `model_sha256` 仍为该记录原始身份，不表示替换预测使用的模型**；本轮实际模型 SHA256 显示并保存在任务进度中。开始新一轮会替换上一轮进度文件，需要留存审计时先保存上一轮摘要。

处理路径：

```text
管理员确认 → 获取 MySQL 会话命名锁 → 固定 MAX(id) 和 COUNT(*)、当前模型 SHA256
  → 每批最多读取 25 条，按主键游标前进，不使用深 OFFSET
  → 检查任务锁 → 下载一张图片 → 核对历史内容 SHA256
  → 绕过推理缓存，复用已加载的 libvips / ONNX 模型完成一次分类
  → 按 ID + 原身份 + 锁所有权条件更新预测
  → 原子持久化断点 → 等待间隔 → 下一张
```

整轮只有一个图片工作线程，默认每张完成后不额外等待（**0ms**），页面可设置 **0–60000ms**。图片处理开始前发现前台图片过滤请求正在执行，会等待后重试；已执行的原生推理不会被抢占，OCR 与它仍共享机器资源。0ms 时直接处理下一张，不创建额外等待定时器；图片下载等待会让出 CPU，解码、推理及数据库和断点写入仍有各自耗时。间隔是可选节流参数，不是吞吐保证。已保存任务恢复时保留原间隔，新默认值只用于新任务。先用生产监控观察前台延迟、CPU、内存、数据库连接池等待和失败率，必要时在页面暂停任务。

每次图片处理上限 30 秒（同时受图片过滤器自身超时限制），下载或检测失败最多两次，连续失败 20 条自动暂停。源图片内容与原 SHA256 不一致时跳过，避免 URL 已替换或历史文件上传与 URL 不一致时修改错误的记录。执行失败和跳过都会推进游标；恢复只继续游标之后的记录，已越过的异常记录需要修复原因后重新开启全量任务。页面仅保留最近 50 个异常 ID 和原因，不保存 URL、图片数据或凭据。数据库、任务锁或断点异常会立即停止后续处理。

暂停、取消均不会回滚已提交的预测。关闭浏览器不会停止已接受的任务；容器重启后任务进入暂停状态，必须手动恢复。模型已改变的任务不允许恢复，应取消后以当前模型开始新一轮。任务启动时固定记录 ID 上限，之后插入的记录留待下一轮；重复保存同一历史身份不会恢复被覆盖的旧预测。进度文件和数据库提交之间发生崩溃时可能重放最后一条，更新具备幂等性。

任务使用现有数据库连接池，运行期间固定占用一个连接持有 MySQL 会话命名锁，所有批量读取、锁检查和更新都在这条连接上执行，**不保持跨下载或推理的事务、行锁**。配置的最大连接数至少为 2，为前台访问保留容量。相同数据库及表的任务通过 MySQL 命名锁互斥，防止不同容器同时运行；同一持久目录另外持有文件锁。数据库连接失效会停止任务，失效的锁连接不会归还池后继续处理。

默认断点目录为 `[storage].path` 下的 `image-reclassification`，Docker 示例对应 `/var/lib/inferkit/image-reclassification`，由现有数据卷持久化。运行用户需要对目录有写权限，文件按 `0600`、新目录按 `0700` 创建。任务状态上限 64KiB，只保留当前一轮和最多 50 个异常。持久目录不可用时只禁用维护功能并记录启动警告，正常分类、OCR 和审核 API 继续提供服务。可以在配置中关闭任务功能或指定专用持久目录：

```toml
[image.review.reclassify]
enabled=true
# directory="/var/lib/inferkit/image-reclassification"
```

控制接口均继承审核 Basic Auth 和 `Cache-Control: no-store`：

- `GET /image-review/api/reclassification`：读取内存中的进度，不进行持续 SQL 统计。
- `POST /image-review/api/reclassification/start`：JSON 包含 `confirm_overwrite=true`、当前 `model_sha256`、`interval_ms`，接受后返回 202。
- `POST /image-review/api/reclassification/control`：JSON `action` 为 `pause`、`resume` 或 `cancel`。

写接口要求同源来源、`Content-Type: application/json` 和 `X-Requested-With: XMLHttpRequest`；第三方推理 Bearer Token 无法触发。页面每 2.5 秒读取进度，所有图片工作由进程管理的单个后台工作线程执行，不依赖 HTTP 请求生命周期。
