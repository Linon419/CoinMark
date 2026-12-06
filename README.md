# CoinMark — 个人极简交易工作台

已彻底移除 `ClickHouse`、`Redis`、`NATS`、`collector-go`、`ingest-go` 及全市场山寨扫描等重型/噪音组件。
当前仅保留 **单 Go 后端 (`apps/api-go`) + 单 SQLite 文件 + 简洁 React 前端 (`apps/web`)**，聚焦 4 个高信噪比交易模块：

## 核心功能

1. **资金与存量 (`/`)**
   - **交易所存量监控**：币安 `BTC` / `ETH`（DeFiLlama PoR + 链上冷钱包脉冲）与 Hyperliquid `USDC` 桥存量 / `UBTC` / `UETH` 现货托管存量，支持时间区间切换、自定义 1H 异动阈值与 30 日 `2.2σ` 统计异动判定。
   - **美国现货 ETF 每日资金流**：保留 SoSoValue 同步与 5 日 / 20 日净流入汇总面板。
2. **加密期权大变盘雷达 (`/crypto-options`)**
   - 覆盖 `BTC` / `ETH`（Deribit + Binance 公开 API，无需 Key）：
     - ① 做市商 `GEX` 行权价分布、`Gamma Flip`（零 Gamma 翻转线）、`Put Wall / Call Wall`、`Max Pain`
     - ② `DVOL` 90 日分位 + `4H` 挤压破轨（V79 逻辑：`BB/KC` 挤压 L1/L2、`BBW% ≤ 1.8%`、实体收盘破轨点火 + 买方甜点判定）
     - ③ `IV` 期限结构曲线与「期限倒挂」检测
     - ④ `25D Skew` 偏斜度 + Deribit 大宗/大额期权成交榜
3. **美股期权全链扫描 (`/us-options`)**
   - 基于 CBOE 免费全期权链接口（含实时希腊字母，无需 API Key）：
     - 顶部 `^VIX` 恐慌指数 + 可自定义的美股观察池（默认 `SPY, QQQ, IBIT, NVDA, TSLA, AAPL, MSFT, META, AMZN, AMD, COIN, MSTR`）
     - 批量扫描 `IV30`、`Net GEX`、`Gamma Flip`、`Put/Call Wall`、`IV` 期限倒挂、`25D Skew`、`P/C` 成交比、以及 **UOA 异动大单（Vol/OI 爆发 + 高权利金）**
     - 支持点击任意标的或直接输入任意美股代码查看完整期权雷达
4. **期权组合实盘追踪 & 策略计算器 (`/positions`)**
   - 同时支持 **币安加密期权** 与 **美股 CBOE 期权** 多腿组合：
     - 支持从实时合约链下拉选腿，内置垂直价差/裸买/螃蟹模板与保存前实时试算
     - 自动拆解每条腿及合并后的 **真实净成本、当前净值/盈亏/ROI、内在价值 vs 被暂扣时间价值、净 Delta / 每日 Theta 收租 / 净 Vega / 真实有效杠杆（Omega）**、到期满额进度与 T+0/到期盈亏曲线图
     - 支持设置组合净值止盈/预警线，触发后推送 Telegram
5. **轻量 Telegram 推送**
   - 右上角「TG 推送」抽屉一键配置各模块开关、美股 UOA 推送门槛、测试发送与最近推送日志，内置 SQLite 冷却去重防刷屏。

## 本地快速启动

```bash
# 1. 启动后端（自动创建 ./data/coinmark.db）
cd apps/api-go
go run ./cmd/api

# 2. 另开终端启动前端（默认代理 /api 到 http://localhost:8000）
cd apps/web
npm install
npm run dev
```

打开浏览器访问 `http://localhost:5173`。

## Docker 部署（仅 2 个轻量容器）

```bash
cp .env.example .env
# 按需填写 SOSOVALUE_API_KEY / TG_NOTIFY_BOT_TOKEN / TG_NOTIFY_CHAT_ID
# 公网部署务必填写 BASIC_AUTH_USER / BASIC_AUTH_PASSWORD（网页登录密码）
docker compose -f infra/docker-compose.yml up -d --build
```
