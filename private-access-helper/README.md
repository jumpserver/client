# macOS 私网接入预览

此模式使用 JumpServer 桌面客户端的系统浏览器 OAuth 授权码和 PKCE。客户端持有正常的桌面会话后，向 Core 申请短租约，将一个私网 VIP 的流量送进 WireGuard，再加载该 VIP 上的 JumpServer 用户资料、组织和授权资产。没有启用私网的站点保持原有流程。

## 安装

网络助手是独立的 Go 模块，供 Luna 的 macOS Electron 客户端使用。原有 Tauri 客户端和 go-client 的构建、安装流程保持不变。普通客户端无需安装助手。

### 随 Luna 打包

在本目录用目标 Mac 架构构建。把下面的目录作为 `JMS_PRIVATE_ACCESS_BUNDLE` 传给 Luna 的 `pnpm electron:package:dir`。未设置该变量时，Luna 不会携带安装资源。正式分发前需另外完成签名、公证和真机验收。

```sh
export JMS_PRIVATE_ACCESS_BUNDLE="$(mktemp -d)"
go build -trimpath -o "$JMS_PRIVATE_ACCESS_BUNDLE/private-access-helper" .
cp install-macos.sh "$JMS_PRIVATE_ACCESS_BUNDLE/"
```

### 管理员预装

应用和帮助程序需要相同版本。使用受信任的源代码和管理员核实过的服务端参数。在此目录执行以下命令。构建使用普通用户权限，最后一步会要求 macOS 管理员授权。

```sh
set -eu
build_dir=$(mktemp -d)
trap 'rm -f "$build_dir/jms-private-access-helper" && rmdir "$build_dir"' EXIT
go build -trimpath -o "$build_dir/jms-private-access-helper" .
sudo ./install-macos.sh "$build_dir/jms-private-access-helper" ./private-access.json "$(id -un)"
```

在企业版服务端执行 `./jmsctl.sh private-access setup GROUP_UUID` 后，只分发 `VOLUME_DIR/jumpgate/private-access/client.json`（从旧版升级的站点沿用 `jumpwaf` 目录），本地保存为 `private-access.json`。核验服务器公钥、认证域名和目标地址后再安装。不要复制同目录的 `core.json`、TLS 私钥或网关密钥。

UDP 入口应使用地址池外的 IPv4，回环和链路本地地址不可用。连通性检查优先采用 Core 返回的剩余秒数，仍兼容只返回 `expires_at` 的旧版。助手仅接受 1 到 300 秒的租约。

示例配置中的地址仅用于说明。将示例公钥替换为网关公布的 WireGuard 公钥，公网认证域和私网服务都需部署包含相应 DNS 或 IP SAN 的有效 TLS 证书。服务端单 VIP 模式目前使用私有 IPv4 地址，服务地址按示例直接使用该 IP。

```json
{
  "auth_origin": "https://login.example.com",
  "service_origin": "https://10.203.77.1",
  "vip": "10.203.77.1",
  "client_pool": "10.203.77.0/24",
  "endpoint": "192.0.2.12:443",
  "server_public_key": "<gateway WireGuard public key in base64>"
}
```

新版 Electron 可随包携带帮助程序和安装脚本。企业 CA 应通过设备管理下发，浏览器和客户端都要能校验证书。自签名试用站点可由本机管理员在配置中加入 `ca_pem`，内容为已核验的服务端叶证书 PEM。Electron 仅在该证书、站点来源、有效期和 SAN 均匹配时补充信任，浏览器需要单独配置信任。更换自签名证书时需要重新核验和更新。配置中只放公钥和公开证书。

默认 UDP 走系统路由。若其他隧道占用默认路由，安装时可选择直连或在管理员配置中设置 `"direct_udp": true`。只有发往指定端点的 WireGuard 外层 UDP 使用物理网卡，不修改系统代理。没有合适的 IPv4 物理出口时会报错。

用客户端添加公网认证地址。应用完成 OAuth 后，管理员安装的帮助程序为本次桌面会话生成 WireGuard 密钥，私钥只存在帮助程序的内存中。网关允许的路由、服务地址、WireGuard 公钥或 UDP 端点与本机配置不一致时，登录会失败。锁定桌面会话会关闭通道，恢复访问要重新登录。限定一个本机用户、一个已配置的私网站点和一个活跃隧道。当前只支持 macOS。

