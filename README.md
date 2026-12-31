# LowEndTalk_Bot

扫描 LowEndTalk Offers 等分类新帖（RSS feed + HTML 列表合并、多分类翻页），用 AI 提取中文线报（标题 / 商家 / 套餐配置 / 价格 / 优惠码 / 购买链接 / 帖子链接），推送到 Telegram。支持多出口代理轮换，抓取被 Cloudflare 拦截时自动切换出口。

© 2026 LowEndTalk_Bot · [GitHub](https://github.com/gugetang/LowEndTalk_Bot)

## 功能

- **定时扫描**：随机间隔扫描，只处理最近 N 天（默认 1 天）的新帖，已推送帖子去重不重复推，失败帖记录次数后跳过；全部出口被拦截时休眠（默认 1800 秒）再试。
- **数据源**（`FEED_MODE`）：`auto`（默认）同时抓分类 RSS feed（分类页 URL + `/feed.rss`，带发帖时间/作者）与 HTML 列表页（浏览/回复数、最后回复、置顶/关闭标记），按帖子 ID 合并去重（发帖时间以 feed 为准），feed 失败或为空时回退 HTML；`feed` 只用 RSS，`html` 只用列表页。feed 帖仍抓详情页取完整正文。
- **多分类与翻页**：`LET_CATEGORIES` 逗号分隔多个分类页 URL（留空用 `LET_OFFERS_URL`）；每分类最多翻 `LET_MAX_PAGES` 页（默认 2，最大 5），整页非置顶帖最后回复都超出时间窗口时提前停止翻页。
- **抓取节奏**：详情页并发抓取（`DETAIL_CONCURRENCY`，默认 3、最大 8），请求间随机抖动间隔（`FETCH_DELAY_MIN_MS`/`FETCH_DELAY_MAX_MS`，默认 800~2000ms）；单帖失败按 5 分钟起翻倍退避重试（上限 2 小时），未到重试时间自动跳过。
- **详情解析**：首帖正文去除签名/引用块，表格保留为「单元格 | 单元格」，图片输出 `[图片: alt]`，链接保留为「文字 (URL)」；订购链接候选按 cart/order/buy/billing/checkout/pid= 优先、商家域名次之排序（排除 LET 本站/图片/社交链接），并解析作者与编辑时间。
- **回帖补推**（`REPLY_WATCH`，默认开，`REPLY_WATCH_DAYS` 窗口天数 0=跟随 lookback）：活动帖（黑五/GreenCloud 类）持续数天、配置出现在楼主回帖里时，已推送帖每轮检查末页新回复，含配置/价格/优惠码关键词的楼主回复补推一条「活动更新」，按回复 ID 基线+内容哈希去重，闲聊不推。
- **编辑重推**：`REPUSH_ON_EDIT=true` 时，已推送帖若编辑时间与正文哈希都变化则重新推送（默认关闭；旧记录无哈希时先建基线不误推）。
- **非优惠过滤**：`SKIP_NON_OFFER=true`（默认）时，AI 判定 `is_offer=false`（求助/讨论帖）或标题明确求助（`[Request]`、`looking for` 等）的帖子跳过推送；AI 提取结果需商家/价格/套餐至少两项非空才合格，不合格自动重试/换备用模型，全部不合格降级纯文本提取。
- **提取方式**（`EXTRACT_MODE`，后台「AI 设置」顶部可切换）：`auto` 自动链（默认，配了 AI Key 优先 AI 提取，没有或失败自动谷歌翻译，翻译也失败原文推送）；`ai` 仅 AI；`translate` 仅谷歌翻译（免 Key）；`none` 仅原文。翻译/原文模式用正则关键词提取价格（含折扣/续费同价/首期优惠）/CPU/内存/硬盘/带宽流量/地点/优惠码/虚拟化及 IPv4·IPv6/DDoS/快照备份/退款/面板/付款方式等高频字段，结构化展示接近 AI 线报。
- **Telegram 推送**：HTML 格式，「购买链接」「帖子链接」隐藏链接，只推标题/商家/套餐配置/价格/优惠码/链接，正文转义并对域名 / 邮箱 / IP / `/64` 等插入零宽字符防自动跳转，可禁用链接预览。
- **NodeAtlas 推送**（默认开，后台 Telegram 页「NodeAtlas 推送」卡片可关）：提取结果同步推一份到 NodeAtlas `POST {NODEATLAS_URL}/api/ingest/let`（header `X-Ingest-Token`，直连不走扫描出口），字段含商家/套餐/CPU/内存/硬盘/带宽/流量/地点/价格/周期/货币/优惠码/购买与帖子链接/虚拟化/正文/发布时间，缺失留空。默认地址 `http://127.0.0.1:9999`（同机部署；Docker 时填宿主机网桥 IP 如 `http://172.17.0.1:9999`）。推送失败即时重试后入持久化待推队列、每轮扫描自动补推，不影响 Telegram 推送；已推 `source_id` 按内容哈希去重，回帖补推/编辑重推时同 `source_id` 更新。未填 Token 时先入队，填好后自动补推。卡片内「生成 Token」随机生成 32 字节 hex 并直接保存、只显示一次可复制（之后不回显，Token 输入框留空保存不修改），「删除 Token」清空保存值。环境变量 `NODEATLAS_URL` / `NODEATLAS_INGEST_TOKEN` 优先于后台保存值；env 锁定时生成不生效、删除只清后台保存值不改变当前生效 Token，页面会提示。
- **多出口代理**：HTTP / HTTPS / SOCKS5（带账号密码），后台增删改、启用/禁用、备注；三种策略：
  - `direct_first`：直连优先，失败或被拦截切代理依次重试；
  - `round_robin`：出口间轮询；
  - `pinned`：固定一条指定出口。
- **健康检测**：后台一键测试每条出口（出口 IP、延迟 ms、LET 能否打开）；engine 定时自动检测，失效出口轮换时自动跳过（pinned 除外）。
- **AI / TG 出口独立配置**：固定跟随扫描出口。
- **网页后台**：账号密码登录，改 AI / TG / 扫描 / 出口参数（保存到 `data/config.json`，优先于环境变量），查看推送历史与 engine 状态。

## 部署

镜像与二进制均支持多架构：`linux/amd64`、`linux/arm64`、`linux/arm/v7`（树莓派等），
Docker 拉镜像时自动匹配本机架构。数据（`config.json` / `state.json`）存放在数据目录。
打开后台：`http://服务器IP:3344`，用配置的 `ADMIN_USERNAME` / `ADMIN_PASSWORD` 登录。

### 方式一：Docker Compose（推荐）

单服务单容器，engine（扫描推送）+ admin（网页后台）同进程。
新建 `docker-compose.yml`，内容如下（与仓库根目录的 `docker-compose.yml` 一致）：

```yaml
services:
  LowEndTalk_Bot:
    image: ghcr.io/gugetang/lowendtalk_bot:latest
    container_name: LowEndTalk_Bot
    restart: unless-stopped
    init: true
    ports:
      - "3344:3344"
    environment:
      # 管理后台账号（首次启动生效，改密码在后台或改这里后删 data/config.json）
      ADMIN_USERNAME: admin
      ADMIN_PASSWORD: "change-me"
      # AI（OpenAI 兼容接口）
      # AI_API_KEY: "sk-..."
      # AI_BASE_URL: "https://api.openai.com/v1"
      # AI_MODEL: "gpt-5.2"
      # Telegram 推送
      # TG_BOT_TOKEN: "123456:ABC..."
      # TG_CHAT_ID: "@your_channel"
      # 出口代理（可选，多个用逗号分隔；部署机 IP 被 Cloudflare 拦时填）
      # EXIT_PROXIES: "socks5://user:pass@host:1080,http://host:8080"
      TZ: Asia/Shanghai
    volumes:
      - ./data:/app/data
```

改好 `ADMIN_PASSWORD`，按需取消注释填 AI / Telegram / 出口代理（也可以启动后在后台里填），然后：

```bash
docker compose up -d
```

打开 `http://服务器IP:3344` 登录后台。升级：`docker compose pull && docker compose up -d`。
数据目录 `./data` 权限由容器启动时自动处理（chown 后降权运行），宿主机上不用手动改权限。

备选：仓库另有 `docker-compose.single.yml`（`.env` 文件配置版，参考 `.env.example`），
效果相同；纯 docker 命令或 engine/admin 分开跑见该文件与 `./lowendtalk_bot --help`。

### 方式二：二进制 + systemd（一键安装）

```bash
curl -fsSL https://raw.githubusercontent.com/gugetang/LowEndTalk_Bot/main/install.sh | sudo sh
```

脚本自动检测架构（amd64 / arm64 / armv7）、从 GitHub Release 下载对应二进制并校验 sha256、
建系统用户 `lowendtalk` 与目录、生成 `/etc/lowendtalk-bot/.env` 模板（已有不覆盖）、
安装并启用 systemd 服务 `lowendtalk-bot`。装完编辑配置再重启：

```bash
sudo vi /etc/lowendtalk-bot/.env
sudo systemctl restart lowendtalk-bot
journalctl -u lowendtalk-bot -f     # 看日志
```

指定版本：`LET_BOT_VERSION=v1.0.0` 前置到命令。手动下载则到
[Releases](https://github.com/gugetang/LowEndTalk_Bot/releases) 取
`lowendtalk_bot_<版本>_linux_<arch>.tar.gz`，解压后把二进制放 `/usr/local/bin/`，
unit 文件在包内 `deploy/systemd/`（单服务 `lowendtalk-bot.service`，
或 engine/admin 分开的 `lowendtalk-bot-engine.service` + `lowendtalk-bot-admin.service`）。

不用 systemd 直接跑：

```bash
set -a; . ./.env; set +a            # 把 .env 载入环境变量
DATA_DIR=./data ./lowendtalk_bot all
```

### 方式三：源码构建

需要 Go 1.24+：

```bash
go build -trimpath -ldflags="-s -w" -o lowendtalk_bot .
./lowendtalk_bot all                  # engine + admin 同进程
./lowendtalk_bot engine               # 只定时扫描推送
./lowendtalk_bot engine --once --dry-run   # 只扫一轮并打印将要推送的消息
./lowendtalk_bot admin                # 只网页后台（3344）
go test ./...                         # 运行测试
```

交叉编译其他架构：`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o lowendtalk_bot .`
（armv7 用 `GOARCH=arm GOARM=7`）。

### 方式四：1Panel / 宝塔等面板

面板里新建 Compose 项目（1Panel：容器 → 编排；宝塔：Docker → Compose），
把方式一的 compose 内容粘贴进去，改好 `ADMIN_PASSWORD` 后启动即可，镜像会自动拉对应架构。

### 发布流程（维护者）

打 tag `v*` 触发 `.github/workflows/release.yml`：buildx 构建
`linux/amd64,linux/arm64,linux/arm/v7` 多架构镜像推 GHCR
（仓库 Secrets 配了 `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN` 时同时推 Docker Hub
`gugetang/lowendtalk_bot`），并用 GoReleaser（`.goreleaser.yaml`）发布三架构二进制 + `checksums.txt`。

## 出口配置说明

出口是抓取 LowEndTalk 时使用的代理。直连 IP 被 Cloudflare 拦截（403/503 且含 challenge 特征）或连接失败时，程序自动换下一条出口重试，全部失败才算被拦截并休眠。

配置方式二选一（后台优先）：

1. **后台「扫描设置」页出口代理分区**：顶部「使用代理」开关（打开后直连优先、失败自动切代理，关闭全部直连且出口配置保留）；添加代理 URL（`http://`、`https://`、`socks5://`、`socks5h://`，可带 `user:pass@`）、备注、启用/禁用；一键测试查看出口 IP、延迟与 LET 可达性。
2. **环境变量** `EXIT_PROXIES`：逗号分隔的代理 URL，作为默认出口；`PROXY_ENABLED` 设置代理总开关（不设置时有启用出口默认开）。

AI 接口与 Telegram 推送固定跟随扫描出口（代理总开关关闭时一律直连）。

## 后台说明

左侧导航五页：仪表盘、AI 设置、Telegram、扫描设置（含出口管理）、日志；手机端导航收进左上角菜单。

- **仪表盘**：今日推送、累计已推送、出口状态、下次扫描统计卡，engine 状态与最近推送。
- **扫描设置（含出口代理）**：「使用代理」开关、出口表格（名称/类型/地址/出口 IP/延迟/状态）、增删改与启停、一键/单条健康检测。
- **AI 设置 / Telegram / 扫描设置**：对应参数分组表单（扫描页含回帖补推等参数与出口代理开关/列表）。密钥字段不回显，留空保存表示不修改。保存后 engine 下一轮扫描自动生效，无需重启。
- **日志**：已推送/已跳过/失败待重试计数、engine 状态与完整推送历史（运行日志见容器日志）。
- 后台账号密码仅由环境变量 `ADMIN_USERNAME` / `ADMIN_PASSWORD` 控制，不在页面修改；session cookie 经 HMAC 签名，默认有效期 24 小时（`ADMIN_SESSION_HOURS`）。

## 配置优先级

`data/config.json`（后台保存）> 环境变量（compose 的 `environment` 或 `.env`）> 默认值。例外：`NODEATLAS_URL` / `NODEATLAS_INGEST_TOKEN` 环境变量优先于后台保存值。全部配置项见 `.env.example`，每项均有注释。

## 数据文件

- `data/config.json`：后台保存的配置与出口列表。
- `data/state.json`：已推送/已跳过帖子 ID（去重）、推送记录正文哈希与编辑时间、失败计数与退避重试时间、推送历史、engine 状态、出口健康结果、NodeAtlas 已推哈希与待推队列。
