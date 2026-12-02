<p align="center">
  <img src="assets/logo.svg" width="96" alt="CDN Mesh">
</p>

<h1 align="center">CDN Mesh</h1>

<p align="center">
  <b>用自己的宽带给已有的 VLESS/XHTTP 节点挑 Cloudflare 入口。</b><br>
  路由器测速 → VPS 验证真实隧道 → Mihomo 刷新原订阅就拿到新 IP。
</p>

<p align="center">
  <a href="https://github.com/RedpoQ/cdn-mesh-router/actions/workflows/ci.yml"><img src="https://github.com/RedpoQ/cdn-mesh-router/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases/latest"><img src="https://img.shields.io/github/v/release/RedpoQ/cdn-mesh-router?display_name=tag" alt="Release"></a>
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases"><img src="https://img.shields.io/github/downloads/RedpoQ/cdn-mesh-router/total" alt="Downloads"></a>
  <img src="https://img.shields.io/badge/Go-1.24-00ADD8?logo=go" alt="Go 1.24">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT"></a>
</p>

<p align="center">
  <a href="README.en.md">English</a> ·
  <a href="https://github.com/RedpoQ/cdn-mesh-router/releases/latest">下载</a> ·
  <a href="docs/setup.md">安装</a> ·
  <a href="docs/operations.md">运维</a> ·
  <a href="#常见问题">常见问题</a>
</p>

---

<p align="center">
  <img src="assets/demo.gif" width="820" alt="一次完整流程：网关扫描、VPS 选中入口、订阅里只有 server 一行变化">
</p>

## 先判断适不适合你

**适合**：你已经有一个走 Cloudflare 的 VLESS/XHTTP 节点、一台 Linux VPS、一台能跑 Linux 程序的网关（OpenWrt、ImmortalWrt、iStoreOS、Padavan、Merlin、Debian 软路由或 NAS 都行），并且希望"用我家这条宽带最快的入口"能一直自动更新到 Mihomo。

