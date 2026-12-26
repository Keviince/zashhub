<p align="center">
  <img src="web/mark.svg" width="68" height="68" alt="">
</p>
<h1 align="center">ZashHub</h1>
<p align="center"><b>在一个页面管理多台 OpenWrt 的 Zashboard</b></p>
<p align="center">
  <a href="https://github.com/Keviince/zashhub/actions/workflows/check.yml"><img alt="构建与发布" src="https://github.com/Keviince/zashhub/actions/workflows/check.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/Keviince/zashhub/pkgs/container/zashhub">GHCR 镜像</a> · Linux amd64 / arm64
</p>
<p align="center">
  <a href="#quickstart">快速部署</a> ·
  <a href="#authentik">Authentik 登录</a> ·
  <a href="#devices">设备接入</a> ·
  <a href="docs/deployment.md">部署与排障</a>
</p>

ZashHub 是一个自托管的多设备控制台。左侧按分组查找路由器，点击设备就能在右侧打开它的完整 Zashboard，默认进入代理页。手机上点左上角按钮即可切换设备。

服务器负责连接各台路由器。假如你已用 NetBird 连接家里、办公室和异地设备，只要部署主机能访问各自的控制端口，手机和电脑就只需访问控制台与 Authentik。

![ZashHub 电脑端。左侧切换两台示例设备，右侧直接选择代理节点。](docs/screenshots/desktop.png)

<details>
<summary>查看手机端设备切换和代理页</summary>
<p align="center">
  <img src="docs/screenshots/mobile.png" width="300" alt="移动端设备抽屉">
  <img src="docs/screenshots/proxies.png" width="300" alt="移动端代理页">
</p>
</details>

## 功能

