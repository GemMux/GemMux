# Design System: GemMux Console

Specification for the **GemMux** embedded WebUI console (`web/`) and **Wails v2** desktop application (`desktop/`), documenting the `v0.4.0` baseline extracted from source (`web/src/index.css`, `web/src/App.tsx`, `web/index.html`, `assets/logo-{light,dark}.svg`) alongside the target visual evolution toward a modern cloud-infrastructure console.

## 1. Visual Theme & Atmosphere

GemMux is an operational control plane for a zero-CGO, multi-protocol Google AI gateway routing between **Google AI Studio** and **Google Cloud Gemini Platform (formerly Vertex AI)**.

- **Current `v0.4.0` Baseline**: Ultra-flat, high-contrast Swiss tabular light theme on a pure `#ffffff` canvas with sharp `0px` corners, `2px` `#0f172a` structural rules, zero drop shadows, and a 7-tab top navigation bar (`Overview`, `Live & Files`, `Upstreams`, `Models & Pricing`, `Client Tokens`, `Plugins & CLI`, `config.yaml`).
- **Target Evolution Direction**: Modern cloud-infrastructure console (inspired by Cloudflare, Vercel, and Tailscale dashboards) that retains high-density engineering clarity while introducing:
  - **First-class Light & Dark dual themes** (paired with `assets/logo-light.svg` and `assets/logo-dark.svg`).
  - **Persistent left sidebar navigation** replacing the crowded 7-tab top bar, grouping operations, routing/governance, and extensibility cleanly.
  - **Subtle rounded cards (`8px` / `rounded-lg`)** with quiet `1px` structural borders, calm surface elevation, and scannable status pills—avoiding heavy glassmorphism, marketing gradients, or decorative clutter.

## 2. Color Palette & Roles

### Primary Foundation
- **Pure Canvas White (`#ffffff`)**: Primary page background in Light mode (baseline `body` fill).
- **Cloud Panel Surface (`#f8fafc`)**: Subtle secondary surface for sidebar shell, card headers, table headers, and input backgrounds in Light mode.
- **Structural Hairline (`#e2e8f0` / baseline `#cbd5e1`)**: Quiet `1px` card borders, row dividers, and input outlines in Light mode.
- **Obsidian Infrastructure (`#090d16`)**: Primary page background in Dark mode.
- **Slate Surface (`#111827`)**: Elevated card, sidebar, and table container surface in Dark mode.
- **Elevated Dark Panel (`#1e293b`)**: Hover rows, active sidebar pills, and subtle `1px` dark dividers (`#1e293b` to `#334155`).

### Accent & Interactive (GemMux Prism Brand)
- **Prism Blue (`#2563eb`)**: Primary brand accent, active navigation highlight, focus rings, and interactive links in Light mode (logo gradient `#3b82f6` to `#2563eb`).
- **Deep Cobalt (`#1d4ed8` / `#1e40af`)**: Primary hover fill (`hover:bg-blue-700`), active tab text, and financial/model emphasis (`text-blue-800`) on light surfaces.
- **Luminous Blue (`#60a5fa`)**: Primary brand accent, active indicators, and interactive text in Dark mode (from `assets/logo-dark.svg`).
- **Multiplex Cyan (`#06b6d4` light / `#22d3ee` dark)**: Secondary brand prism accent (`#0891b2` deep stop) denoting multiplexed protocol flows, active streams, and deposit telemetry.
- **Obsidian Action (`#0f172a`)**: High-contrast primary button fill on light surfaces (`bg-slate-900 text-white`), transitioning to `#2563eb` or `#f8fafc` (inverted dark ink) in Dark mode.

### Typography & Text Hierarchy
- **Primary Ink (`#0f172a` light / `#f8fafc` dark)**: Page headers, metric readouts, primary table values, and button labels.
- **Secondary Slate (`#475569` light / `#94a3b8` dark)**: Section descriptions, channel metadata, and secondary labels.
- **Muted Telemetry (`#64748b` light / `#64748b` dark)**: Metric captions, timestamps, disabled states, and uppercase micro-labels.

### Functional States
- **Healthy / Active / Managed (`#0f766e` light / `#2dd4bf` dark)**: Key pool `healthy` state, enabled models, active WASM plugins, and managed CLI configs. Soft pill fill `#f0fdfa` (light) or `rgba(20, 184, 166, 0.14)` (dark).
- **Cooldown / Advisory Warning (`#b45309` light / `#fbbf24` dark)**: Passive `429` `rpm_cooldown` / `rpd_sleep` states, approaching budget thresholds (`80%`), and GCS bucket lifecycle warnings (`#fffbeb` light fill with `#d97706` left accent).
- **Dead / Budget Blocked / Destructive (`#b91c1c` light / `#f87171` dark)**: Auth errors (`401`), `dead` upstream keys, hard budget/concurrency rejections, YAML validation failures, and `Revoke` / `Remove` actions (`#fef2f2` light fill or `rgba(239, 68, 68, 0.14)` dark fill).

