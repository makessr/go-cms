# 需要外部凭据的能力：准备清单与验证步骤

这份文档只覆盖「代码已就绪、但需要真实凭据或干净环境才能验收」的部分。没有凭据时，相关功能保持关闭或走本地降级，不影响其他模块。

## 1. 在线支付（易支付 / 虎皮椒）

### 需要的凭据

| 渠道 | 后台设置键 | 说明 |
| --- | --- | --- |
| 易支付（彩虹通用协议） | `epay_gateway`、`epay_pid`、`epay_key`、`epay_type` | `epay_gateway` 填到 `submit.php`，`epay_type` 为 `alipay` 或 `wxpay` |
| 虎皮椒 | `hupijiao_gateway`、`hupijiao_appid`、`hupijiao_secret` | `hupijiao_gateway` 默认官方 `/payment/do.html` |

凭据只存数据库 `settings` 表，不写进仓库、不写进日志。不要把它们贴进聊天或提交记录。

### 验证步骤（拿到凭据后）

1. 后台「设置 → 商城」填入参数并保存，确认订单页出现「去支付」。
2. 用 0.01–1 元下一笔真实订单，完成支付，确认：
   - 同步回跳 `/pay/return/:provider` 显示成功；
   - 异步通知把订单从「待处理」改为「已付款」，写入交易号与到账时间；
   - 重复通知不会重复改状态（`completePay` 幂等）。
3. 在渠道商户后台对这笔订单退款，确认渠道侧退款成功；本站退款仍需管理员在订单详情执行，退款金额与渠道流水一致。
4. 故意改错密钥/金额，确认回调被拒且订单状态不变。

### 当前代码边界

- `internal/cms/pay.go` 只实现易支付与虎皮椒两种协议；新增渠道需要实现 `payStart`、`payNotify`、`payReturn` 的分支与签名校验。
- 退款是本站记账（`refunded` 状态 + 金额/原因/操作人），**不会自动调用渠道退款 API**；渠道退款要在商户后台操作。这一点在 README 已写明。

## 2. 对象存储

### 媒体库（已实现）

后台「设置 → 媒体」可选本地、S3、OSS、COS、R2 等驱动，填 Bucket、Endpoint、AccessKey、SecretKey、公开访问域名。凭据存 `settings`，不落仓库。

验证：上传一张图片 → 用返回的公开 URL 直接访问 → 删除后 URL 失效。

### 备份异地存储（已实现）

`CMS_BACKUP_REMOTE_DIR` 仍可用于第二块盘 / 挂载点；S3 协议对象存储上传由 `internal/cms/backup_remote.go` 实现，凭据只从环境变量读取，不写数据库、日志或后台页面。

- 环境变量：`CMS_BACKUP_S3_ENDPOINT`、`CMS_BACKUP_S3_BUCKET`、`CMS_BACKUP_S3_REGION`（默认 `auto`）、`CMS_BACKUP_S3_ACCESS_KEY`、`CMS_BACKUP_S3_SECRET_KEY`、`CMS_BACKUP_S3_PREFIX`（默认 `backups`）、`CMS_BACKUP_S3_PATH_STYLE`（MinIO 设 `1`）。
- 桶必须私有，不要复用媒体库的公开桶；凭据建议只授该前缀的写权限。
- 流式上传：第一遍读文件算 SHA256 供 SigV4 签名，第二遍用 `io.SectionReader` 交给 HTTP 客户端，备份包不进内存；15 分钟超时。
- 上传成功后才允许裁剪本地旧备份；失败时本地包保留、清空“上次成功”并按 `CMS_ALERT_WEBHOOK` 告警，不改变本地备份结果。桶内旧对象不自动删除，保留策略交给桶的生命周期规则。
- 验证（本机 MinIO 即可，不必上云）：`CMS_BACKUP_S3_ENDPOINT=http://127.0.0.1:9000 CMS_BACKUP_S3_BUCKET=backup CMS_BACKUP_S3_PATH_STYLE=1` 配好凭据 → 后台点「立即备份」→ 页面显示对象存储目标与最近一次异地成功 → 桶里出现 `backups/gocms-*.zip`（加密时为 `.enc`）→ 把 MinIO 停掉再备份，确认本地包还在、页面报错且收到告警。

## 3. AI 审核 / 内容分级（未实现）

计划接口：

- 设置键：`ai_review_enabled`、`ai_review_endpoint`、`ai_review_model`、`ai_review_key`、`ai_review_threshold`。
- 调用点：社区提问/回答/评论发布前，以及文章评论；超时 3 秒，失败按「放行 + 记录」处理，不能阻断发布。
- 结果只作为审核队列的优先级信号，不直接自动删除；最终处置仍由人工在 `/admin/forum/moderation` 完成。
- 密钥只从环境变量或 `settings` 读取，不写日志。

没有凭据时保持关闭，现有 `community_review` 人工审核不受影响。

## 4. 干净机恢复演练（需要一台干净 Windows VM）

1. 在干净机安装 `dist\gocms-windows-amd64.zip`，不要复制旧 `data/`。
2. 启动后完成安装向导（选择 MySQL / PostgreSQL 并填好连接参数；仅本地演练可改用 SQLite，见 [DEPLOY.md](DEPLOY.md) 第 5 节）。
3. 后台上传生产备份包（`.zip` 或 `.enc` + `CMS_BACKUP_PASSPHRASE`），执行恢复。
4. 校验：能登录、文章/页面/商品/订单数量与源站一致、附件能打开、`/healthz` 返回 ok。
5. 记录耗时与失败点；如果启用了加密，确认口令错误时提示明确且旧库未被破坏。

同机双目录演练已通过（1.1.0 发布包，当时使用 SQLite，属历史/本地场景），但同机演练不能覆盖「目标机缺运行库/权限/端口占用」这类问题，所以仍建议做一次干净机。注意：干净机演练生产 MySQL / PostgreSQL 备份时，先用同版本 GoCMS 在目标库建好表结构，再上传备份包恢复（SQLite 快照恢复不适用于生产库）。
