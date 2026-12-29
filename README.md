<p align="center">
  <img src="assets/avatars/bell-fold-jade.png" width="104" height="104" alt="ResetBell 翡翠绿铃铛">
</p>

# ResetBell

**在飞书里查询 Codex、Antigravity 和 Claude 的下一次额度重置，按平台订阅提醒。**

ResetBell 跟踪公开预告，附上原帖链接，并在飞书卡片中更新倒计时。无需提供三个平台的个人账号或 API 密钥。机器人无法查看个人剩余额度，实际重置时间以平台为准。

## 在飞书里使用

私聊「AI 重置通知」，发送 **菜单** 打开导航卡片。没有底部菜单的用户也能通过文字进入各项功能。点选后卡片会原地更新，点击「返回菜单」可继续切换。

| 发送内容 | 功能 |
| --- | --- |
| 菜单、帮助、`menu`、`?` | 打开导航卡片 |
| 重置、什么时候重置、`next` | 查看三平台的下次预告与来源 |
| `Codex`、`Antigravity`（`AG`）、`Claude` | 单独查询一个平台 |
| 日历、历史、规律 | 浏览重置记录和历史分布 |
| 预测、准确率 | 比较各来源的预测与历史表现 |
| 动态、数据源 | 查看原帖和各站同步状态 |
| 订阅、设置 | 选择平台、提前提醒时间与夜间免打扰 |
| 取消订阅 | 关闭当前会话的全部推送 |

**如何读懂时间。** 标题中的「前」表示预告截止时间，实际重置可能更早。卡片正文由飞书按查看者的设备时区显示。没有明确时间时，查询卡片不会拿预测值代替预告时间。

**私聊自动刷新。** 每个私聊同时保留一张活跃倒计时卡。绑定会话每分钟更新，其他会话每小时更新，主动查询立即返回。每张卡最多自动刷新 48 小时。同一会话激活新卡时，旧卡停止刷新。

**到点后如何判断。** 到达预计时间仍未收到重置信号时，原卡显示「等待确认」和已超出的时长。若同一平台发布下一轮预告，卡片优先展示新预告，即使新时间待定也会移除上一轮计时。超过预计时间满 12 小时仍无确认时，原卡显示「推定已重置」并停止该平台计时。推定不会额外发消息，也不算实际重置。

**个人提醒。** 非绑定会话默认不订阅。发送「订阅」后，选择需要的平台，可额外提前 15 分钟或 1 小时提醒。夜间免打扰覆盖 22:00–08:00，按设置时飞书返回的时区计算，缺失时使用上海时区。静默期间跳过的提醒不补发。

**群聊。** 在群里 @机器人 发送「菜单」「重置」「历史」或平台名。查询卡片展示当时的状态，无自动刷新或过期提示。新加入的群默认不订阅，群主或群管理员可 @机器人 发送「订阅」，在下拉菜单中选择平台、提前提醒和免打扰。发送「取消订阅」可关闭本群推送。

群内「重置确认时 @所有人」默认关闭。管理员可单独开启。只有已订阅平台的真实重置通知会尝试提及所有人，预告、提前提醒、超时推定和查询均不会。机器人无法确认群内提及权限时发送普通卡片。

## 部署

### 1. 配置飞书自建应用

开启机器人能力，授予接收单聊消息、发送和更新卡片所需的权限。程序通过长连接接收事件，无需开放公网入站端口。要支持外部用户，还需配置机器人的对外共享范围。

| 类型 | 标识 | 用途 |
| --- | --- | --- |
| 应用权限 | `im:message.group_at_msg:readonly` | 接收群内 @机器人的消息 |
| 应用权限 | `im:chat:read` | 校验群主、管理员及 @所有人 权限 |
| 事件 | `im.message.receive_v1` | 接收文字指令 |
| 回调 | `card.action.trigger` | 处理卡片按钮和下拉菜单 |
| 事件 | `p2p_chat_create` | 可选，首次建立单聊时发送欢迎卡片 |
| 事件 | `application.bot.menu_v6` | 可选，接收原生菜单点击 |

配置原生菜单时，选择「推送事件」。为兼容已有应用，沿用以下事件 ID。

| 一级菜单 | 菜单项和事件 ID |
| --- | --- |
| 下次重置 | 直接触发 `tibo_next` |
| 数据分析 | 多源预测 `tibo_forecast`、重置日历 `tibo_calendar`、历史规律 `tibo_stats`、预测准确率 `tibo_accuracy`、历史记录 `tibo_history` |
| 更多功能 | 提醒设置 `tibo_settings`、数据源状态 `tibo_sources`、官方动态 `tibo_news` |

启动服务建立长连接后，在飞书开发者后台完成事件配置并发布应用版本。

### 2. 准备配置和存储