## 3. Typography Rules

Loaded via Google Fonts in `web/index.html` (`Space Grotesk`, `Noto Sans SC`, `JetBrains Mono`):

- **Space Grotesk** (`500`, `600`, `700`) with **Noto Sans SC** (`400`, `500`, `600`, `700`) fallback for CJK copy:
  - **Auth / Page Display (`h1`)**: `24px–30px` (`text-2xl` to `text-3xl`), weight `700`, line-height `1.2`, tracking `-0.025em`.
  - **KPI Metric Readout**: `24px–30px` (`text-2xl lg:text-3xl`), weight `700`, line-height `1.15`, tracking `-0.025em`, `font-variant-numeric: tabular-nums`.
  - **Section Heading (`h2`)**: `18px` (`text-lg`), weight `700`, line-height `28px`.
  - **Card / Pool Title (`h3`)**: `16px` (`text-base`), weight `600`, line-height `24px`.
  - **Body & Helper Copy**: `14px` (`text-sm`), weight `400–500`, line-height `20px`.
- **JetBrains Mono** (`400`, `500`, `600`) for all operational telemetry, model IDs, API keys, endpoints, SHA-256 digests, spend figures, and YAML:
  - **Uppercase Metric Labels & Table Headers**: `12px` (`text-xs`), weight `500–600`, line-height `16px`, tracking `0.05em` on uppercase labels.
  - **Table Telemetry & Badges**: `12px` (`text-xs`), weight `400–600`, `tabular-nums` right-aligned for USD spend, token counts, and latency (`ms`).
  - **Inline Commands, Code Blocks & YAML Editor**: `11px–12px`, weight `400`, line-height `1.625` (`leading-relaxed`).

## 4. Component Stylings

- **App Shell & Navigation**:
  - *Baseline*: Top header with `border-b-2 border-slate-900` and horizontal 7-tab strip (`border-b-2 border-blue-600` active indicator).
  - *Target Evolution*: Collapsible `240px` left sidebar with brand mark (`logo-light.svg` / `logo-dark.svg`), grouped navigation (*Operations*: `Overview`, `Live & Files`; *Routing & Governance*: `Upstreams`, `Models & Pricing`, `Client Tokens`; *Extensibility & Config*: `Plugins & CLI`, `config.yaml`), and compact top utility bar (`Base URL` copy pill, Light/Dark toggle, `Refresh`, `Sign Out`). Active nav item uses subtle rounded pill fill (`rounded-md`, `bg-blue-50 text-blue-700` light / `bg-blue-500/15 text-blue-400` dark) with crisp `16px` Lucide icons.
- **Cards & KPI Metric Tiles**:
  - `rounded-lg` (`8px`) surface containers with `1px` border (`#e2e8f0` light / `#1e293b` dark), `16px–20px` internal padding, and clean hierarchy: uppercase `JetBrains Mono` label, large `tabular-nums` figure, and single-line operational sub-note (e.g., active sync/background deposit slots or allowlist count).
- **Operational Data Tables**:
  - Contained inside `rounded-lg` bordered cards with subtle tinted headers (`#f8fafc` light / `#111827` dark), `10px–12px` vertical row padding, subtle horizontal row dividers, hover row tint, explicit colored status pills (`healthy`, `rpm_cooldown`, `rpd_sleep`, `dead`, `ENABLED`, `MANAGED BY GEMMUX`), and right-aligned `tabular-nums` financial/token columns.
- **Buttons & Form Controls**:
  - *Primary CTA*: `rounded-md` (`6px`), `36px` standard height (`px-3.5 py-2`), Obsidian (`#0f172a`) or Prism Blue (`#2563eb`) fill with `#ffffff` text and smooth hover transition.
  - *Secondary / Utility*: `rounded-md`, `1px` structural border, transparent or panel background, darkening border on hover.
  - *Destructive*: Red text/outline (`#b91c1c` / `#f87171`) with explicit confirmation guardrails before revoking keys or uninstalling plugins.
  - *Inputs & Textareas*: `rounded-md`, `36px` height, `1px` `#cbd5e1` (light) / `#334155` (dark) border, `JetBrains Mono` for keys/IDs/numbers, `2px` Prism Blue focus ring (`focus:ring-2 focus:ring-blue-500/30 focus:border-blue-600`), fixed labels above fields.
