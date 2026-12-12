# LAN Steward

一台单网口 Linux 小主机或虚拟机，给指定终端提供 IPv4 旁路网关。终端的网关和 DNS 都指向这台旁路机。普通 DNS 请求先按本机策略判定，命中时返回 REFUSED，放行时转给设定的 DNS。其余受管 IPv4 外网流量由内核转到指定下一跳。主路由继续负责 DHCP 和其他设备的上网，不要求使用爱快。项目以家庭网络为首个场景，应用分类、DNS 策略、Linux 转发和模型建议各自独立。

## 快速体验

```sh
git clone https://github.com/heycmm/lan-steward.git
cd lan-steward
docker compose up -d --build --wait
```

打开 [使用配额](http://127.0.0.1:8788/#quotas)，预览设置不会改网络或执行真实计量。要接入真实终端，请先阅读下文的 [Docker 网关配置](#docker)。[公共域名规则](https://github.com/heycmm/lan-steward-rules) 单独发布，订阅者无需爱快或 GitHub 账号。

## 使用配额

在使用配额页选中设备和应用。可同时设置每日总额与单次上限。举例：每天 90 分钟，每次 20 分钟，休息 10 分钟。所有选中应用共享同一配额。日额度归零按北京时间 00:00，跨日休息保留到结束。

- **首次命中后固定倒计时**。达到流量阈值后才起算。播放缓冲、暂时离线或服务重启都不会把截止时间往后推。手动停用可冻结尚未走完的时段。
- **按活跃时间累计**。只对匹配到的应用且载荷速率达到阈值的连续采样计时。每日总额在两种模式中都按此口径计算。采样周期 5 秒，间隔超过 7 秒、时间回拨、采集丢失或重启时丢弃不可信时段并记录缺口。恢复后重新建立基线。
- **到期与提前休息**。拒绝目标设备的新 DNS 查询，并在 nftables 中按设备与已识别的 IPv4 地址阻断双向转发。内核规则集写入并读回成功后才开始完整休息。若无可唯一归属的 IP，只能限制普通 DNS。休息和日额同时存在时取较晚的解禁时间。
- **身份和隐私**。同一终端的多个固定 IPv4 地址可合并，到达阈值仅扣一次时间。检测到 MAC 冲突时暂停相应计量与拦截，请核对地址绑定。MAC 不是身份认证。按设备保存策略、已用秒数、适用的 MAC、期限和恢复用的短期目标 IP 关联，存放在 state 卷的 `quotas.json`（0600）。删除策略后相应记录移除，请勿公开该卷。

### 数据流与限制

```text
受管终端 ── IPv4 ──→ 旁路网关 ── nftables / 策略路由 / SNAT ──→ 选定的上游
                        │                     ↑
                     普通 DNS                 到期拦截
                        ↓                     │
                 客户端与目的地址映射 ──→ Go 配额时钟
                                             ↑
                              C / eBPF 双向有效载荷计数
```

只解析成功 DNS 应答中与查询相关的 A 记录，跟随 CNAME 链的最短 TTL。客户端与目的 IP 归属不明确时不按该地址计费。DNS 查询次数本身不启动配额。采集器按设备侧流量头部计量 TCP/UDP 有效载荷，排除分片、纯 ACK、局域网内部和 53/853 端口，不保存报文内容。每轮最多 8,192 个流量键，超限或丢包的周期标记无效。最长一小时的解析缓存、活跃流保活与当前限制窗口的地址保留用于匹配；新查询发现多个应用共用同一 IP 时停止用该地址拦截。

这些数值估算网络活跃时间，不代表屏幕前台时长。后台同步、共享 CDN、DNS 缓存、加密 DNS、代理隧道、IPv6 和直接连接 IP 都会影响准确性。未经过此网关的流量无法观察。应用关闭后即使无流量，已启动的固定倒计时也会继续。保守地只给需要管理的设备分配本机地址，其他终端继续沿用原网关。

## 先选应用，再接入终端

网关自带可离线使用的签名规则。安装后打开「应用目录」，选择一台名单内设备，搜索应用并展开受影响的域名。点击「按设备拦截」并确认，在「设备监管」试算同一域名，与另一台设备比较。解除时勾选「已拦截」，再点击「解除拦截」。

- 在旁路模式，应用拦截写入 `.state/blocks.json`，重启后保留。拦截会跟随同名、同分类应用的规则更新。请先解除应用拦截再移除设备。分类暂停独立计时，30 分钟后结束，重启清除。
- 演示和本地审阅模式不会接管转发，设备拦截仅供试算，重启清除。真实网关应先完成一台非关键终端的验证。
- 如果已有上游代理网关，请将 `STEWARD_UPSTREAM` 和 `STEWARD_DNS` 都设为其可用的 LAN 地址，保留现有主路由和代理的分流设置。不要将代理网关本身加入受管名单。

## Docker

### 选择流量采集方式

在 Linux 旁路模式下，控制台和 DNS 服务用 UID 10001 运行，专用监督进程管理采集器和限制集合。每秒检查到期条件，本地数据面仅按已授权的设备与目的地址更新 nftables。采集后端加载失败时明确报错，不会自动降级。

| 启动方式 | 适用环境 |
| --- | --- |
| `sh start.sh gateway` | 默认 packet，C 采集器用经典 BPF 过滤，只接收需要的头部。适合未开放 eBPF 的 NAS。 |
| `sh start.sh ebpf` | 用 eBPF socket filter 在内核汇总字节。需要允许 BPF 系统调用的 Linux 内核、Docker 和 CAP_BPF。嵌套容器可能不支持。 |
| 在 gateway.env 设置 `STEWARD_METER=off` | 关闭流量采集，仅做基础转发和 DNS 策略。已有启用的配额需要先停用，避免静默失效。 |

上面的启动脚本包含在部署包中。从源码运行 eBPF 模式时，在下文每条网关 Compose 命令的 `-f compose.gateway.yaml` 之后追加 `-f compose.ebpf.yaml`。无需把容器设为 privileged，也不要关闭整机安全策略。原生 systemd 服务仅提供 DNS 与基础转发，流量配额请使用 Docker 旁路模式。

演示和审阅可在支持 Linux 容器的 Docker Desktop 或 Linux 上运行。独立旁路转发需要原生 Linux Docker Engine、有线网卡、支持多 MAC 的交换机或虚拟交换机，并允许容器使用 nftables 和策略路由。建议 Docker Engine 28+ 和当前 Docker Compose 插件。管理页没有账号认证，绑定到宿主机回环地址。旧版 Engine 对本机端口的隔离有已知限制，见 [Docker 端口发布说明](https://docs.docker.com/engine/network/port-publishing/) 和 [macvlan 支持条件](https://docs.docker.com/engine/network/drivers/macvlan/)。

**Harbor 私有仓库**支持同一镜像引用自动选择 AMD64 或 ARM64。在部署机用有拉取权限的账号登录对应的 Harbor。Harbor 部署包已固定镜像摘要，解压后运行 `sh start.sh` 启动审阅和规则更新控制台。`sh start.sh demo` 只用于模拟。启动脚本先拉取指定版本，失败时终止。部署包不包含镜像、账号或令牌。

在源码目录使用私有镜像时，将 `STEWARD_IMAGE` 设为完整的仓库名与多架构摘要，并将 `STEWARD_PULL_POLICY` 设为 `missing`。两项写入本机 `.env`，不可提交凭据。使用 `docker compose up -d --no-build --wait`。切换到旁路模式时，依次使用 `--env-file .env --env-file gateway.env` 读取镜像和网络配置。如果要从源码构建，请先移除镜像覆盖设置。

**离线包**按宿主机架构选择 amd64 或 arm64，解压后进入目录，使用 `sh start.sh`。脚本加载本地镜像并运行审阅模式，不发布到镜像仓库。从源码构建时，在根目录运行 `docker compose up --build -d --wait`。默认访问 [本机 Docker 控制台](http://127.0.0.1:8788)。远程 NAS 可通过 `ssh -N -L 127.0.0.1:8788:127.0.0.1:8788 user@NAS地址` 访问，不要将管理页发布到整个局域网。

### 规则更新开关

访问 [规则更新](http://127.0.0.1:8788/#updates)。三个开关控制整套 Docker 实例，与当前选中的终端无关。默认启动 review，可在没有网关权限的容器内运行。gateway 模式下入口相同。演示和原生二进制只读，不启动这些任务。

| 任务 | 默认值（北京时间） | 数据范围 |
| --- | --- | --- |
| 订阅公共规则 | 开，04:15 | 从 GitHub 下载，验签后装入本实例，首次无缓存时先加载随镜像提供的快照并检查更新 |
| 采集爱快规则 | 关，02:45 | 维护者可选，只在本地核对应用分类、ID 和候选域名 |
| 发布公共规则 | 关，03:15 | 仅维护者启用，向 heycmm/lan-steward-rules 发布重新生成并签名的公共规则 |

每个任务单独设置时刻、开关并保存。立即运行只触发一次。定时失败当日最多额外重试一次。定时设置与上次结果存入 state 卷的 `updates.json`，重建后延续。实例必须保持运行，无需桌面助手、操作系统定时器或 GitHub Actions。

**维护者授权**仅在指定 Linux 发布机执行。普通用户不需要提供任何令牌或密钥。为该公开仓库准备只限本仓库、具有 [Contents 读写权限](https://docs.github.com/en/rest/git/refs) 的 GitHub 令牌，将其放在私有文件中。另准备与已发布公钥对应的原始 32 字节 Ed25519 签名种子。使用安全通道单独交付，切勿加入仓库、镜像、部署压缩包或聊天。进入部署包目录运行以下命令，参数为两个文件的路径。

```sh
sudo sh prepare-publisher.sh /secure/github_token /secure/signing_seed
```

安装器将文件以 UID 10001 和权限 0400 放进只读挂载的 `publisher-secrets/`。在源码目录部署时，从部署目录调用 `sudo sh deploy/docker/prepare-publisher.sh` 并提供上述路径。刷新状态，核对目标仓库，打开“发布公共规则”并确认保存。部署时不自动启用发布。配置通过本机检查后，仓库写权限仍需在真实发布时验证。单个实例发布即可。

发布任务只读内置的应用选择、独立域名映射和公钥，以及外部可分发的公共来源。它核对 GitHub 上的公钥、应用清单、许可和前一版签名；只更新 rules.json 与 source.json 两个文件，每天更新版本，同一天相同内容不重复提交。分支冲突时不会强推。采集和发布相互隔离，爱快识别数据不能直接作为公开特征；本机批准的规则也不会上传。新增公开应用须单独核实来源并更新维护端清单。

**只做审阅**时，可先按需把 `steward.env.example` 复制为 `steward.env`，设置权限 0600，填写爱快连接或大模型参数。容器的 127.0.0.1 指向容器本身。拥有 Docker 管理权限的用户可以查看传入的环境变量。不要把真实配置放在镜像或共享包中。

```sh
docker compose down
docker compose run --rm --no-deps steward sync
STEWARD_MODE=review docker compose up -d --no-build --wait
```

同步需要联网。未同步时演示使用内置示例。离线包也可用 `sh start.sh review` 启动审阅页。审阅在本机保存批准记录，不启用网关。请使用同一项目目录切换模式，保留命名卷。

**启用旁路网关**前，先运行 `docker compose down` 停止演示或审阅，复制 `gateway.env.example` 为 `gateway.env`。示例使用文档保留地址，必须替换。

| 参数 | 填写内容 |
| --- | --- |
| `STEWARD_PARENT` | Docker 宿主机现有有线 LAN 接口，如 eno1 |
| `STEWARD_NETWORK` 和 `STEWARD_PREFIX` | LAN 网络地址与前缀长度，分别填写 |
| `STEWARD_ROUTER` | 主路由的地址，作为容器自身的默认网关 |
| `STEWARD_ADDRESS` | 为旁路容器预留的独立地址，避开 DHCP 池和其他设备 |
| `STEWARD_UPSTREAM` 和 `STEWARD_DNS` | 受管设备的下一跳及解析服务器。若要保留原代理分流，可填原代理网关的地址 |
| `STEWARD_CLIENTS` | 指定终端的固定 IPv4，按示例填 JSON 数组，排除所有网关、宿主机和 DNS 地址 |

Harbor 包和离线包均可运行 `sh start.sh gateway`。源码构建方式使用以下命令。不要在同一网段重复创建已有的 Docker 网络。

```sh
docker compose --env-file gateway.env -f compose.gateway.yaml config --quiet
docker compose --env-file gateway.env -f compose.gateway.yaml build gateway
docker compose --env-file gateway.env -f compose.gateway.yaml up -d --no-build --wait
```

等 gateway 和 console 都健康后，先只把一台名单内终端的 IPv4 网关和 DNS 指向 `STEWARD_ADDRESS`。旁路容器在独立 macvlan 网络中运行，不开 DHCP，不发布宿主机 53 端口。它启动时先阻止转发，确认 DNS、上游和规则就绪后再放行。转发和 DNS 共用一个独立网络命名空间。网关监督进程使用网络管理、探测和降权所需的能力。应用使用 UID 10001，管理请求经过专用 Unix 套接字和无额外权限的 console 容器。默认管理端口 8788 可通过 `STEWARD_CONSOLE_PORT` 调整。普通模式只运行一个无额外能力的容器。

撤回时先恢复终端的旧网关和 DNS，然后运行 `docker compose --env-file gateway.env -f compose.gateway.yaml down`。普通模式运行 `docker compose down`。不要加 `-v`，该选项会删除项目命名卷。持久化数据在 state 卷（容器内 `/app/.state`）。console 卷只共享套接字。Docker 日志每容器最多轮转两份、每份 5 MiB。查看网关日志可使用 `docker compose --env-file gateway.env -f compose.gateway.yaml logs --tail 80`。

## 本机二进制体验

使用发行包里的二进制执行 `./lan-steward demo`。源码需要 Go 1.24 或更高版本。

```sh
go run . sync
go run . demo
```

打开 [本机控制台](http://127.0.0.1:8787)。选择家庭平板，试算 `www.bilibili.com`，审阅并暂停休闲娱乐，再次试算，然后切换到办公电脑核对隔离效果。演示数据为合成数据，只有本地管理页，不接管 DNS 或转发。省略 sync 可以离线使用内置样例。

## 分类、匹配与分析

- `sync` 从 [GitHub 独立规则库](https://github.com/heycmm/lan-steward-rules) 获取 [rules.json](https://raw.githubusercontent.com/heycmm/lan-steward-rules/main/rules.json)。使用内置 Ed25519 公钥验签，拒绝不合法主机、重复归属、旧版本回退和同版替换。网关独立运行，无需配置爱快、GitHub 账号或大模型。
- 首版覆盖 77 个应用。完整主机名优先，随后按最长 DNS 标签后缀匹配。目录中的“仅目录”仅作检索。共享站点可能被同时影响。数据包含项目维护的映射与 [V2Fly 社区域名列表](https://github.com/v2fly/domain-list-community) 的选定条目，不包含爱快私有 DPI 特征。第三方许可见 [LICENSE-V2FLY](LICENSE-V2FLY)。
- 维护端单独运行 `collect` 才会读取[官方分类对照表](https://yun.ikuai8.com/protocol_search.html)、本机已识别应用和最近一页访问记录，用于核对和审阅。需要时设置 `IKUAI_URL`（HTTPS 源站）、`IKUAI_TLS_NAME`（可选的证书名）和 `IKUAI_TOKEN`。只从设备读取，不修改路由器。私有目录、候选和批准记录不会上传到 GitHub。
- 按设备和分类累计当天的 DNS 查询次数，包括被拒绝的请求。服务重启或本地日期变化时清零。达到四个有样本的分类后，本机以一维两簇聚类识别高频组，仅在两组均值相差至少一倍时提示。参考值 `budget` 以查询次数计，填 0 表示不比较。缓存、重试和后台请求都会影响计数，不能由此推断使用时长或某人的行为。
- 可选大模型使用 `AI_ENDPOINT`（完整的 Chat Completions 地址，HTTPS 或本机回环 HTTP）、`AI_MODEL`、`AI_KEY`。仅点击分析时向所配置的服务发送至多 12 个分类的名称、临时编号、计数和参考值。模型只能建议观察、复核或考虑限制，无法改动策略。用户审阅具体域名后可暂停 30 分钟或提前恢复。暂停仅存内存，重启清除。

## 审阅爱快域名候选

在专用网关上，打开「规则审阅」，点击「从爱快读取」。未连接爱快时，也可以先执行 `./lan-steward candidates` 生成私有快照，然后在同一工作目录中运行 `./lan-steward review`，点击「读取本地候选」。本地快照只接受生成后 24 小时内的文件。已设置爱快连接变量时优先从设备重新读取。公共订阅和发布不会调用访问日志接口，独立的爱快采集任务可以按需开启。

| 启动命令 | 设备与查询计数 | 域名审批 |
| --- | --- | --- |
| `demo` | 模拟 | 虚构域名，修改仅在内存中 |
| `review` | 模拟，不绑定 DNS 端口 | 审阅真实候选，保存到本机 |
| `serve` | 指定终端的 DNS 请求 | 保存并实时更新本机分类 |

1. 读取一页最近的访问记录，最多 500 条。仅提取应用名和主机字段。接受纯 HTTP(S) 来源和合法裸域名，可含端口。剔除路径、凭据、IP、保留域、公用后缀、归属冲突和仅出现一次的主机。只把完整应用名能关联到当前目录、且未被其他映射覆盖的具体应用提交审阅。
2. 核对完整域名、分类和样本数。单次观察不能排除共享域名误判。候选在 15 分钟后失效，重新读取或目录刷新会使旧候选失效。批准只将完整主机名关联到指定应用，不包含子域，且不会自动暂停任何设备。已有设备暂停该分类时须先恢复或等待到期。
3. 已批准的映射保存为本机私有文件 `.state/reviewed.json`，在当前实例上适用于全部受管终端。控制台「已批准」页可逐条撤销。存储失败、应用分类或已知编号冲突时保留原规则。各设备独立存储，Mac 上的审批不会自动部署至 Linux。手工配置 `hosts` 仅用于管理员自行维护的精确域名，不能和已批准的记录重复。

同一状态目录只允许一个 `review`、`serve` 或 `sync` 进程写入。演示与审阅默认使用相同管理端口，请先停止上一模式。

## 部署一台专用旁路机

适用于 Debian 12+、systemd、独立有线接口和固定 IPv4。不要在主路由、共享 Docker 宿主或其他承担转发任务的机器上运行。选择一个未占用且位于 DHCP 动态地址池之外的地址，提前配置到虚拟机的网卡。上游应能直接到达，并允许该虚拟机联网。不要让上游把该虚拟机再转发回自身。

1. 在旁路机安装依赖，使用发行包中对应架构的可执行文件，或在项目根目录运行 `make build` 后使用 `dist/lan-steward`。
2. 复制配置并修改文档网段的示例值。`interface` 是 LAN 网卡，`address` 是该网卡已有的 IPv4 和前缀，`upstream` 是同网段下一跳，`dns` 是解析服务器的 IPv4（端口 53），`clients` 只填已固定地址的受管终端。新网关、现有路由器、DNS 和上游都不要加入终端名单。希望沿用原代理的终端，可把下一跳和 DNS 均指向原代理网关。所有受管终端共用一个上游，源地址转换后上游看到的是旁路机，基于原终端 IP 的上游策略需单独验证。
3. 在安装目录运行以下命令。安装器只接受全新安装。先审阅 plan 输出，再执行安装。可选环境文件为 `/etc/lan-steward.env`，由 root 持有，权限 0600，每行一项 `NAME=value`，不得提交到仓库。

```sh
sudo apt-get install -y iproute2 nftables iputils-ping util-linux passwd diffutils mawk ca-certificates
cp config.example.json config.json
# Set the interface, reserved IPs and upstream before continuing.
./lan-steward plan
sudo ./deploy/install.sh ./lan-steward ./config.json
sudo systemctl status lan-steward-gateway.service lan-steward.service
```

4. 在管理电脑执行 `ssh -N -L 127.0.0.1:8787:127.0.0.1:8787 user@旁路机地址` 。管理端仅绑定回环地址，不带账号登录，限可信的单用户主机。不要公开端口。只在一台测试终端手动将 IPv4 网关和 DNS 指向旁路机，核验普通解析、暂停和恢复、国内外路径、未接入终端，再扩大名单。无需改主路由、DHCP 或全网 DNS。

网关使用独立的 nftables 表与策略路由表 53753、优先级 1，检查冲突后开启该接口的 IPv4 转发并临时关闭 ICMP 重定向。仅名单内源地址允许转发。经过旁路机的普通 TCP/UDP 53 查询转交本地 1053。缓存、既有连接、同网段直连、IPv6、加密 DNS、VPN 和纯 IP 流量不受该域名策略完整覆盖。终端自行更换网关可绕过旁路机，IP 名单不提供身份认证。

## 运行与撤回

- `serve` 以非特权账号提供 DNS 和本机管理页。无缓存时加载内置签名快照。Docker 按控制台设定执行更新；原生服务需在停用后手动运行 `sync`。验签通过并检查策略兼容后原子替换，失败保留上次版本。独立 root 服务只运行已生成的转发脚本。
- 安装目录为 `/opt/lan-steward`。签名快照 `.state/subscription.json` 和可选私有目录 `.state/catalog.json` 各只保留最近一次有效结果。采集只覆盖最近一份候选文件 `.state/candidates.json`，其中包含域名、应用名和次数，使用完毕后应主动删除。已批准的映射保留至撤销。日志由系统 journal 轮转，查看 `journalctl -u lan-steward.service -u lan-steward-gateway.service`。不落盘 DNS 查询明细。排查持续失败或大量重试，避免日志增长。
- 旁路机停机时，已指向它的终端可能断网。先把受管终端恢复到原网关和 DNS，再执行 `sudo systemctl disable --now lan-steward-gateway.service`。核对专用 nft 表、路由表和接口参数已恢复，其他机器的设置不会被自动回滚。
- 更新配置前先按上一步停用服务。在安装目录修改 config.json，运行 `sudo sh -c './lan-steward plan > gateway.new && sh -n gateway.new && install -o root -g lan-steward -m 0740 gateway.new gateway && rm gateway.new'`，再执行 `sudo systemctl enable --now lan-steward-gateway.service`。

## 开发与许可

运行 `make check` 可验证 DNS 双协议、设备隔离、API、目录解析、建议校验和网关脚本生成。请使用虚构地址与合成样本提交改动，避免上传令牌、访问记录、设备名单或厂商数据。

构建本地 Docker 镜像后，Linux 主机可执行 `sh tests/gateway.sh lan-steward:local`，在不连接外网的临时网络命名空间中验证真实数据包、短 TTL、重启后的固定截止时间、休息与恢复。需要 veth、VRF 和 nftables 支持。设置 `STEWARD_METER=ebpf` 可选择内核计量路径。隔离网络中订阅更新失败属预期，使用镜像内置的验签快照。请勿在宿主机直接执行实验内部脚本。

除 [eBPF 过滤程序](meter/count.bpf.c) 按 [GPL-2.0-only](meter/COPYING) 提供，以及另列许可的第三方数据外，项目源码使用 [MIT](LICENSE) 许可。项目独立开发，未获爱快官方背书。第三方商标、数据、协议库与依赖遵循各自的许可和使用条款。