首次部署时，在包含 [docker-compose.yml](docker-compose.yml) 的目录中执行以下命令。升级时保留原配置和数据库。

```bash
cp -n config.yaml.example config.yaml
cp -n .env.example .env
chmod 600 .env
mkdir -p data
sudo chown 65532:65532 data
```

- 在 `.env` 填入 `FEISHU_APP_ID` 和 `FEISHU_APP_SECRET`。不要将真实凭据、配置或数据提交到 Git。
- 在 `config.yaml` 指定 `feishu.chat_id` 作为默认推送会话。若没有指定且没有历史绑定，第一次收到单聊消息时将自动绑定该私聊。开放外部访问前请先完成绑定。
- 默认使用 `data/tibocheck.db`，保存绑定关系、个人订阅、倒计时状态、历史及去重记录。确保容器用户 `65532:65532` 能读配置并写入数据目录。

### 3. 启动并验证

GitHub Actions 从 [镜像工作流](.github/workflows/docker.yml) 构建并发布 `ghcr.io/stelotech/resetbell-bot:latest`。

```bash
docker compose pull resetbell
docker compose up -d resetbell
docker compose ps
docker compose logs --tail=50 resetbell
```

确认飞书长连接已建立后，依次发送「菜单」「重置」，检查导航、来源链接和卡片交互。

**从旧版本迁移。** 每个飞书应用只运行一个实例。先停止旧实例，再通过 SQLite 一致性备份或完整复制已停止服务的 `data/` 目录迁移数据。保留 `.env` 和 `config.yaml`，换用新 Compose 文件后启动 `resetbell`。如果同目录还保留旧的 `compose.yaml`，请显式指定 `docker compose -f docker-compose.yml`，避免继续加载旧服务。回退前先停新实例并同步最新数据。

## 数据来源与去重

| 来源 | 用途 |
| --- | --- |
| [Codex Resets](https://codex-resets.com) | Codex 预告和状态，默认每 30 秒检查 |
| [Antigravity Resets](https://antigravity-resets.com/) | Antigravity 公告、预告与模型范围 |
| [Retro AI Tracker](https://retroaitracker.com/api) | [Claude](https://retroaitracker.com/claude-resets) 和 [Codex](https://retroaitracker.com/codex-resets) 数据，按 [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) 翻译、分类并合并原帖 |
| [Reset Tracker](https://reset-tracker.com/) | 三平台 RSS |
| [AI Resets](https://airesets.dev/forecast/) | 预测和历史回测，按 [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) 整理展示 |
| [Reset Radar](https://www.codexreset-news.com/) | Codex 实验性概率 |

辅助公告源每两分钟检查一次，预测模型每十分钟更新一次。每个平台保存最近 60 条记录。首次同步建立历史基线，后续按平台、事件阶段和 X 原帖 ID 合并。提前提醒优先使用原帖或事件 ID 去重，同一原帖调整预计时间时不会重复提醒。缺少稳定标识时，提前提醒以预计时间作为备用标识。

[配置示例](config.yaml.example) 同时开启预告和实际重置通知。升级时请检查已有的 `config.yaml`，只有显式设置 `resets.events.reset_executed: true`，绑定会话和订阅了对应平台的用户才会收到实际重置通知。即使平台没有提前预告，也可以直接通知。

预告和实际重置分别去重。同一平台先预告、后确认时，两种通知各发一次。多个来源转述同一条原帖的同一阶段时只发一次。绑定会话还会合并多源监控在 30 秒内发现的已重置或可领取公告。

## 开发与验证

使用 [go.mod](go.mod) 指定的 Go 版本。运行本地检查时无需飞书凭据。

```bash
go test ./...
go vet ./...
```

试运行请设置 `feishu.dry_run: true` 并使用独立的 SQLite 路径，以免影响生产推送记录。

需要验证公开数据源时，运行 `TIBO_LIVE=1 go test ./internal/bot -run TestLiveFeeds -count=1 -v`。配置完成后可用 `go run ./cmd/resetbell -config config.yaml` 启动本地实例。

## 许可与署名

ResetBell 采用 [GNU AGPL-3.0-only](LICENSE)。依第 7(b) 条，请在随软件提供的声明中保留 [NOTICE](NOTICE) 中的署名和项目链接。

> ResetBell © 2026 LynnGuo666 (SteloTech)
> https://github.com/SteloTech/ResetBell

分发修改版时，请标明修改内容及日期，按同一协议提供对应源码。若通过网络运行修改版，请在界面显著位置向所有远程交互用户免费提供该版本的对应源码。部署者可在飞书「使用帮助」中更新源码链接。请勿把密钥、聊天记录或运行数据库放入源码包。

图标与依赖许可见 [第三方声明](THIRD_PARTY_NOTICES.md) 和 [依赖许可](DEPENDENCIES.txt)。
