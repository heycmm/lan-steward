# 常规 Docker 部署

[返回首页](../README.md) · [独立网关](standalone.md) · [规则更新](rules.md)

本页适用于需要在线规则任务、传统 DNS 地址关联或爱快联动的实例。只使用内置签名规则与本地连接识别时，按[独立网关部署](standalone.md)操作。

## 审阅和演示

在仓库根目录执行 `docker compose up -d --build --wait`，默认进入审阅。打开[本机控制台](http://127.0.0.1:8788)。审阅模式不会接管 DNS 或转发，可以保存已批准的域名。演示使用合成数据，按[首页示例](../README.md#本地演示)启动。

- 在远程 NAS 上运行时，通过 [SSH 转发](standalone.md#访问控制台)访问回环端口。该端口没有登录保护。
- 可按需复制 [steward.env.example](../steward.env.example) 为 `steward.env`，权限设为 0600，填写需要的参数。容器的回环地址指向容器自身。拥有 Docker 管理权限的人可以查看容器环境变量。
- 如需手动同步，请先停止同一项目中使用该状态卷的审阅进程。同步需要联网。

```sh
docker compose down
docker compose run --rm --no-deps steward sync
STEWARD_MODE=review docker compose up -d --no-build --wait
```

## 常规旁路网关

使用原生 Linux Docker、有线 LAN 网卡和支持多 MAC 的网络。需要 nftables 和策略路由。安装前确认没有冲突的 Docker 网络，并为容器预留独立的固定地址。参考 [Docker macvlan 说明](https://docs.docker.com/engine/network/drivers/macvlan/)和[端口发布说明](https://docs.docker.com/engine/network/port-publishing/)。

1. 停止占用同一回环端口的演示或审阅项目。复制 [gateway.env.example](../gateway.env.example) 为 `gateway.env`，替换示例地址。参数含义见[地址表](standalone.md#配置测试终端)。
2. 复核接入范围。常规版示例设置 `STEWARD_LAN_ACCESS=true`，允许同网段其他终端选择该网关。只想放行名单内设备时，改为 `false`。流量计量与应用限制始终以受管名单为准。
3. 在仓库根目录检查配置并构建。

```sh
steward_gateway() {
  docker compose --env-file gateway.env -f compose.gateway.yaml "$@"
}
steward_gateway config --quiet
steward_gateway build gateway
steward_gateway up -d --no-build --wait --wait-timeout 120
steward_gateway ps
```

4. 等 `gateway` 与 `console` 就绪后，只让一台终端使用旁路地址作为 IPv4 网关和 DNS，进行[实际验收](quotas.md#如何验收)。容器不开 DHCP，也不把 53 端口发布到宿主机。
5. 诊断时先运行 `steward_gateway logs --tail 80 gateway console`。变更上游或上游网卡时，重新创建网关以刷新邻居信息。上游会看到经过 SNAT 的旁路机地址，按原终端 IP 分流的策略需另行验证。

### 计量与连接识别

| 方式 | 配置与限制 |
| --- | --- |
| packet | 默认 C 采集器，按包头计量 TCP/UDP 有效载荷，适合不能使用 eBPF 的主机 |
| ebpf | 给所有 `steward_gateway` 命令在子命令前增加 `-f compose.ebpf.yaml`。需要支持 BPF 系统调用和 CAP_BPF 的宿主机。部分嵌套环境不支持 |
| off | 在 `gateway.env` 设置 `STEWARD_METER=off`。保留基础转发与 DNS 策略。先停用已启用的本地配额，否则网关会拒绝启动 |

采集器排除分片、纯 ACK、局域网内部和 53/853 端口。每轮最多 8,192 个流量键。超限或丢包会使相应周期无效。采集后端无法启动时会明确报错。请不要通过改用特权容器或关闭宿主机安全策略绕过错误。

常规版默认 `STEWARD_INSPECT=off`。配合 packet 或 ebpf 可启用 `ndpi`，让可见的连接归属优先于 DNS 推断。与独立版的区别见[规则识别路径](rules.md#识别路径)。

### 带登录的管理页

在 `gateway.env` 中设置 `STEWARD_ADMIN_IP`、`STEWARD_ADMIN_CIDR`、`STEWARD_ADMIN_USER` 和 `STEWARD_PRIVATE_DIR`。凭据目录、证书文件和 VPN 管理地址要求同[独立管理页](standalone.md#局域网管理页)。使用下面的常规版叠加文件。

```sh
steward_gateway -f compose.console.yaml config --quiet
steward_gateway -f compose.console.yaml up -d --build --no-deps --wait admin
```

默认地址为 `https://<管理主机地址>:18085/`。可通过 `STEWARD_ADMIN_PORT` 调整端口。普通会话有效期为 12 小时，保持登录最长 30 天，退出时撤销当前会话。会话摘要和设备备注由 `sessions` 卷保存。

默认采用 HTTPS。仅在可信的私有网络中，`STEWARD_ADMIN_SCHEME=http` 可使用私有或回环管理地址及相应网段。HTTP 传输的登录与会话没有加密，切换协议后需要重新登录。不要将管理页开放到公网。

[compose.console.yaml](../compose.console.yaml) 支持只读清单、日志和安卓下载目录。清单仅供核对，不会把新设备自动加入监管。若有自行构建并签名的内网安装包，将其命名为 `lan-steward.apk` 放入下载目录，登录后访问 `/#android`。可附带 `lan-steward.json`，其中的 `version` 为三段版本号，`size` 为字节数，`sha256` 为小写十六进制，`notes` 最多六条。提供元数据时，大小或摘要不符会暂停下载。

如果已经使用可信的私有安卓发行器，可给管理页配置单独的只读发布目录，让现有登录后的下载安装包自动跟随 `latest.json`，避免独立保存旧安装包。在额外 Compose 叠加文件中，只挂载对应 LAN Steward 包的 `stable` 发布目录，而不要挂载发行审批、其他应用、签名密钥或整个发行存储：

```yaml
services:
  admin:
    environment:
      STEWARD_ANDROID_STABLE_DIR: /published-android
      STEWARD_ANDROID_STABLE_SIGNER_SHA256: "${LAN_ANDROID_SIGNER_SHA256:?Set the verified original certificate SHA-256}"
    volumes:
      - type: bind
        source: ${LAN_ANDROID_STABLE_DIR:?Set only the LAN stable release directory}
        target: /published-android
        read_only: true
        bind:
          create_host_path: false
```

该目录必须由已核对 APK 包名、版本、签名及完整摘要的可信发行器原子发布。管理页严格核对 v1 清单的包名（`me.czx.ikuainexus`）、频道、原签 SHA-256、版本、尺寸、无路径的文件名及同一打开文件的完整摘要；下载通用包，仍走原认证入口。配置后清单或文件不完整、校验失败均暂停下载，不回退到旧安装包。不配置时保留原 `/downloads` 兼容模式。

**管理页发布验收：** 发行目录在 Linux 上可以是发行用户拥有的 `0711`，文件 `0644`；管理容器为非所有者 UID/GID `10001:10001`。必须能按已知文件名读取并校验，同时不能枚举目录。不要用 root `ls`、已知文件 `test -r` 或放宽 ACL 代替验证。`Dockerfile.console` 持续以 UID 10001 运行 root 所有的 `0711` 目录、真实登录、完整下载及软链接拒绝回归。使用已授权的项目发布入口；先核对本项目的运维索引、当前运行镜像和发布身份，再只替换 `admin`，保持网关、会话和数据卷不变。已有其他项目的 NAS 发布入口不等于此项目授权。

正式切换前，在没有外部网络、真实登录数据或网关的临时候选容器中，以同一 UID 和只读挂载读取实际正式清单。使用临时测试账号走 `/admin/android` 和下载响应，核对原签记录、完整字节数及 SHA-256，并验证匿名访问 401；预检失败不切换。切换后核对管理容器健康、网关身份未变、静态文件及登录后的版本展示。无需把安装包另存到管理人员电脑来证明产物正确；若浏览器自身阻止 HTTP 可执行文件下载，不改变浏览器安全设置，采用现有可信内网 HTTPS 管理入口。

### 部署包与镜像

- **离线包**按宿主机架构选择 amd64 或 arm64。在含 `image.tar.gz` 的解压目录执行 `sh start.sh`，脚本会加载镜像并进入审阅模式。可用 `demo`、`review`、`gateway` 或 `ebpf` 参数。后两者需要 `gateway.env`。离线包的脚本不提供独立网关子命令。
- **私有仓库**使用部署机已有的只读拉取权限，设置 `STEWARD_IMAGE` 为镜像名和固定摘要，`STEWARD_PULL_POLICY=missing`，然后执行 `up -d --no-build --wait`。拉取时可按仓库提供的平台选择架构。管理页镜像分别使用 `STEWARD_UI_IMAGE` 和 `STEWARD_UI_PULL_POLICY`。使用多个 env 文件时先传镜像文件，再传网络文件，保持所有 Compose 命令的顺序一致。

## 停止与保留数据

先恢复终端原来的网关、DNS 及相关路由。带管理页时用 `steward_gateway -f compose.console.yaml down`，否则用 `steward_gateway down`。启用了 eBPF 时使用和启动时一致的叠加文件。不要加 `-v`，以保留配额、更新记录和登录数据。服务日志按每个容器最多两份、每份 5 MiB 轮转。
