# TiboCheck

AI 订阅与 Codex 重置监控飞书机器人。

## 功能

### M1：Codex Resets 轮询推送 ✅
- 轮询 [codex-resets.com](https://codex-resets.com) 公开 API（`GET /api/v1/status`），ETag/304 条件请求，默认 30s 间隔，近乎零成本
- 状态变化即时推送飞书卡片（JSON 2.0）：
  - ✅ 重置已执行（regular / banked）
  - 📢 重置预告（新预告 / 预告移除）
  - 👀 重置观察 Watch（新增 / 等级变化 elevated⇄strong / 概率更新 / 过期）
- 429 限流自动按 `Retry-After` 退避

### M2：Sub2API 账号追踪 ✅
- 轮询 Sub2API admin API（`/admin/accounts?lite=1`，自动翻页），归一化为通用窗口模型：
  - **Codex（openai）**：7d 主窗口 + 5h 副窗口（`codex_primary/secondary_*` 别名兼容）
  - **Kimi 等 CN 供应商**：5h + weekly 窗口
  - **Grok**：周计费周期 + 限流头剩余
  - 未知平台（claude/gemini 等）保留基础状态，窗口归一化待字段确认后扩展
- 主动探测保证准确性（按平台路由）：
  - CN 供应商 → `/admin/cn-providers/accounts/:id/quota`（自动回退）
  - 其他 → `/admin/accounts/:id/usage?source=active&force=true`
  - 三种触发：周期兜底（默认 20m）/ 快照陈旧补偿（30m）/ 单账号最小间隔保护（5m）
- admin token 过期（24h JWT）自动推送告警卡片提醒更换

### M3：智能提醒引擎 ✅
核心比例计算（每账号 × 每窗口）：

```
时间进度%   = 已过时间 / 窗口时长
燃烧速率   = 用量% / 时间进度%
5h 占 7d   = secondary_used% / (primary_over_secondary% / 100)   # codex 专属
```

| 规则 | 触发条件 | 冷却 |
|---|---|---|
| 🟢 该用了 | 窗口 ≤2h 重置 && 用量落后时间进度 ≥30pt && 用量 ≥5%（排除闲置号） | 2h/窗口 |
| 🟠 烧太快 | 用量超前时间进度 ≥20pt && 用量 ≥30% | 4h/窗口 |
| 🟡 周预算告警 | 用量 ≥80% | 12h/窗口 |
| 🔴 周预算告急 | 用量 ≥95%，建议切号 | 12h/窗口 |
| 🟠 5h 吃预算 | 单个 5h 窗口消耗周预算 ≥15% | 10h/窗口 |
| 🏦 credits 过期 | banked reset credits ≤3 天过期 | 24h |
| ⚠️ 账号异常 | status≠active / 被限流 / 凭据 ≤7 天过期 | 0.5-24h |

- 同类提醒多账号命中时**聚合成一张卡片**，不刷屏
- 快照陈旧（>1h）自动跳过比例类提醒，避免误报
- 📋 每日摘要（默认 09:00）：全账号窗口进度条一览
- SQLite 持久化冷却记录 + 用量历史

## 快速开始

```bash
cp config.yaml.example config.yaml
cp .env.example .env        # 填入真实密钥(FEISHU_APP_ID/SECRET、SUB2API_ADMIN_TOKEN)

go build -o tibocheck ./cmd/tibocheck
./tibocheck -config config.yaml
```

密钥通过 `.env` 注入进程环境，`config.yaml` 里的 `${VAR}` 占位符加载时展开；
进程环境变量优先于 `.env`。真实密钥不落盘、不进 git。

### 调试（不实际发送）

```yaml
feishu:
  dry_run: true   # 卡片 JSON 只打印到日志
```

## 部署（Docker / 华为云 ECS）

镜像由 GitHub Actions 构建推送：`ghcr.io/lynnguo666/tibocheck:latest`
（push main 或打 `v*` tag 自动触发，见 `.github/workflows/docker.yml`）。

服务器上（与 TAICheck 同构，目录 `/opt/tibocheck/`）：

```bash
# 1. 放置三个文件：compose.yaml、config.yaml、.env(密钥)
# 2. 拉镜像并启动
cd /opt/tibocheck && docker compose pull && docker compose up -d

# 查看日志 / 重启
docker compose logs -f
docker compose restart
```

要点：
- **密钥走 `.env`**（env_file 注入容器），`config.yaml` 只读挂载，改配置不用重建镜像
- **SQLite 落 `./data` 卷**，容器重建不丢；首次部署把本地 `data/tibocheck.db`
  （含飞书绑定关系）拷过去，并 `chown -R 65532:65532 data/`（容器以 nonroot 运行）
- **时区**：挂载 `/etc/localtime` + `/usr/share/zoneinfo` 并设 `TZ=Asia/Shanghai`，
  否则卡片时间显示 UTC
- 飞书用**长连接**收消息/卡片回调，不需要公网入口端口
- 私密镜像需先在服务器 `docker login ghcr.io`；公开镜像直接 pull

## 飞书应用配置

1. [open.feishu.cn](https://open.feishu.cn) → 创建**企业自建应用**
2. 添加**机器人**能力
3. 权限：`im:message:send_as_bot`（以机器人身份发消息）
4. 发布版本 → 把机器人拉进监控群
5. 获取 `chat_id`（可通过 [API 调试台](https://open.feishu.cn/api-explorer) 查群列表，或从群设置里查看）

## 配置说明

| 键 | 默认 | 说明 |
|---|---|---|
| `feishu.app_id` / `app_secret` | — | 飞书自建应用凭据 |
| `feishu.chat_id` | — | 监控群 |
| `feishu.dry_run` | `false` | 只打印卡片不发送 |
| `resets.poll_interval` | `30s` | codex-resets 轮询间隔 |
| `sub2api.admin_token` | — | admin API key（`admin-` 前缀，`x-api-key` 头；旧 JWT 兼容） |
| `sub2api.poll_interval` | `2m` | 账号快照轮询间隔 |
| `sub2api.probe.interval` | `20m` | 周期兜底探测间隔 |
| `sub2api.probe.stale_after` | `30m` | 快照陈旧阈值 |
| `sub2api.probe.min_gap` | `5m` | 单账号探测最小间隔 |
| `engine.daily_digest_at` | `09:00` | 每日摘要时间（北京时间） |
| `engine.digest_enabled` | `true` | 每日摘要开关 |
| `engine.rules.*` | `true` | 各提醒规则开关 |
| `engine.windows.*` | `true` | 比例提醒的窗口粒度开关 |
| `resets.events.*` | `true` | resets 事件级推送开关 |
| `store.path` | `data/tibocheck.db` | SQLite 路径 |
| `log.level` | `info` | debug/info/warn/error |

## 交互指令

发「菜单」唤起控制台卡片，按钮切换视图：

| 入口 | 说明 |
|---|---|
| 📋 订阅总览 | 全账号表格（平台/状态/5h/周预算+预估剩余/下次重置）+ 趋势图 |
| 🛰️ Codex 重置 | 核心指标 + 距下次预计倒计时 + 重置日历/推文入口 |
| ⚙️ 推送设置 | 当前各类通知开关状态一览 |

文本指令：`菜单` / `订阅` / `重置` / `设置`（同义英文亦可）。

## 推送开关

`config.yaml` 中三级开关，删掉某行或设 `false` 即关闭。**默认只推五类**：
📢 预告发布、✅ 重置已执行、🟢 该用了（额度快重置）、🏦 Bank 额度临期、⚠️ 账号异常。
预告**消失/撤回不再推送**（由「✅ 已重置」卡或看板自然清理覆盖）。

- `engine.rules`：七个提醒规则独立开关（good_time / burn_fast / weekly_warn /
  weekly_urgent / window_burn / credits_expire / anomaly）
- `engine.windows`：`5h` / `weekly` / `monthly` 窗口粒度——比例类提醒只对开启的
  窗口生效（如只留 `weekly`，5h 窗口不再推"该用了/烧太快/用量告警"）
- `engine.digest_enabled`：每日摘要（默认关）
- `resets.events`：`reset_executed` / `scheduled` / `watch` 事件级开关

## 已知限制（后续待办）

- [ ] Sub2API token 仍需手动更换（24h JWT 或长效 API key）
- [ ] claude/gemini 等平台的窗口归一化（字段确认后扩展）
- [ ] 燃烧速率趋势预警（数据已在采集，规则待启用）

## 数据署名

Reset 数据来自 [codex-resets.com](https://codex-resets.com)（API 免费使用的要求）。
订阅数据来自你的自部署 [Sub2API](https://github.com/Wei-Shaw/sub2api) 实例。