**不适合**：还没有节点、想从零搭机场；只想在本机改一次 PassWall/OpenClash；需要把优选 IP 同步到 DNS 解析；用 v2rayN 或 sing-box 客户端。这几件事都有更合适的工具（见[对比](#和现成方案比)）。

要求：网关是 arm64/amd64/armv5-7/mips/386 之一、约 15 MiB 可用存储、有 cron 或 systemd timer、默认路由是直连 WAN；客户端内核支持 XHTTP（[Mihomo v1.19.22+](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.22)）。

## 跑在什么上面

路由器程序是静态 Go 二进制，只依赖 Linux、`/proc` 和定时器，没有 OpenWrt 专用调用。

| 平台 | 状态 |
|---|---|
| OpenWrt、ImmortalWrt、iStoreOS、GL.iNet 固件 | **已验证**（真机 arm64 + cron） |
| Padavan、AsusWRT/Merlin、FreshTomato、DD-WRT | 可用：Linux + crond，CFST 需手动放置 |
| Debian/Ubuntu 软路由、x86 小主机、NAS（Unraid、OMV、DSM） | 可用：用 systemd timer 或 cron |
| EdgeOS / VyOS | 可用：Debian 系，静态二进制直接跑 |
| MikroTik RouterOS | 不支持：无法运行外部 Linux 二进制 |
| pfSense / OPNsense | 暂不支持：FreeBSD，目前没有对应构建 |

## 订阅里到底变了什么

发布时只改一个字段，其余全部保留：

```diff
  - name: Tokyo
    type: vless
    port: 443
-   server: 104.16.x.x
+   server: 104.21.74.239
    uuid: <不变>
    servername: <不变>
    network: xhttp
    xhttp-opts:
      path: <不变>
```

所以：**节点不会重建，订阅地址不会变，客户端不会丢配置**。你在 Mihomo 点一次「更新订阅」就换上新的入口。

## 它解决什么问题

Cloudflare 给家宽分配的入口 IP 经常不是最优的：同一个域名，不同 IP 的延迟能差几十毫秒，晚高峰速度能差到十几倍。而入口是会变化的——今天快的 IP，下周可能就慢。

手工测速能解决一次。长期要解决的是三件事：

1. **在哪测**：必须在你自己的宽带上测，别人的测速结果对你不成立。
2. **信谁**：路由器只能证明"我到这个边缘 IP 快"，证明不了"这个入口能跑通我的 XHTTP 节点"。后者只有 VPS 那一侧能测。
3. **换错怎么办**：自动换线最怕把能用的线路换掉。所以换之前要有证据，换错了要能退回去。

CDN Mesh 把这三件事做成一条闭环：测量（路由器）→ 决策与验证（VPS）→ 交付（固定订阅）→ 回退（版本化发布）。

## 和现成方案比

| 方案 | 做到哪一步 | 你还需要什么 | 适合谁 |
|---|---|---|---|
| [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) | 测延迟/丢包/下载速度，输出 CSV | 自己把 IP 填进配置，定期重来 | 想先手测一次 |
| [luci-app-cloudflare-ip](https://github.com/hello-yunshu/luci-app-cloudflare-ip) 等 LuCI 插件 | 路由器测速后改本机 PassWall/OpenClash | 只在本机用，其他设备要另配 | 只要本机节点变快 |
| [openwrt-cf-auto](https://github.com/ChEnLeo-7/openwrt-cf-auto) | 路由器测速写入 Gist 供订阅使用 | 已有 EdgeTunnel 类方案 | EdgeTunnel 用户 |
| [Worker-Vless2sub](https://github.com/cmliu/WorkerVless2sub) / [CFPilot](https://github.com/xmwengxing/CFPilot) | 批量生成优选订阅 / 一体化面板 | 从零搭建，或希望有 Web 界面 | 想整套新建 |
| **CDN Mesh** | 测速 → **真隧道验证** → 固定订阅 → 回滚 | 已有 XHTTP 节点、VPS、能跑 cron 的 Linux 网关 | 节点已在跑，只想持续维护入口 |

它**不做**这些，也不会碰你的现有配置：不改面板节点、不改 Cloudflare DNS、不改 cloudflared 配置、不托管流量、没有 Web 面板。控制器只绑回环，通过你现有的 Tunnel 或反向代理提供 HTTPS。

## 功能

| 环节 | 做了什么 |
|---|---|
| 测量 | CFST 定时扫描，下载测速次数有上限；上一轮结果作为种子，80% 稳定 + 20% 探索；代理/TUN 默认路由会被拒绝扫描 |
| 决策 | 近期样本窗口 + 时间衰减、滞回、冷却、降级判定；按 `network × vps` 独立保存状态 |
| 验证 | 发布前用真实 VLESS/XHTTP 隧道确认；可测隧道吞吐；健康线路的提速换线要求两条线路都有近期实测 |
| 交付 | 原子写入 + 版本化订阅 + ETag 304；只替换 `server` 字段；每份保留最近 10 个版本 |
| 恢复 | 两次真实探测失败可回滚到已验证的备用入口；支持 `pause` / `pin` / `resume` / `rollback` |
| 运维 | `status`、`doctor`、`explain`、`preflight --check-upload`；全 CLI，无 Web 界面 |
| 面板 | 按 VPS 读取面板订阅（Clash/Mihomo YAML、JSON、base64 URI、sing-box、Xray），模板变了立即重新发布 |

路由器侧只有一次性的 cron 进程：约 **5.9 MiB** 程序 + CFST **7.2 MiB**，合计约 **13 MiB** 存储，无常驻服务。

## 快速开始

```sh
# 1) 路由器：装二进制和 CFST，先做端到端预检
cdn-mesh router install-cfst --target /usr/bin/cfst
cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload

# 2) 路由器：跑一轮真实扫描并上报
cdn-mesh router run --config /etc/cdn-mesh/router.json

# 3) VPS：确认选出了入口
cdn-mesh status --config /etc/cdn-mesh/controller.json

# 4) VPS：把订阅地址加进 Mihomo，确认能连，再加定时任务
cdn-mesh router cron --config /etc/cdn-mesh/router.json
```

`--check-upload` 会故意发一条非法测量：控制器拒绝它，正好证明"地址路由 + 令牌"都通了。第一次发布允许单样本，但必须通过隧道探测，所以一轮扫描后就可能出结果。

完整步骤（含 systemd、Tunnel ingress、模板生成、面板同步）：**[docs/setup.md](docs/setup.md)**。

## 支持范围

| 层 | 支持 | 不支持（会明确报错，不静默丢弃） |
|---|---|---|
| 模板来源 | Clash/Mihomo YAML & JSON、base64 URI 列表、sing-box JSON、Xray JSON（URL 或文件） | 面板 API 直连 |
| 协议 + 传输 | VLESS / VMess / Trojan + TCP / WS / gRPC / XHTTP | Shadowsocks、Hysteria2、TUIC、WireGuard、REALITY 等非 CDN 场景 |
| 隧道验证 | VLESS + XHTTP + TLS（每个 VPS 模板一个） | WS / gRPC 节点只能发布，无法做隧道验证 |
| 订阅输出 | Clash / Mihomo YAML | base64 / URI / sing-box 输出 |
| 候选 | IPv4 | IPv6 |

## 常见问题

**必须开 XHTTP 吗？**
想要"验证后发布"就必须。纯 WS/gRPC 节点可以生成订阅，但拿不到隧道验证，防护强度和现在不同。

**会多久换一次 IP？**
不是定期换。要过门槛（滞回/降级）、有冷却，且健康线路提速换线要求两条线路都有近期实测吞吐；换错还能回滚。

**流量和资源开销？**
`balanced` 档：扫描下载次数有上限，VPS 吞吐探测按 `quality_bytes` 计量，路由器无常驻进程。具体数字见[资源与架构](docs/operations.md#router-footprint)。

**会把现有节点搞坏吗？**
不会。它只替换订阅模板里的 `server`，其余字段逐字节保留；发布是原子写，失败保留上一版。

**能配多台设备吗？**
能。同一个订阅地址可以被多台设备刷新。

**支持 v2rayN / sing-box 客户端吗？**
暂不支持，目前只输出 Clash/Mihomo YAML。

## 路线图

- [ ] Webhook / Telegram 告警（IP 全挂时有人知道）
- [ ] base64 / URI 订阅输出（v2rayN、sing-box 客户端）
- [ ] IPv6 候选
- [ ] 面板 API 接入（不再依赖订阅导出）

需要哪一项，开 issue 说明你的场景；有真实用例的优先做。也欢迎提交 [PR](CONTRIBUTING.md)。

## 文档

- [安装与首次验证](docs/setup.md)
- [运维：状态、调参、回滚、诊断](docs/operations.md)
- [当前边界与已知缺口](docs/project-status.md)
- [部署资产（systemd / cron / Tunnel）](deploy/README.md)
- [安全策略](SECURITY.md) · [贡献指南](CONTRIBUTING.md)

## 致谢

测速引擎来自 [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest)；订阅格式与 XHTTP 行为参照 [Mihomo](https://github.com/MetaCubeX/mihomo) 实现。没有这两个项目就没有 CDN Mesh。

## License

[MIT](LICENSE)

---

如果它替你省下了"每次手动测速再改节点"的时间，**点个 Star** 能让更多同样在维护自建节点的人找到它。
