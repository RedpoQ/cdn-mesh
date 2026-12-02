# CDN Mesh

**用自己的 OpenWrt 宽带测速，为已有的 VLESS/XHTTP 节点自动更新 Cloudflare 入口。** 路由器定时筛出候选 IP，VPS 验证实际隧道并发布。Mihomo 刷新原订阅地址，就会拿到新入口。

[English](README.en.md) · [下载](https://github.com/RedpoQ/cdn-mesh-openwrt/releases/latest) · [安装指南](docs/setup.md) · [运维文档](docs/operations.md)

[![CI](https://github.com/RedpoQ/cdn-mesh-openwrt/actions/workflows/ci.yml/badge.svg)](https://github.com/RedpoQ/cdn-mesh-openwrt/actions/workflows/ci.yml) [![Latest release](https://img.shields.io/github/v/release/RedpoQ/cdn-mesh-openwrt)](https://github.com/RedpoQ/cdn-mesh-openwrt/releases/latest)

## 适合谁

你已经有 **OpenWrt、Linux VPS 和一个经过 Cloudflare 的 VLESS/XHTTP 节点**，希望家里这条宽带选出的入口能持续更新到 Mihomo。OpenClash 用户需要使用支持 XHTTP 的 Mihomo 内核，例如 v1.19.22 或更新版本。不同宽带建议各自测量，控制器会按网络和 VPS 分开维护选择结果。

第一版覆盖 **IPv4 候选、VLESS/XHTTP 隧道验证和 Clash/Mihomo YAML 输出**。遇到多 WAN 或路由器本机代理时，先确认测速走的是要优化的 WAN。 [Mihomo XHTTP 支持](https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.22) · [OpenWrt 出口说明](.agents/skills/cdn-mesh-deploy/references/openwrt.md#proxy-isolation-warning)

## 工作方式

```mermaid
flowchart LR
    R["OpenWrt · 宽带测速"] -->|"HTTPS 上报候选"| V["VPS · 验证与发布"]
    V -->|"固定订阅 URL"| M["Mihomo"]
    M -->|"连接选中的 IP"| C["Cloudflare 边缘"]
    C --> X["已有的 XHTTP 节点"]
```

- **定时测量。** OpenWrt 通过 CFST 测延迟、丢包和下载速度。下载测速次数有上限，上一轮候选可以作为种子。路由器进程由 cron 启动。
- **验证后更新。** VPS 在发布前验证实际 VLESS/XHTTP 隧道。开启吞吐测速后，健康线路要换得更快，需要两条线路都有近期实测。失败时可以切换到已验证的备用入口，也支持手动固定和回滚。
- **订阅地址固定。** 发布时替换选中节点的入口 IP。节点凭据和模板留在 VPS，可以手动配置模板，也可以按 VPS 从已有面板订阅同步。

在一台 MT7981 AArch64 OpenWrt 真机上，路由器程序约 **5.9 MiB**，和 CFST 一起占约 **13 MiB** 存储。 [测试口径与架构清单](docs/operations.md#router-footprint)

## 快速上手

1. 从 Releases 下载 Linux 控制器和匹配路由器架构的压缩包，核对 SHA-256。先用 [控制器示例](config.example.json) 配一个 VPS，把已有节点转成模板，或配置 `template_sources`。用 systemd 启动控制器，经现有反向代理或 Tunnel 提供 HTTPS。
2. 按 [路由器示例](router.example.json) 填写上报地址和凭据路径。安装 CFST，运行下面的预检，再执行第一轮真实扫描。

   ```sh
   cdn-mesh router install-cfst --target /usr/bin/cfst
   cdn-mesh preflight --config /etc/cdn-mesh/router.json --check-upload
   cdn-mesh router run --config /etc/cdn-mesh/router.json
   ```

3. 在 VPS 上用 `cdn-mesh status --config /etc/cdn-mesh/controller.json` 确认已选出入口，把订阅地址加到 Mihomo。先保留原订阅，确认新订阅能连接，再启用 `cdn-mesh router cron` 生成的任务。

[完整安装步骤](docs/setup.md) · [面板同步](docs/operations.md#panel-backed-templates) · [手动回滚与诊断](docs/operations.md) · [贡献指南](CONTRIBUTING.md)

[MIT](LICENSE) · 路由器的测速工具来自 [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest)。