- **切换设备**　支持 Nikki、Mihomo 和 OpenClash 提供的兼容控制 API。不同标签页可以分别操作不同路由器。
- **快速录入**　粘贴面板链接即可提取地址、端口和密钥。支持分组、搜索和在线检测。
- **原版面板**　内置 [Zashboard v3.30.0](https://github.com/Zephyruso/zashboard/releases/tag/v3.30.0)，通过 HTTP 和 WebSocket 转发控制、流量、连接和日志。
- **单账号登录**　使用 Authentik OIDC、授权码和 PKCE。以账号的 `sub` 限制访问。
- **凭据保护**　设备信息用 AES-256-GCM 加密保存。服务端为请求添加认证信息，设备列表不回显密钥。
- **单域名部署**　Go 服务内置前端，支持 Linux amd64 和 arm64。只需一个 HTTPS 域名，无需逐台配置子域名。

<a id="quickstart"></a>
## 认证模式与 WebConsole

通过 `AUTH_MODE` 选择一种模式。默认 `oauth2`，已有部署升级后保留原来的登录流程。修改 `.env` 后执行 `docker compose up -d`，保留原数据目录和 `ENCRYPTION_KEY`。

| AUTH_MODE | 访问方式 | 需要的配置 |
| --- | --- | --- |
| `oauth2` | Authentik OIDC，兼容 `oidc` 别名 | 下文的 `OIDC_*` 变量与 HTTPS 回调 |
| `basic` | HTTP Basic，可由 WebConsole 代填 | `BASIC_AUTH_USER` 和 `BASIC_AUTH_PASSWORD` |
| `none` | 任何能连到服务的客户端都有完整管理权限 | 仅限受控隔离网络，禁止公开端口 |

在 WebConsole 内代理时，将两个容器接入同一个受信任的 Docker 网络，移除本服务的 `ports` 映射和旧的公网反代。保留服务原有的出站网络以便访问设备。`.env` 示例为

```dotenv
AUTH_MODE=basic
PUBLIC_URL=http://zashhub:8080
BASIC_AUTH_USER=webconsole
BASIC_AUTH_PASSWORD='替换为独立的随机密码'
```

用 `openssl rand -hex 32` 生成密码。也可只设置 `BASIC_AUTH_PASSWORD_FILE`，将密码文件只读挂载到对应的容器路径。用户名不能包含冒号，账号和密码会去除首尾空白。外部入口使用 HTTPS，Basic 凭据只在隔离的同机网络内用 HTTP 传递。

在 WebConsole 选择「HTTP Basic Auth」，设备地址与 `PUBLIC_URL` 完全一致，入口路径为 `/`，填入上面的账号和密码。WebConsole 会重写 Host 和 Origin。`none` 对应「手动登录代理」。这两种模式均跳过 OIDC 初始化，保留 Host、来源和 CSRF 检查。通过 WebConsole 访问时请在门户退出。`GET /healthz` 仅检查进程，无需认证。

## 认证模式与 WebConsole

通过 `AUTH_MODE` 选择一种模式。默认 `oauth2`，已有部署升级后保留原来的登录流程。修改 `.env` 后执行 `docker compose up -d`，保留原数据目录和 `ENCRYPTION_KEY`。

| AUTH_MODE | 访问方式 | 需要的配置 |
| --- | --- | --- |
| `oauth2` | Authentik OIDC，兼容 `oidc` 别名 | 下文的 `OIDC_*` 变量与 HTTPS 回调 |
| `basic` | HTTP Basic，可由 WebConsole 代填 | `BASIC_AUTH_USER` 和 `BASIC_AUTH_PASSWORD` |
| `none` | 任何能连到服务的客户端都有完整管理权限 | 仅限受控隔离网络，禁止公开端口 |

在 WebConsole 内代理时，将两个容器接入同一个受信任的 Docker 网络，移除本服务的 `ports` 映射和旧的公网反代。保留服务原有的出站网络以便访问设备。`.env` 示例为

```dotenv
AUTH_MODE=basic
PUBLIC_URL=http://zashhub:8080
BASIC_AUTH_USER=webconsole
BASIC_AUTH_PASSWORD='替换为独立的随机密码'
```

用 `openssl rand -hex 32` 生成密码。也可只设置 `BASIC_AUTH_PASSWORD_FILE`，将密码文件只读挂载到对应的容器路径。用户名不能包含冒号，账号和密码会去除首尾空白。外部入口使用 HTTPS，Basic 凭据只在隔离的同机网络内用 HTTP 传递。

在 WebConsole 选择「HTTP Basic Auth」，设备地址与 `PUBLIC_URL` 完全一致，入口路径为 `/`，填入上面的账号和密码。WebConsole 会重写 Host 和 Origin。`none` 对应「手动登录代理」。这两种模式均跳过 OIDC 初始化，保留 Host、来源和 CSRF 检查。通过 WebConsole 访问时请在门户退出。`GET /healthz` 仅检查进程，无需认证。

## 快速部署（OAuth2）（OAuth2）

准备一台安装了 Docker 和 Compose v2 的 Linux 服务器或 NAS、一个 HTTPS 域名以及一个 Authentik 应用。示例域名为 `zash.example.com`。默认使用 GitHub Actions 构建的双架构镜像，Docker 会按主机架构选择版本。

```bash
docker pull ghcr.io/keviince/zashhub:latest
```

### 1. 下载并准备配置

首次部署只需下载 [compose.yaml](compose.yaml) 和 [.env.example](.env.example)。也可以克隆整个仓库。已有部署请直接看[更新与备份](#update)，保留原来的 `.env`。

```bash
mkdir zashhub && cd zashhub
curl -fsSLO https://raw.githubusercontent.com/Keviince/zashhub/main/compose.yaml
curl -fsSLo .env https://raw.githubusercontent.com/Keviince/zashhub/main/.env.example
chmod 600 .env
mkdir -p data
chmod 700 data
id -u
id -g
```

首次部署执行 `openssl rand -hex 32`，把输出的 64 位十六进制字符串填入 `.env` 的 `ENCRYPTION_KEY`。**升级、迁移或恢复已有数据时请使用原密钥。**

<a id="authentik"></a>
### 2. 配置 Authentik 和 .env

在 Authentik 中创建 **OAuth2/OpenID Provider** 并关联应用。客户端类型选择 **Confidential**，Scope 使用 `openid profile`，Issuer 采用默认的每个应用独立模式。建议选择一个用于签名的 Signing Key。

将回调地址设置为严格匹配的 `https://zash.example.com/auth/callback`。把域名换成你的实际域名。使用文本编辑器打开 [`.env` 模板](.env.example)，在你刚复制的 `.env` 中填写以下内容。

```dotenv
PUBLIC_URL=https://zash.example.com
OIDC_ISSUER=https://auth.example.com/application/o/zashhub/
OIDC_CLIENT_ID=你的客户端ID
OIDC_CLIENT_SECRET='你的客户端密钥'
OIDC_ALLOWED_SUB=__discover__
OIDC_SIGNING_ALG=asymmetric
ENCRYPTION_KEY=首次生成的64位十六进制密钥

BIND_ADDRESS=127.0.0.1
HOST_PORT=8787
PUID=1000
PGID=1000
ZASHHUB_IMAGE=ghcr.io/keviince/zashhub:latest
```

- `PUBLIC_URL` 填浏览器实际访问的 HTTPS 根地址，不带子路径。Issuer 请复制发现文档中的完整 `issuer` 字段，保留末尾斜杠。
- 若 Authentik 未选择 Signing Key，把 `OIDC_SIGNING_ALG` 改为 `HS256`，并使用至少 32 字节的随机 Client Secret。
- 设置 `PUID` 和 `PGID` 为创建 `data/` 的用户与组 ID，通常就是前面 `id -u` 和 `id -g` 的输出。
- 已知账号的 `sub` 时可直接填写。保留 `__discover__` 会启用只显示本人标识的模式，所有账号都无法访问设备。

### 3. 反向代理与启动

把 `https://zash.example.com` 反向代理到 `http://127.0.0.1:8787`。保留原始 Host 和 WebSocket 升级请求。同机反代可参考 [Caddy](Caddyfile.example) 或 [Nginx](nginx.conf.example)。反代也在容器里时，参见[网络配置](docs/deployment.md#network)。

```bash
docker compose config --quiet
docker compose pull
docker compose up -d
docker compose ps
docker compose logs --tail 50 zashhub
```

打开控制台，点击「使用 Authentik 登录」。如果首次使用 `__discover__`，页面会拒绝访问并显示当前账号的 `sub`。确认是自己的账号后，将这个值原样填入 `.env` 的 `OIDC_ALLOWED_SUB`，执行以下命令并重新登录。

```bash
docker compose up -d
```

<a id="devices"></a>
## 接入路由器

1. 点击「添加设备」，填写名称，选择 Nikki、Mihomo 或 OpenClash，按需填写分组。
2. 在「控制地址」中粘贴已有的 Zashboard 链接，或者直接填 `http://100.80.0.8:9090` 并单独输入该设备的控制密钥。
3. 核对解析出的 IP 和端口能从服务器访问。点击「保存并连接」，验证通过后会打开 `#/proxies`。

| 现有条件 | 应填写的地址 |
| --- | --- |
| OpenWrt 本身加入了 NetBird | 该设备的 NetBird IP 或可解析的内网域名，加上控制端口 |
| 通过 NetBird 路由到远端局域网 | 服务器可以访问的局域网 IP 和控制端口 |
| 现成的面板分享链接 | 直接粘贴。程序优先读取 `hostname`、`host` 和 `port`，请核对最终目标 |

控制端口以插件中的 External Controller 设置为准。它与 LuCI 管理端口、代理流量端口用途不同。不要公开含真实 `secret` 的分享链接。

OAuth2 模式下OAuth2 模式下已部署 [web-console](https://github.com/Keviince/web-console) 时，只需添加一个「普通链接」，指向 ZashHub 的 HTTPS 根地址。两个应用独立验证身份，可复用浏览器已有的 Authentik 登录状态。

<a id="update"></a>
## 更新与备份

在部署目录执行以下两条命令即可更新镜像。若之前是从源码部署，先用 `git pull --ff-only` 更新仓库或下载新版 [compose.yaml](compose.yaml)，保留原 `.env` 与 `data/`。从离线包迁移时请参阅[迁移说明](docs/deployment.md)。

```bash
docker compose pull
docker compose up -d
```

[发布工作流](.github/workflows/check.yml) 通过检查后才会推送镜像。合并到 `main` 时更新 `latest`，另保留 `sha-` 加提交哈希前 12 位的标签。推送 `vX.Y.Z` 标签时发布 `vX.Y.Z` 和 `X.Y.Z`，不覆盖 `latest`。可将 `.env` 中的 `ZASHHUB_IMAGE` 改为[已发布的具体标签](https://github.com/Keviince/zashhub/pkgs/container/zashhub)或摘要来固定版本。

需要自己编译时请克隆完整仓库，使用[源码构建配置](docs/deployment.md#build)。

请分开备份 `data/devices.enc` 与保存原始加密密钥的 `.env`。不要将 `.env` 提交到仓库或分享包含真实配置的 `docker compose config` 输出。只检查语法时使用 `docker compose config --quiet`。

[部署与排障](docs/deployment.md) 包含旧版本迁移、容器网络、域名与证书、配置项说明、开发测试和常见问题。

## 上游项目

ZashHub 使用 [Zashboard](https://github.com/Zephyruso/zashboard) 作为内嵌面板，连接各设备的 [Mihomo API](https://wiki.metacubex.one/api/)。上游面板许可见 [panel/LICENSE.txt](panel/LICENSE.txt)，其他第三方声明见 [licenses](licenses)。