- **Domain Component — Upstream Channel Card**:
  - Displays provider category (`Google AI Studio` vs `Google Cloud Gemini Platform (Vertex AI)`), priority badge (`P0`, `P1`, `P2`), enabled/disabled pill, key count or GCP project/region metadata, proxy mode (`direct` vs `SOCKS5/HTTP(S)`), inline budget utilization bar (`daily_usd`, `monthly_usd`, `max_concurrency`, `max_bg_concurrency`), and `Fetch Live Models` action.
- **Domain Component — Diagnostic & Remediation Callout**:
  - `rounded-lg` alert panel with `4px` left status border (Amber for GCS 48h lifecycle warnings or WebRTC proxy fallback notices; Red for hard cap/auth errors) pairing a plain-language explanation with a one-click copyable CLI command (`gcloud storage buckets update ...` or `gemini-api ...`).

## 5. Layout Principles

- **Viewport & Desktop Targets**:
  - Web Console: Fluid workspace capped at `max-w-7xl` (`1280px` content area) inside a full-bleed sidebar shell, optimized for `1280×800` and `1440×900` screens.
  - Wails v2 Native Desktop App (`desktop/main.go`): Default window `1220×820`, strict minimum resize bound `960×640`. All primary views must remain usable with zero horizontal overflow at `960px` width.
- **Grid & Spacing Scale**:
  - `4px` base spacing unit: `8px` inline gaps, `16px` card/grid gutters, `24px` section spacing, and `24px–32px` page content padding.
  - KPI rows use a 4-column grid (`grid-cols-4` on `>=1024px`, `grid-cols-2` at `960px` Wails minimum and tablets, `grid-cols-1` on narrow screens).
- **Responsive Navigation**:
  - `>=1024px`: Fixed `240px` left sidebar with optional collapse to a `64px` icon rail (recommended default collapse below `1080px` to maximize table width in the `960px` Wails window).
  - `<768px`: Off-canvas slide-over navigation drawer triggered from the top utility bar; tables scroll horizontally inside their card frame.

## 6. Design System Notes for Stitch Generation

- **Atmosphere keywords**: Modern cloud-infrastructure console, crisp engineering telemetry, Cloudflare/Vercel/Tailscale ergonomics, calm Light (`#ffffff` / `#f8fafc`) and Deep Obsidian Dark (`#090d16` / `#111827`) dual themes, subtle `8px` rounded cards with `1px` quiet borders, `Space Grotesk` headings paired with `JetBrains Mono` `tabular-nums` data readouts.
- **Canonical brand & status tokens**: GemMux Prism Blue (`#2563eb` light / `#60a5fa` dark), Multiplex Cyan (`#06b6d4` light / `#22d3ee` dark), Pure Canvas White (`#ffffff`), Cloud Panel Surface (`#f8fafc`), Obsidian Infrastructure (`#090d16`), Slate Surface (`#111827`), Healthy Teal (`#0f766e` / `#2dd4bf`), Cooldown Amber (`#b45309` / `#fbbf24`), and Alert Red (`#b91c1c` / `#f87171`).
- **Terminology & Product Guardrails**: Always label Google's enterprise backend as **Google Cloud Gemini Platform (Vertex AI)** alongside **Google AI Studio**; never leak raw secrets (preserve `${ENV_VAR}` and `file://` placeholders visually with lock/masked badges); keep all UI statically embeddable inside a single zero-CGO Go binary (`web/dist` with React 19 + Tailwind v4 + Lucide icons).
- **Component prompts for Stitch Canvas**:
  1. *Console Shell & Overview*: "A modern cloud-infrastructure gateway dashboard with a 240px left sidebar (Operations, Routing & Governance, Extensibility & Config), a compact top bar showing the local gateway Base URL and a Light/Dark theme switch, a 4-card KPI row using Space Grotesk and JetBrains Mono tabular-nums for Daily Settled Spend, Inflight Deposit Held, Onboarded Models, and Upstream Pools, followed by rounded-lg bordered operational tables for Passive Key Pool Health (with Teal/Amber/Red status pills) and Recent Settled Usage Ledger."
  2. *Upstreams & Budget Governance*: "An Upstreams management view organized into two clear sections—Google AI Studio Key Pools and Google Cloud Gemini Platform (Vertex AI) Channels—rendered as subtle 8px rounded cards with P0/P1/P2 priority pills, proxy/endpoint badges, visual daily/monthly spend and concurrency progress bars, and an inline Fetch Live Models discovery drawer."
  3. *Client Tokens & Secret Safety*: "A Client Tokens console view with a clean token issuance panel supporting budget caps and pinned_upstream selection, a high-density token table with masked keys and copy/revoke guardrails, an explicit one-time secret reveal modal that blocks accidental dismissal, and quick-connect CLI snippets for official gemini-api CLI, Claude Code, and OpenAI SDK."
