# TiboCheck

AI 订阅与 Codex 重置监控飞书机器人。

## 功能

### M1（当前）：Codex Resets 轮询推送
- 轮询 [codex-resets.com](https://codex-resets.com) 公开 API（`GET /api/v1/status`），ETag/304 条件请求，默认 30s 间隔，近乎零成本
- 状态变化即时推送飞书卡片（JSON 2.0）：
  - ✅ 重置已执行（regular / banked）
  - 📢 重置预告（新预告 / 预告移除）
  - 👀 重置观察 Watch（新增 / 等级变化 elevated⇄strong / 概率更新 / 过期）
- 429 限流自动按 `Retry-After` 退避

### M2（规划中）：Sub2API 账号追踪
- 轮询 Sub2API admin API，归一化全部平台账号用量（Codex 7d/5h、Kimi 5h/weekly、Grok 等）
- 周期主动探测保证数据准确性

### M3（规划中）：智能提醒引擎
- 7d 主预算 + 5h 窗口占周预算比例
- "该用了" / "烧太快" / "告急" 提醒 + 冷却去重 + 每日摘要

## 快速开始

```bash
cp config.example.yaml config.yaml
# 编辑 config.yaml 填入飞书应用凭据

go build -o tibocheck ./cmd/tibocheck
./tibocheck -config config.yaml
```

### 调试（不实际发送）

```yaml
feishu:
  dry_run: true   # 卡片 JSON 只打印到日志
```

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
| `resets.poll_interval` | `30s` | 轮询间隔 |
| `resets.first_run_notify` | `true` | 启动时推送当前状态 |
| `log.level` | `info` | debug/info/warn/error |

## 数据署名

Reset 数据来自 [codex-resets.com](https://codex-resets.com)（API 免费使用的要求）。
