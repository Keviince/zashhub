# 部署与维护

[返回首页](../README.md) · [配置模板](../.env.example) · [Compose](../compose.yaml) · [源码构建](#build)

## 拉取与更新镜像

默认通过 GitHub Container Registry 拉取 `ghcr.io/keviince/zashhub:latest`。部署主机只需安装 Docker 和 Compose，准备好 [compose.yaml](../compose.yaml)、按[快速部署](../README.md#quickstart)填写的 `.env` 和可写的 `data/` 目录。

在部署目录执行以下命令。首次启动和更新镜像使用同一组命令。

```bash
docker compose config --quiet
docker compose pull zashhub
docker compose up -d
docker compose ps
```

GitHub Actions 在 `main` 发布成功后更新 `latest`，并为该次提交保留 `sha-` 加提交哈希前 12 位的标签。推送 `vX.Y.Z` 格式的 Git 标签后，发布任务会生成 `vX.Y.Z` 和 `X.Y.Z` 两个镜像标签。若需固定版本或回退，请将 `ZASHHUB_IMAGE` 设为包含实际标签或摘要的完整镜像名，再执行上面的命令。更换版本前请备份数据和密钥。

下文的[源码构建](#build)和[宿主机网络](#network)使用额外的 Compose 文件。选用这些配置时，后续所有 Compose 命令都要沿用对应的 `-f` 参数。

## 配置表

所有默认部署参数都由 Docker Compose 从项目目录的 `.env` 读取。编辑后执行 `docker compose up -d` 重新创建受影响的容器。仅重启旧容器不会加载新环境变量。

| 变量 | 含义 |
| --- | --- |
| `ZASHHUB_IMAGE` | 默认 `ghcr.io/keviince/zashhub:latest`。使用 `compose.build.yaml` 时固定为本地镜像 `zashhub:local` |
| `AUTH_MODE` | 默认 `oauth2`，另支持 [Basic 和无认证模式](../README.md#认证模式与-webconsole)。仅 OAuth2 需要下列 OIDC 配置 |
| `PUBLIC_URL` | 浏览器或 WebConsole 请求的根地址，OAuth2 使用 HTTPS。不要附带路径、查询参数或默认端口 443 |
| `OIDC_ISSUER` | [Authentik Provider](https://docs.goauthentik.io/add-secure-apps/providers/oauth2/) 的独立 issuer，保留尾部斜杠 |
| `OIDC_CLIENT_ID` | Confidential 客户端 ID |
| `OIDC_CLIENT_SECRET` | 客户端密钥。建议用单引号包裹，避免 Compose 展开其中的美元符号 |
| `OIDC_ALLOWED_SUB` | 唯一可访问的账号标识。默认 `__discover__` 只显示已认证的本人 sub，不能进入控制台 |
| `OIDC_SIGNING_ALG` | `asymmetric` 使用 Provider 的公钥，`HS256` 使用客户端密钥验签 |
| `ENCRYPTION_KEY` | 设备文件的 AES-256 密钥，32 字节，写成 64 位十六进制 |
| `BIND_ADDRESS` / `HOST_PORT` | 默认 `127.0.0.1:8787`，只供宿主机反代访问 |
| `PUID` / `PGID` | 容器内进程的 UID 和 GID，默认均为 1000，应与挂载目录的所有者一致 |
| `GO_MODULE_PROXY` | 仅在源码构建时传给 Dockerfile，默认 `https://proxy.golang.org,direct` |

默认 Compose 将两项密钥传入容器环境。能查看 Docker 容器配置的管理员也可以读取这些值。限制宿主机与 Docker 管理权限，设置 `.env` 权限为 `600`。不要提交 `.env` 或分享完整的 `docker compose config` 输出，验证配置请使用 `docker compose config --quiet`。如需自定义部署，程序仍可从 `OIDC_CLIENT_SECRET_FILE`、`ENCRYPTION_KEY_FILE` 读取挂载文件。同一个密钥只能显式选用一种来源。

## 从本地构建切换到 GHCR

如果现有部署已使用 `.env` 中的 `ENCRYPTION_KEY` 和 `OIDC_CLIENT_SECRET`，请备份并保留原 `.env` 和 `data/`。更新仓库或替换 `compose.yaml` 后，去掉 `-f compose.build.yaml` 和 `--build`，按上方步骤拉取并启动。旧 `.env` 未设置 `ZASHHUB_IMAGE` 时自动使用默认镜像。如果此前固定了本地镜像名，请删除该行或改为 GHCR 镜像名。使用宿主机网络的部署仍需保留 `-f compose.yaml -f compose.host.yaml`。

使用带预编译程序的离线包时，目录中的 `compose.override.yaml` 可能仍会自动启用离线构建。切换到 GHCR 时请在新目录使用新版 `compose.yaml`，或在原目录显式执行 `docker compose -f compose.yaml pull` 和 `docker compose -f compose.yaml up -d` 以跳过覆盖文件。

## 从早期离线包迁移

1. 在原目录停止旧实例，备份原 `.env`、`data/` 和 `secrets/`。启动新版前不要删除这些备份。
2. 在新目录克隆仓库，复制 `.env.example` 为 `.env`，沿用原域名、OIDC 配置、UID 和 GID。
3. 将旧 `secrets/encryption_key` 的内容原样填入 `ENCRYPTION_KEY`。将旧 `secrets/oidc_client_secret` 的内容填入 `OIDC_CLIENT_SECRET`。不要重新生成设备加密密钥。
4. 将旧 `data/devices.enc` 复制到新目录的 `data/`，保持原所有者和权限。执行 `docker compose pull zashhub` 和 `docker compose up -d`，确认登录及设备列表正常。

每套数据只启动一个写入实例。应用会校验密钥和加密文件完整性，遇到不匹配会停止启动。备份时保留同一套密钥与加密文件，并分开存放。

<a id="network"></a>
## 网络配置

```text
浏览器 ── HTTPS ──▶ 反向代理 ──▶ ZashHub ── NetBird / 内网 ──▶ Mihomo
    └────────── Authentik OIDC 登录 ────────┘
```

ZashHub 不需要 NetBird 管理令牌。它直接连接你录入的目标，没有自动发现或更改 NetBird 访问规则的功能。

- **同机原生反代**　使用 [Caddy](../Caddyfile.example) 或 [Nginx](../nginx.conf.example)，保留 Host、Origin、路径和 WebSocket 升级信息。不要为内嵌面板额外设置禁止所有 iframe 的响应头。
- **同机 Docker 反代**　将代理容器接入项目网络 `zashhub_default`，转发到 `http://zashhub:8080`。在代理容器内部访问 `127.0.0.1` 只会连回它自身。
- **其他主机反代**　将 `BIND_ADDRESS` 改为反代可达的专用内网 IP，限制端口来源。用户浏览器仍应只访问 HTTPS 域名。
- **访问目标**　允许私网 IPv4、IPv6 ULA 和常见 NetBird 使用的 CGNAT 地址段，排除环回、链路本地、已知元数据地址及公网目标。使用域名时检查实际拨号 IP。服务器需要能区分每个目标，异地同网段时优先使用各自的 NetBird IP。
- **证书**　控制端支持 HTTP 和证书可信的 HTTPS。使用私有 CA 时，将包含公有根及私有根的证书包只读挂载到容器的 `/etc/ssl/certs/ca-certificates.crt`。OIDC 与设备 HTTPS 都会校验证书。
- **访问边界**　建议通过 NetBird 策略和防火墙仅开放必要的控制端口，避免公网直连。反代不要记录登录回调查询参数、请求体或凭据。

若宿主机可访问设备而容器无法访问，先用 NetBird IP 排除 DNS 问题，检查 Docker 网段冲突和路由。Linux 用户可选用 [宿主机网络覆盖配置](../compose.host.yaml)。该配置需要支持 `!reset` 的新版 Docker Compose，固定绑定 `127.0.0.1` 和 `HOST_PORT`，适合同机原生反代。

```bash
docker compose -f compose.yaml -f compose.host.yaml pull zashhub
docker compose -f compose.yaml -f compose.host.yaml up -d
```

该模式不发布 Docker 端口，`BIND_ADDRESS` 不生效。控制台监听宿主机的 `127.0.0.1:${HOST_PORT}`，请确保端口空闲。

## 控制接口与面板

- 默认使用 `/version` 检测控制端是否能访问并通过鉴权。例如从部署主机执行 `curl -i --max-time 5 http://100.80.0.8:9090/version`，未提供密钥时返回 401 通常表示端口已可达。
- 目标地址支持 HTTP(S) 根地址和常见的 `/ui/` 链接。额外的 LuCI 登录页、非根路径 API 以及只提供代理流量的端口无法代替控制 API。
- 每个标签页选择自己的设备。每次转发都会校验登录状态、设备 ID 与配置版本。修改设备或删除记录会中止相关连接，改地址时需重新输入密钥。关闭 ZashHub 会话也会关闭对应的控制连接。
- 浏览器会话有效期为 8 小时。会话放在内存中，重启后需要重新登录。退出控制台不影响 Authentik 全局会话。
- 内置面板使用系统字体，禁用 PWA 注册与外部面板版本检测，按设备隔离浏览器偏好。切换后端通过外层设备列表完成。内置面板随应用更新，依赖外部联网的扩展功能可能不可用。面板内的重启、升级等操作会影响所选路由器。

## 常见问题

| 现象 | 处理方法 |
| --- | --- |
| 拉取镜像时报错 | 确认主机能访问 `ghcr.io`，所选标签已成功发布且有读取权限。也可使用下方的源码构建方式 |
| Compose 提示变量缺失 | 确认在项目根目录创建了 `.env`，已填入客户端凭据及加密密钥 |
| 目录权限错误 | 检查 `ls -ldn data`，将 `PUID` 和 `PGID` 改为该目录所有者的 UID 和 GID |
| 设备密钥错误 | 核对对应控制器的 Secret。点击右上角「编辑设备」重新填写 |
| 设备离线或返回内容异常 | 检查控制地址、监听端口、NetBird ACL 与防火墙，确认返回值为 Mihomo 版本 JSON |
| 登录跳转出错或收到 421 | 核对浏览器域名、`PUBLIC_URL`、反代 Host、严格回调地址和 issuer |
| 登录后提示没有权限 | 用正确账号核对页面上的 sub，填写 `OIDC_ALLOWED_SUB`，再执行 `docker compose up -d` |
| 令牌验证失败 | 检查服务器时间、签名方式、Client ID 和客户端密钥。HS256 至少需要 32 字节的随机密钥 |
| 白屏或没有实时流量 | 检查 iframe 策略、WebSocket、缓存及反代路径，确认反代没有改写响应头 |

<a id="build"></a>
## 从源码构建

如需测试本地改动，或暂时无法拉取发布镜像，可在完整的仓库目录中使用 [compose.build.yaml](../compose.build.yaml)。该文件将镜像名改为 `zashhub:local`，禁止拉取同名服务镜像。构建仍需获取 Go 基础镜像和模块依赖。使用与默认部署相同的 `.env` 和 `data/`。

```bash
docker compose -f compose.yaml -f compose.build.yaml config --quiet
docker compose -f compose.yaml -f compose.build.yaml up -d --build
```

同时使用宿主机网络时，改用以下命令。

```bash
docker compose -f compose.yaml -f compose.build.yaml -f compose.host.yaml up -d --build
```

更新时先获取新的源码，再次执行所选的 `up -d --build` 命令。只用默认的 `compose.yaml` 时，`--build` 不会构建本地源码。

## 开发与验证

在宿主机直接运行测试需要 Go 1.26。前端是直接嵌入可执行文件的静态资源，无需 Node.js。

```bash
go test -count=1 ./...
go vet ./...
```

- `internal/auth` 实现 OIDC 登录、签名验证、会话与 CSRF。测试使用模拟身份提供方。
- `internal/devices` 实现地址验证和加密存储。根目录的代理测试使用本地模拟控制器验证 HTTP 与 WebSocket。
- `web/` 包含控制台和面板适配代码。`panel/zashboard.zip` 是官方 [v3.30.0 dist-no-fonts.zip](https://github.com/Zephyruso/zashboard/releases/tag/v3.30.0)，SHA-256 为 `ec794e7c4daf4c839ecbc0a1292fdaf7bc7a6e3e4a4ce284db2b32379145c278`。升级需同时检查 `main.go` 中的校验值、`web/panel.html` 中的静态资源文件名和 `web/bridge.js` 中的适配逻辑。
- `go run . -generate-key` 可生成本地加密密钥。直接运行二进制时需要将配置导入进程环境，`.env` 文件由 Compose 负责解析。
