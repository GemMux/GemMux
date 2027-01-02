<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="./assets/logo-light.svg">
    <img alt="GemMux" src="./assets/logo.png" width="96" height="96">
  </picture>

  # GemMux

  专为 **Google AI Studio（Gemini Developer API）** 与 **Google Cloud Gemini 平台（原 Vertex AI）** 打造的轻量级、零 CGO、多协议、防天价账单 API 网关。通过零解析 Fast-Path 无损保留 Gemini 4 的 95% 隐式前缀缓存，借助 `GemMux/cpa-translator` 兼容 OpenAI 与 Anthropic 客户端，以固定并发押金实现硬预算熔断，并将嵌入式 React 控制台与零 CGO `wazero` WASM 插件引擎打包为单一可执行文件。

  [![CI](https://github.com/GemMux/GemMux/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/GemMux/GemMux/actions/workflows/ci.yml)
  [![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](./go.mod)
  [![Zero CGO](https://img.shields.io/badge/Build-CGO__ENABLED%3D0-2563EB)](#快速开始)
  [![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-blue.svg)](./LICENSE)
  [![Docs](https://img.shields.io/badge/文档-gemmux.ellery.me-06B6D4)](https://gemmux.ellery.me/zh/)

  [English](./README.md) | **简体中文** | [配置文档](https://gemmux.ellery.me/zh/) | [发布 RSS](https://gemmux.ellery.me/feed.xml)
</div>

---

## 核心特性

- **零解析 Fast-Path 与干净根域名** — 在根路径直接提供 Google AI Studio 与 Gemini 平台（原 Vertex AI）原生路由，完美兼容 `google-genai` SDK 与 Google 官方 `gemini-api` CLI（`--server-url`，无需额外拼接路径前缀）。未命中覆写、虚拟文件或请求改写型插件的原生流量直接字节级透传，100% 保护 Gemini 4 的 95% 隐式前缀缓存。
- **多协议智能双模（`Native` / `OpenAI` / `Anthropic`）** — `/v1/chat/completions`、`/v1/embeddings` 与 `/v1/images/*` 默认直连 Google 官方 `/v1beta/openai/*` 云端直通通道，命中 `files/gmux_*`、原生覆写或改写型插件时自动切换至本地 [GemMux/cpa-translator](https://github.com/GemMux/cpa-translator)；`/v1/responses` 与 `/v1/messages` 完整支持双向协议转换与 `previous_response_id` 状态解析。
- **55 天全有状态粘性路由与 `thoughtSignature` 体系隔离** — 完整覆盖 `interactions/{id}`（含 `GET`/`DELETE`/`/cancel`/`:cancel`）、`cachedContents`、`batches`、`voices`、`agents`、`environments`、`fileSearchStores`、`operations` 与 `webhooks`。`gemini-decision-1` 强制锁定 AI Studio，Gemini 平台 `gemini-decision-2` 自动映射多区域 `.rep.googleapis.com`，携带 `thoughtSignature` 时严禁跨 `AI Studio <-> Gemini 平台（Vertex AI）` 故障切换。
- **防天价账单固定押金硬熔断与被动 429 调度** — 采用无锁分档固定并发押金 + `max_concurrency` / `max_bg_concurrency` 闸门 + Google 官方多档计费（含 `Flex 0.5x` / `Standard 1.0x` / `Priority 1.8x` 与 `X-Vertex-AI-LLM-Shared-Request-Type: priority`），后台 Deep Research 押金跨重启持久冻结直至终态；配合被动 429 识别（区分 RPM 退避与太平洋午夜 `America/Los_Angeles` RPD 休眠）。
- **语音伪装、暂存转发 Files 与双代际 Live 实时通道** — `/v1/audio/*` 100% 强制锁定 `mode: verbatim`（`diarization_mode: "none"`），底层接入 `gemini-transcribe-1` 与 `gemini-3.8-flash-tts`；`/upload/v1beta/files` 配备 4 KB 魔数 + 官方 MIME 白名单校验、流式 SHA-256 去重、`singleflight` 懒加载上推至 AI Studio / 多区域 Vertex GCS（自动补齐必填 `mimeType`）与 48 小时主动 GC + 启动期 Lifecycle 巡检；同时代理 `WSS /v1beta/interactions/live` 与 `BidiGenerateContent`，提供 15 秒实消脉冲、客户端异常断连主动发送 `interaction.complete` 止损（保护 `genie-4` 按秒计费）及代理感知 `:webrtc` 门控。
- **密钥占位符、插件市场、分布式集群与可观测性** — 支持 `${ENV_VAR}` 与 `file://` 密钥解析及保留注释保存，提供编译期 Go 插件与零 CGO `wazero` WASM 插件市场（支持从 [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins) 一键 SHA-256 校验安装），可选 PostgreSQL + Redis Lua 原子押金闸门水平扩展，内置 OpenTelemetry OTLP 与 Prometheus `/metrics`，并集成嵌入式 React 19 控制台与一键 CLI 配置器。

```mermaid
flowchart LR
    Clients["gemini-api CLI / GenAI SDK / OpenAI / Anthropic / Live"] --> Guard["鉴权 + 模型白名单 + 固定押金闸门"]
    Guard --> Router{"协议与 Fast-Path 判定"}
    Router -- "原生直通（无覆写）" --> FastPath["零解析字节级透传"]
    Router -- "OpenAI / Anthropic" --> Bridge["智能双模 + cpa-translator"]
    Router -- "Files / Audio / Live" --> Media["暂存转发 Files + Verbatim Audio + 双代际 Live"]
    FastPath --> Pool["粘性锁定 + 被动 429 调度器"]
    Bridge --> Pool
    Media --> Pool
    Pool --> AIStudio["Google AI Studio（Gemini Developer API）"]
    Pool --> Vertex["Google Cloud Gemini 平台（原 Vertex AI）"]
    DB[("SQLite WAL / PostgreSQL + Redis")] <--> Guard
    DB <--> Pool
    UI["嵌入式 WebUI + WASM 沙箱"] <--> DB
```

---

## 快速开始

### Docker Run（Docker Hub）

```bash
cp config.example.yaml config.yaml
mkdir -p data plugins
# 仅限 Linux 宿主机绑定挂载：容器以非 root 用户 `gemmux`（UID 10001）运行
sudo chown -R 10001:10001 ./data ./plugins
sudo chown 10001:10001 ./config.yaml # WebUI 轮换密钥或保存配置时需要写权限

docker run -d \
  --name gemmux \
  --restart unless-stopped \
  -p 8080:8080 \
  -v "$(pwd)/config.yaml:/app/config.yaml" \
  -v "$(pwd)/data:/app/data" \
  -v "$(pwd)/plugins:/app/plugins" \
  elleryhe/gemmux:latest
```

### Docker Compose

```yaml
services:
  gemmux:
    image: elleryhe/gemmux:latest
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

> **Linux 绑定挂载权限说明：** 官方镜像以非 root 用户 `gemmux`（UID `10001`）运行。在 Linux 宿主机使用绑定挂载时，请先创建 `./data` 与 `./plugins` 目录并授予 UID `10001` 所有权（`chown -R 10001:10001 ./data ./plugins`）；如需通过 WebUI 轮换密钥或保存设置，也请确保 `./config.yaml` 对 UID `10001` 可写。若将 `./config.yaml` 以只读方式挂载，请务必在启动容器前先替换 `gemmux-change-me`，因为首次登录强制轮换密钥会回写 `config.yaml`。（macOS / Windows 上的 Docker Desktop 会自动处理挂载权限。）

### 从源码编译零 CGO 单二进制

```bash
# 1. 构建嵌入式 WebUI 控制台
cd web && bun install --frozen-lockfile && bun run build && cd ..

# 2. 编译零 CGO 可执行文件（纯 Go + modernc.org/sqlite + wazero）
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gemmux ./cmd/gemmux

# 3. 复制示例配置并启动
cp config.example.yaml config.yaml
./bin/gemmux --config config.yaml
```

启动后访问 `http://127.0.0.1:8080/`，使用 `config.yaml` 中设置的 `server.admin_secret`（[`config.example.yaml`](./config.example.yaml) 默认值为 `gemmux-change-me`；使用 `gemmux-change-me` 首次登录时会强制要求轮换为至少 8 位的新密钥）登录控制台。

### 10 秒接入 Google 官方 `gemini-api` CLI

将 Google 官方 [`gemini-api`](https://gemmux.ellery.me/zh/clients/gemini-api-cli) CLI 直接连接到你自建的 GemMux 服务器与 API Key：

```bash
# 写入自定义服务器地址与 GemMux API Key 到 ~/.config/gemini-api/config.yaml
gemini-api configure --server-url http://127.0.0.1:8080 --api-key gm-sk-local-dev

# 验证连接并通过 GemMux 零解析直通发起请求
gemini-api whoami
gemini-api generate --model gemini-4-neon "用三句话总结 Raft 共识算法。"
```

> 完整实战教程（包含无桌面 Linux 服务器的 `--no-keyring`、`GEMINI_API_KEY` 环境变量覆盖避坑，以及 `decide`、`image`、`tts`、`transcribe`、`files upload`、`agent run --background` 全套命令示例）请参阅 **[Google `gemini-api` CLI 接入指南](https://gemmux.ellery.me/zh/clients/gemini-api-cli)**。

---

## 完整文档

完整的中英双语配置与架构文档托管于 **[gemmux.ellery.me](https://gemmux.ellery.me/zh/)**（文档源码独立维护于 [`GemMux/gemmux-site`](https://github.com/GemMux/gemmux-site)）：

| 手册 | 栏目 | 核心主题 |
| :--- | :--- | :--- |
| **使用手册** | **入门与部署** | [项目简介](https://gemmux.ellery.me/zh/guide/introduction) · [快速开始](https://gemmux.ellery.me/zh/guide/quick-start) |
| **使用手册** | **配置指南** | [基础配置](https://gemmux.ellery.me/zh/config/basic) · [上游渠道与模型](https://gemmux.ellery.me/zh/config/upstreams) · [预算、配额与告警](https://gemmux.ellery.me/zh/config/budgets) · [运维、备份与扩展](https://gemmux.ellery.me/zh/config/operations) |
| **使用手册** | **客户端接入** | [Google `gemini-api` CLI](https://gemmux.ellery.me/zh/clients/gemini-api-cli) · [Google GenAI SDK](https://gemmux.ellery.me/zh/clients/google-genai-sdk) · [Claude Code 与 Anthropic](https://gemmux.ellery.me/zh/clients/claude-code) · [OpenAI 与 Codex CLI](https://gemmux.ellery.me/zh/clients/openai-and-codex) · [语音、大文件与实时音视频](https://gemmux.ellery.me/zh/clients/audio-files-live) |
| **使用手册** | **管理与帮助** | [控制台、桌面端与插件](https://gemmux.ellery.me/zh/management/webui-and-plugins) · [常见问题与排错](https://gemmux.ellery.me/zh/management/faq) |
| **架构手册** | **原理与开发参考** | [系统架构总览](https://gemmux.ellery.me/zh/reference/architecture) · [协议路由与零解析 Fast-Path](https://gemmux.ellery.me/zh/reference/protocol-matrix) · [有状态粘性、Files 与 Live 引擎](https://gemmux.ellery.me/zh/reference/stateful-and-realtime) · [安全边界、押金账本与插件开发](https://gemmux.ellery.me/zh/reference/security-and-plugins) · [存储 Schema 与 Redis Lua](https://gemmux.ellery.me/zh/reference/database-schema) · [Admin API 与可观测性](https://gemmux.ellery.me/zh/reference/admin-api) · [零依赖 SDK 与发布流水线](https://gemmux.ellery.me/zh/reference/sdk-and-releasing) |

---

## 许可证与合规说明

- **主网关项目（`GemMux/GemMux`）**：基于 **[Apache-2.0](./LICENSE)** 开源协议发布（第三方归属声明详见 [`NOTICE`](./NOTICE)）。
- **独立协议与生态组件**：[`GemMux/cpa-translator`](https://github.com/GemMux/cpa-translator)（自 [`router-for-me/CLIProxyAPI`](https://github.com/router-for-me/CLIProxyAPI) 裁剪的纯 Google 协议转换分支）、[`GemMux/gemmux-sdk`](https://github.com/GemMux/gemmux-sdk)（零依赖 Google 原生协议编解码库）与 [`GemMux/gemmux-plugins`](https://github.com/GemMux/gemmux-plugins)（官方 WASI WASM 插件注册表）均采用 **MIT** 协议。

部署与使用 GemMux 必须严格遵守 [Google AI Studio / Gemini Developer API 服务条款](https://ai.google.dev/gemini-api/terms) 及 [Google Cloud 服务条款（Gemini 平台，原 Vertex AI）](https://cloud.google.com/terms/service-terms)。GemMux 仅面向官方 Google AI Studio API Key 与官方 Google Cloud Gemini 平台（原 Vertex AI）Service Account / ADC / Express Mode 凭据设计，不包含任何非官方订阅 OAuth 抓取或违规中转机制。GemMux 为独立开源社区项目，与 Google 无隶属或背书关系。
