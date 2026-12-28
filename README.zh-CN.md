<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="./assets/logo-light.svg">
    <img alt="GemMux" src="./assets/logo.png" width="96" height="96">
  </picture>

  # GemMux

  专为 **Google AI Studio** 与 **Google Cloud Vertex AI** 打造的轻量级、零 CGO、多协议、防天价账单 API 网关。通过零解析 Fast-Path 无损保留 Gemini 4 的 95% 隐式前缀缓存，借助 `GemMux/cpa-translator` 兼容 OpenAI 与 Anthropic 客户端，以固定并发押金实现硬预算熔断，并将嵌入式 React 控制台与零 CGO `wazero` WASM 插件引擎打包为单一可执行文件。

  [![CI](https://github.com/GemMux/GemMux/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/GemMux/GemMux/actions/workflows/ci.yml)
  [![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go&logoColor=white)](./go.mod)
  [![Zero CGO](https://img.shields.io/badge/Build-CGO__ENABLED%3D0-2563EB)](#快速开始)
  [![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](./LICENSE)
  [![Docs](https://img.shields.io/badge/文档-gemmux.ellery.me-06B6D4)](https://gemmux.ellery.me/zh/)

  [English](./README.md) | **简体中文** | [配置文档](https://gemmux.ellery.me/zh/) | [发布 RSS](https://gemmux.ellery.me/feed.xml)
</div>

---

## 核心特性

- **零解析 Fast-Path 与干净根域名** — 在根路径直接提供 Google AI Studio 与 Vertex AI 原生路由，完美兼容 `google-genai` SDK 与 `gemini-api --server-url`（无需额外拼接 `/v1beta` 前缀）。未命中 JSONPath 覆写、虚拟文件或请求改写型 WASM 插件的原生流量直接零解析字节级透传，100% 保护 Gemini 4 的 95% 隐式前缀缓存。
- **多协议智能双模（`Native` / `OpenAI` / `Anthropic`）** — `/v1/chat/completions`、`/v1/embeddings` 与 `/v1/images/*` 默认直连 Google 官方 `/v1beta/openai/*` 云端直通通道，命中 `files/gmux_*`、原生覆写或改写型 WASM 插件时自动切换至本地 [GemMux/cpa-translator](https://github.com/GemMux/cpa-translator)；`/v1/responses` 与 `/v1/messages` 完整支持双向协议转换与 `previous_response_id` 状态解析。
- **55 天全有状态粘性路由与 `thoughtSignature` 体系隔离** — 采用分片内存 LRU + SQLite WAL 持久化（`background: true` 后台任务同步落盘 WAL），完整覆盖 `interactions/{id}`（含 `GET`/`DELETE`/`/cancel`/`:cancel`）、`cachedContents`、`batches`、`voices`、`agents`、`environments` 与 `fileSearchStores`。严格执行同 Project 锁定，并在携带 `thoughtSignature` 时严禁跨 `AI Studio <-> Vertex AI` 体系故障切换。
- **防天价账单固定押金硬熔断与被动 429 调度** — 放弃高开销本地分词与误伤 Base64 的 `Content-Length/4` 估算，采用无锁分档固定并发押金（`inflight_deposit`）+ `max_concurrency` / `max_bg_concurrency` 闸门 + Google 官方多档计费（`Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x`），后台 Deep Research 押金跨重启持久冻结直至终态；配合纯被动 429 识别（区分 RPM 退避与太平洋午夜 `America/Los_Angeles` RPD 休眠）。
- **语音伪装、暂存转发 Files 与双代际 Live 实时通道** — `/v1/audio/*` 100% 强制锁定 `mode: verbatim`（`diarization_mode: "none"`），底层接入 `gemini-transcribe-1` 与 `gemini-3.8-flash-tts`；`/upload/v1beta/files` 配备 4 KB 魔数 + 官方 MIME 白名单校验、流式 SHA-256 去重、`singleflight` 并发防击穿懒加载上推（自动补齐 Vertex 必填 `mimeType`）与 48 小时主动 GC + 启动期 GCS Lifecycle 巡检；同时代理 `WSS /v1beta/interactions/live`（`gemini-live-duplex-1`）与 `BidiGenerateContent`，提供 15 秒实消脉冲熔断及代理感知 `:webrtc` / `auth_tokens` 看门狗门控。
- **双轨插件市场、分布式集群与可观测性** — 同时提供编译期 Go 原生插件（`pkg/plugin`，6 钩子）与零 CGO `wazero` WASM 热加载沙箱（`./plugins/*.wasm`，16 MiB 内存上限、500 ms 超时、白名单出网、二进制流旁路），支持从 [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins) 一键拉取并严格校验 SHA-256 安装；内置可选纯 Go PostgreSQL（`pgx/v5`）+ Redis Lua 原子押金闸门支持多副本集群部署，提供 OpenTelemetry OTLP 链路/指标与 Prometheus `/metrics` 抓取端点，并集成 React 19 控制台、隔离式 Wails 桌面端与一键本地 CLI 配置器。

```mermaid
flowchart LR
    Clients["原生 GenAI / OpenAI / Anthropic / Audio / Live 客户端"] --> Guard["鉴权 + 显式模型白名单 + 固定押金闸门"]
    Guard --> Router{"协议与 Fast-Path 判定"}
    Router -- "原生直通（无覆写）" --> FastPath["零解析字节级透传"]
    Router -- "OpenAI / Anthropic" --> Bridge["智能双模 + cpa-translator"]
    Router -- "Files / Audio / Live" --> Media["暂存转发 Files + Verbatim Audio + 双代际 Live"]
    FastPath --> Pool["粘性锁定 + 被动 429 调度器"]
    Bridge --> Pool
    Media --> Pool
    Pool --> AIStudio["Google AI Studio（支持自定义 Base URL 与代理）"]
    Pool --> Vertex["Google Cloud Vertex AI（官方区域域名 + 统一代理）"]
    DB[("SQLite WAL 账本与粘性表")] <--> Guard
    DB <--> Pool
    UI["嵌入式 WebUI + WASM 沙箱"] <--> DB
```

---

## 快速开始

### Docker Run

```bash
docker run -d \
  --name gemmux \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/config.yaml:/app/config.yaml:ro" \
  -v "$(pwd)/data:/app/data" \
  -v "$(pwd)/plugins:/app/plugins" \
  ghcr.io/gemmux/gemmux:latest
```

### Docker Compose

```yaml
services:
  gemmux:
    image: ghcr.io/gemmux/gemmux:latest
    container_name: gemmux
    restart: unless-stopped
    ports:
      - "8080:8080"
    volumes:
      - ./config.yaml:/app/config.yaml
      - ./data:/app/data
      - ./plugins:/app/plugins
    environment:
      TZ: America/Los_Angeles
```

### 从源码编译零 CGO 单二进制

```bash
# 1. 构建嵌入式 WebUI 控制台
cd web && bun install && bun run build && cd ..

# 2. 编译零 CGO 可执行文件（纯 Go + modernc.org/sqlite + wazero）
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux

# 3. 复制示例配置并启动
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

启动后访问 `http://127.0.0.1:8080/`，使用 `config.yaml` 中设置的 `server.admin_secret`（[`config.example.yaml`](./config.example.yaml) 默认值为 `gemmux-change-me`）登录控制台。如需 **Homebrew、`npx gemmux`、`uvx gemmux`、`winget`、Wails 桌面端与 WASM 插件编译教程**，请查阅 [快速开始指南](https://gemmux.ellery.me/zh/guide/quick-start)。

---

## 完整文档

完整的中英双语配置与架构文档托管于 **[gemmux.ellery.me](https://gemmux.ellery.me/zh/)**（文档源码独立维护于 [`GemMux/gemmux-site`](https://github.com/GemMux/gemmux-site)）：

| 手册 | 栏目 | 核心主题 |
| :--- | :--- | :--- |
| **使用手册** | **入门与部署** | [项目简介](https://gemmux.ellery.me/zh/guide/introduction) · [快速开始](https://gemmux.ellery.me/zh/guide/quick-start) · [桌面端与 CLI 一键配置](https://gemmux.ellery.me/zh/guide/desktop-and-cli) · [配置文件与代理](https://gemmux.ellery.me/zh/guide/configuration) · [备份与日常运维](https://gemmux.ellery.me/zh/guide/operations) |
| **使用手册** | **协议与路由** | [原生 Fast-Path 与缓存保护](https://gemmux.ellery.me/zh/protocols/native-fastpath) · [OpenAI 双模与 Responses](https://gemmux.ellery.me/zh/protocols/openai) · [Anthropic Messages](https://gemmux.ellery.me/zh/protocols/anthropic) · [有状态粘性与体系隔离](https://gemmux.ellery.me/zh/protocols/affinity) |
| **使用手册** | **多模态与实时语音** | [Verbatim 语音转写与 TTS](https://gemmux.ellery.me/zh/media/audio) · [暂存转发 Files 与 GCS 回收](https://gemmux.ellery.me/zh/media/files) · [双代际 Live 与 WebRTC 门控](https://gemmux.ellery.me/zh/media/live) |
| **使用手册** | **风控与插件** | [固定押金、预算与 429 池](https://gemmux.ellery.me/zh/governance/billing-and-quotas) · [Go 与 WASM 插件开发](https://gemmux.ellery.me/zh/governance/plugins) |
| **架构手册** | **架构与开发参考** | [系统架构总览](https://gemmux.ellery.me/zh/reference/architecture) · [多协议决策矩阵](https://gemmux.ellery.me/zh/reference/protocol-matrix) · [安全边界与 WASM 沙箱](https://gemmux.ellery.me/zh/reference/security) · [SQLite 账本 Schema](https://gemmux.ellery.me/zh/reference/database-schema) · [Admin REST API](https://gemmux.ellery.me/zh/reference/admin-api) · [零依赖 SDK 与发布流程](https://gemmux.ellery.me/zh/reference/sdk-and-releasing) |

---

## 许可证与合规说明

- **主网关项目（`GemMux/GemMux`）**：基于 **[Apache-2.0](./LICENSE)** 开源协议发布（第三方归属声明详见 [`NOTICE`](./NOTICE)）。
- **独立协议与生态组件**：[`GemMux/cpa-translator`](https://github.com/GemMux/cpa-translator)（自 [`router-for-me/CLIProxyAPI`](https://github.com/router-for-me/CLIProxyAPI) 裁剪的纯 Google 协议转换分支）、[`GemMux/gemmux-sdk`](https://github.com/GemMux/gemmux-sdk)（零依赖 Google 原生协议编解码库）与 [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins)（官方 WASI WASM 插件注册表）均采用 **MIT** 协议。

部署与使用 GemMux 必须严格遵守 [Google AI Studio / Gemini API 服务条款](https://ai.google.dev/gemini-api/terms) 及 [Google Cloud Vertex AI 服务条款](https://cloud.google.com/terms/service-terms)。GemMux 仅面向官方 Google AI Studio API Key 与 Google Cloud Vertex AI Service Account / ADC 设计，不包含任何非官方订阅 OAuth 抓取或违规中转机制。GemMux 为独立开源社区项目，与 Google 无隶属或背书关系。
