# 独立网关部署

[返回首页](../README.md) · [配额与计时](quotas.md) · [故障排查](#故障排查) · [撤回](#撤回)

适合没有爱快设备，或希望把计量、规则和管理凭据与其他实例分开的家庭网络。先用一台终端验证，期间保留原网关和 DNS 地址，便于随时撤回。

## 启动前

- **运行环境**需要原生 Linux Docker Engine、有线局域网接口、支持多 MAC 的交换机或虚拟交换机，以及 nftables 和策略路由。Compose 插件需支持 `!reset` 和 `!override`。Docker Desktop 可用于演示。
- **地址规划**需要一个为网关预留的同网段 IPv4 地址，以及一台已固定 IPv4 的测试设备。旁路地址须避开 DHCP 地址池、主路由、宿主机和上游。
- **隔离范围**包括独立项目名、状态卷、管理凭据和本地规则目录。请勿复用带有爱快私有目录的卷。独立版不加载常规实例的 `steward.env`、爱快绑定或发布密钥，关闭外部采集、订阅更新及发布任务。
- **与已有部署共存**时还需检查端口和 Docker 网络。若同网段已有 macvlan 网络，先规划复用或隔离方案，避免创建冲突的地址池。仅换项目名无法解决子网冲突。

以下命令均在仓库根目录执行。使用新检出的源码，检查当前 shell 中已有的 `STEWARD_*` 变量，避免覆盖示例文件的值。

## 配置测试终端

```sh
cp -n standalone.env.example standalone.env
chmod 600 standalone.env
```

编辑 `standalone.env`。示例中的 `192.0.2.0/24` 是文档网段，**启动前必须替换**。所有 LAN 地址使用同一套实际规划。

| 变量 | 示例 | 含义 |
| --- | --- | --- |
| `STEWARD_PARENT` | `eno1` | 宿主机有线网卡名，可用 `ip -br link` 核对 |
| `STEWARD_NETWORK`、`STEWARD_PREFIX` | `192.0.2.0`、`24` | 分开填写网络地址与前缀长度 |
| `STEWARD_ROUTER` | `192.0.2.2` | 主路由，容器自身的默认网关 |
| `STEWARD_ADDRESS` | `192.0.2.9` | 旁路网关地址，稍后填入终端的网关和 DNS |
| `STEWARD_UPSTREAM` | `192.0.2.3` | 受管终端的下一跳，可选主路由或已有上游网关 |
| `STEWARD_DNS` | `192.0.2.3` | 解析服务器 IPv4，端口 53，避免指回旁路机 |
| `STEWARD_CLIENTS` | `'["192.0.2.42"]'` | JSON 数组，列出受管终端，不要包含网关、宿主机或 DNS |
| `STEWARD_LAN_ACCESS` | `false` | 默认只允许名单接入。开启后同网段其他终端可主动使用转发和 DNS，计量及应用限制仍只针对名单 |
| `STEWARD_CONSOLE_PORT` | `8788` | 宿主机回环管理端口，允许 1024 至 65535 |

默认样例启用 `STEWARD_OBSERVE_ONLY=true`，采集器为 `packet`，会话对照为 `compare`。网关配置固定启用 nDPI 和按连接计量。保留这组值完成第一次验证。

## 检查并启动

使用同一个 shell 执行以下命令，后续步骤复用这个函数。重新打开终端时，请重新设置当前项目名和函数。

```sh
steward_project=lan-steward-observe
steward_compose() {
  docker compose -p "$steward_project" --env-file standalone.env \
    -f compose.gateway.yaml -f compose.standalone.yaml "$@"
}
steward_compose config --quiet
steward_compose build gateway
steward_compose up -d --no-build --wait --wait-timeout 120
steward_compose ps
```

`config --quiet` 检查合并配置，无法判断实际地址冲突或物理网络是否支持 macvlan。第一次构建需要联网获取依赖。网关容器启动时先保护转发路径，等待 DNS、转发规则和采样器就绪。它不提供 DHCP，也不占用宿主机的 53 端口。

### 访问控制台

在 Docker 宿主机上打开 [本机管理页](http://127.0.0.1:8788/#quotas)。远程 NAS 可在管理电脑运行下面的命令，把 `user@nas-host` 替换为自己的 SSH 目标。

```sh
ssh -N -L 127.0.0.1:8788:127.0.0.1:8788 user@nas-host
```

自定义回环端口时，转发两端与浏览器地址都使用同一个端口。回环管理页不要求密码，请勿把它转发到整个局域网。手机访问可使用[局域网管理页](#局域网管理页)。

## 核验数据路径

先在宿主机查看网关状态。以下示例用默认端口，需安装 curl 和 Python 3。

```sh
curl -fsS http://127.0.0.1:8788/healthz
curl -fsS http://127.0.0.1:8788/api/quotas | python3 -c '
import json, sys
q = json.load(sys.stdin)
for key in ("standalone", "observe_only", "local_connection_only", "local_session_mode", "meter", "healthy", "last_sample", "inspection", "error"):
    print(key, q.get(key))
'
```

对照示例，前三项应为 `true`，会话模式应为 `compare`，采集器应为 `packet`。`healthy` 和 `inspection.ready` 均应为 `true`。隔几秒再查一次，`last_sample` 应前进。`inspection.identified` 表示已经识别过的连接数，`inspection.tracked` 表示当前仍在跟踪的连接数。若配置不符，先检查变量和日志，再接入终端。

1. 记录测试终端原来的网关和 DNS。只在这台终端上，将 IPv4 网关与 DNS 都设为 `STEWARD_ADDRESS`，其余网络配置保持原样。
2. 在终端上打开一个新网站并确认能解析和访问。再检查一台未接入终端，确认它仍能正常上网。健康检查成功不能代替这一步。
3. 打开「网络观察」→「新增观察」，选择受管设备和有规则的应用，点击「保存观察」。打开目标应用并产生一条新连接，核对识别数及匹配用量。仅观察时每日、单次、休息都为零，采用活跃流量计时。
4. 启用了下方的局域网管理页时，还可以对照网络活跃与会话估算。本地会话与连续观看估算会按窗口补计一定长度的缓存静默；缓存播放超过估算窗口、握手不可见或流量走了别的出口时，用量仍可能不增长。请先排查路径，避免直接扩大限制范围。

## 从观察切到正式限时

`STEWARD_OBSERVE_ONLY` 控制能否限制，`STEWARD_LOCAL_SESSION` 控制如何估算。**仅设置 `compare` 仍可能执行已有配额。** 观察模式才会拒绝非零时限、手动阻断、分类暂停和提前休息。

观察记录与正式配额的校验条件不同。建议保留观察卷，并为正式实例使用新的项目名。

1. 先恢复测试终端原网关和 DNS。确认 `steward_project` 仍是 `lan-steward-observe`，按[撤回](#撤回)停止观察实例，释放端口和旁路地址。
2. 将 `standalone.env` 中的 `STEWARD_OBSERVE_ONLY` 改为 `false`。保留 `STEWARD_LOCAL_SESSION=compare` 即可按原有流量计时规则执行。
3. 在已定义上面函数的 shell 中启动正式实例。

```sh
steward_project=lan-steward-standalone
steward_compose config --quiet
steward_compose up -d --no-build --wait --wait-timeout 120
steward_compose ps
```

4. 复查 `/api/quotas`。正式模式会省略值为假的 `observe_only` 字段。按需为正式项目启用管理页。重新接入测试终端，设置一条[测试配额](quotas.md#如何验收)，核对到限、休息、恢复后再扩大名单。观察卷中的记录不会自动迁移。

## 局域网管理页

独立版用 [compose.standalone-console.yaml](../compose.standalone-console.yaml) 叠加登录管理页。此配置复用管理服务定义，只接入专用凭据、会话卷和网关套接字，不挂载常规实例的设备清单、日志与 APK 目录。

首次配置可用 `htpasswd` 交互生成 bcrypt 哈希。以下命令在宿主机运行，使用空的凭据目录和与 `STEWARD_ADMIN_USER` 一致的用户名。已准备好 `password.hash` 时跳过。证书和私钥仍需单独提供。

```sh
private_dir=/etc/lan-steward-standalone/private
sudo install -d -m 0700 -o 10001 -g 10001 "$private_dir"
sudo sh -ec 'umask 077
test ! -e "$1/password.hash"
record=$(htpasswd -nBC 12 "$2")
printf "%s\n" "${record#*:}" > "$1/password.hash"
chown 10001:10001 "$1/password.hash"' sh "$private_dir" admin
```

1. 在宿主机准备专用凭据目录，放入只含 bcrypt 哈希的 `password.hash`，以及匹配管理主机地址的 `console.crt`、`console.key`。容器内 UID 10001 要能读取它们。目录放在仓库外，不要复用其他项目的密码与密钥。
2. 在 `standalone.env` 末尾启用管理页样例。修改 `STEWARD_ADMIN_IP`、`STEWARD_ADMIN_CIDR`、`STEWARD_ADMIN_USER`、`STEWARD_PRIVATE_DIR` 与端口。管理地址是 **Docker 宿主机** 的地址，区别于终端填写的旁路地址。
3. 保持同一项目名，在网关运行时执行以下命令。

```sh
steward_admin() {
  steward_compose -f compose.standalone-console.yaml "$@"
}
steward_admin config --quiet
steward_admin build admin
steward_admin up -d --no-build --no-deps --wait admin
steward_admin ps
```

通过 `https://<管理主机地址>:18085/` 登录。切换项目时，`sessions` 卷按项目隔离。若需要从家庭 VPN 管理，`STEWARD_ADMIN_VPN_IP` 只填管理手机在服务端可见的单个私有 IPv4。此设置与下文的受管终端路由互相独立。

## 本地应用规则

网关启动时读取内置签名规则。私有应用使用 [apps.example.json](../deploy/standalone/apps.example.json) 的格式。可在示例环境中将 `STEWARD_LOCAL_APPS_FILE` 设为 `/run/local-apps/apps.example.json`，验证目录能显示“本地视频示例”。样例使用保留域名，不能识别真实视频。

- `STEWARD_RULES_DIR` 是宿主机目录，只读挂到 `/run/local-apps`。`STEWARD_LOCAL_APPS_FILE` 填容器内的文件路径。
- 使用 UTF-8 JSON 数组，文件上限 4 MiB。应用名需唯一，不能与内置名称重名。主机名使用小写精确域名，避免共享域名和支付域名。
- 文件必须是普通文件，不能是符号链接。允许 UID 10001 读取，组和其他用户不得写入。只改文件内容可重启网关读取，改变环境变量或挂载须用相同 Compose 组合执行 `up -d --no-build --wait` 重新创建。
- 新映射只在本机使用。独立网关不会把私有规则发布到公共仓库。

## 一个 VPN 终端

这是解封装之后的 IPv4 转发路径。需要已有 VPN 路由器能按源地址转发，并保留终端源 IP。VPN 客户端连接成功本身不能证明流量经过网关。

- `STEWARD_ROUTED_CLIENT` 填 LAN 网段之外的一个私有 IPv4。这个地址必须同时列在 `STEWARD_CLIENTS` 里。例如路由终端填 `10.77.0.2`，名单填 `'["10.77.0.2"]'`。
- `STEWARD_ROUTER` 必须是同网段、能向 VPN 终端回送数据的路由器，且与 `STEWARD_UPSTREAM` 不同。使用 `STEWARD_METER=packet`。网关会核对路由器的 MAC 和单主机回程路由。
- 在 VPN 路由器侧仅将该终端需要的流量转给旁路机。先用观察配置核对请求与回包，再看匹配流量。仓库不配置 VPN 服务或远端路由器。

如果只需要待命转发，使用独立的空状态卷，保留 `STEWARD_OBSERVE_ONLY=true`、`STEWARD_LOCAL_SESSION=compare` 和明确的主路由，设置 `STEWARD_CLIENTS='[]'`、`STEWARD_LAN_ACCESS=true`、`STEWARD_METER=off`，清空 `STEWARD_ROUTED_CLIENT`。此时 `standby=true`，没有受管终端，也没有流量采样。重新加入设备时把采集器改回 `packet`。

## 故障排查

| 现象 | 检查与处理 |
| --- | --- |
| 配置解析不认识 `!reset` 或 `!override` | 检查 `docker compose version`，使用支持这两个标签的 Compose 插件 |
| 网关无法启动 | 执行 `steward_compose logs --tail 80 gateway`。核对网卡、地址池、上游邻居、转发权限和规则目录 |
| 启动时报告有私有目录或已有不兼容配额 | 核对 `steward_project` 和卷。使用专用项目名，保留旧卷，不要删除旧状态来绕过校验 |
| 网页能打开但不计时 | 检查受管 IP、终端默认路由、可执行域名、阈值、`inspection.ready`，再用新连接验证 |
| 有 DNS 拒绝，已有视频仍能继续 | 检查是否已缓存、是否绕过该网关、握手是否可见。独立版对未识别连接放行 |
| 只有管理页不通 | 检查管理地址、允许网段、证书、凭据权限、`steward_admin logs --tail 80 admin` 及回环端口配置 |

## 撤回

先将终端的网关和 DNS 恢复为原值。有 VPN 路由时先撤回上游针对该终端的转发策略。确认终端恢复联网，再在当前项目下执行下列命令之一。

```sh
# Gateway and loopback console only
steward_compose down
```

```sh
# Gateway with the optional admin service
steward_admin down
```

保留命名卷，避免使用 `down -v`。网关持久数据在 `state`，管理登录数据在 `sessions`，`console` 卷用于共享 Unix 套接字。任何时候都不要把状态卷、登录材料或真实终端清单提交到 Git。