帮助程序在应用退出、其输入管道关闭或租约到期时释放 utun。客户端停止续租后，Core 和网关仍独立执行到期。私网 ACL、审计、SSH 会话回收与 Core 锁定策略需要配套验证。客户端读取 Core 的有效空闲锁定分钟数，并在 macOS 达到相应空闲时长时自动锁定。macOS 系统锁屏和手动锁定私网接入仍是不同的触发条件。

## 在 Chrome 中使用 JumpServer

在 Mac 上安装 Google Chrome，登录客户端的私网站点。在 v5 客户端菜单「JumpServer → 私网接入」中点击「用 Chrome 打开 JumpServer」，浏览器会打开管理员配置的私网业务地址下的 `/ui/`。例如，使用上面的配置时，地址为 `https://10.203.77.1/ui/`。Chrome 使用自己的 Web 登录会话，首次访问或 Web 登录过期时，按页面提示登录。

浏览期间请保持客户端运行。锁定私网接入、退出客户端或租约到期后，新请求将无法通过该隧道访问业务站点。重新登录客户端可恢复访问。

如果客户端提示系统代理未绕过私网 IP，请把配置中的 `vip` 加入 macOS 当前网络的代理忽略列表，然后重试。使用 Surge 时可在「绕过代理」（`skip-proxy`）中添加该 IP。使用 Chrome 代理扩展或企业代理策略时，也应将该地址设为直连。私网 HTTPS 证书的 IP SAN 应包含该 VIP，并通过 Chrome 的证书校验。生产环境可使用企业已分发的 CA。在验证环境，也可由管理员核对指纹后单独信任站点服务证书。

## 接入范围与代理模式设计

当前版本使用系统路由做站点分流。一次成功的桌面登录只为站点的业务 VIP 安装一条主机路由。此后，从 Dock 打开的 Chrome、从终端启动的 SSH，以及在客户端里点击的工具，都可以通过这条路由访问该站点允许的服务。业务仍执行各自的登录和授权。其他目的地址沿用现有网络与代理。VPN 断开时，帮助程序释放接口和路由。

用户可见的模式应当说明哪些应用可以接入，以及哪些目的地址可以访问。两者是独立的选择。

| 接入范围 | 用户体验 | 实现状态 |
| --- | --- | --- |
| 本机应用访问本站点 | 使用日常浏览器和终端，从任意入口打开 JumpServer。其他网站仍按原有设置访问。 | 已实现，仅分流业务 VIP |
| 仅客户端启动的应用 | 从客户端打开专用浏览器窗口或资产工具；从 Dock 打开的浏览器和其他终端不会自动获得本站点的通道。 | 设计中 |

仅启动应用模式需要在用户态建立站点隧道，同时取消系统级 VIP 路由。每个支持的应用要有明确的接入方式。Chrome 应启动具有独立数据目录的进程，并为它配置站点代理；现有浏览器进程及其个人资料继续沿用原配置。OpenSSH 可以通过专用的 `ProxyCommand` 接入。只有原生支持代理环境变量的工具才使用子进程环境变量，变量随子进程结束。应用通道必须校验允许的目标，并将接入权限绑定到本次启动或经系统授权的应用；仅监听一个可被任意本机进程连接的端口无法提供这种隔离。锁定、退出或租约到期时，关闭通道及已有连接。

若需要把整台机器的互联网流量都经由服务器，应另行设计全隧道出口，包括默认路由、DNS、IPv6、出口访问策略、容量和审计。当前私网网关只允许访问授权业务地址上的服务。

## 不修改本机网络的连通性验收

```sh
go test ./...
go run ./cmd/check ./private-access.json < /protected/path/to/desktop-token
```

使用专用测试用户的有效桌面 OAuth Token，凭据文件必须限制为该用户可读。检查程序通过同一个 WireGuard 协议栈获取真实的短租约，依次读取私网 HTTPS 用户资料和 VIP 上 KoKo 2222 的 SSH 协议头，随后释放租约。只测试服务连通性。资产登录、录像、强制断开和客户端系统路由需分别验收。

## 卸载

退出启用了私网接入的客户端后，管理员可删除 `/private/etc/sudoers.d/jumpserver-private-access`、`/Library/PrivilegedHelperTools/org.jumpserver.private-access` 与 `/Library/Application Support/JumpServer/private-access.json`。其余 JumpServer 客户端文件可以保留。
