# LAN Steward

用一台 Linux 主机给选定设备做 IPv4 旁路网关。你可以按设备查看应用流量，限制每天的网络活跃时间，或在一次使用到点后强制休息。主路由继续分配地址，只需把要接入的终端指向旁路网关。

**第一次部署建议从[独立网关](docs/standalone.md)开始。** 它使用内置签名规则和本地连接识别，无需爱快账号或外部规则服务。示例默认只观察一台设备，确认实际流量经过网关后再启用限制。

> 这里测量的是经过网关、能归属到应用的网络流量。下载、后台活动、缓存播放和加密隧道都会使结果偏离屏幕使用时间。手机已缓存的内容可能在断网后继续播放。

## 选择入口

| 想做的事 | 从这里开始 |
| --- | --- |
| 先看看界面，不改网络 | [本地演示](#本地演示) |
| 在 Linux 或 NAS 上接入一台设备 | [独立部署、仅观察和撤回](docs/standalone.md) |
| 设置每天 3 小时、每次 30 分钟、休息 30 分钟 | [配额和计时方式](docs/quotas.md) |
| 用手机登录管理页，或接入一个 VPN 终端 | [管理页](docs/standalone.md#局域网管理页) · [VPN 终端](docs/standalone.md#一个-vpn-终端) |
| 使用在线订阅、爱快联动或部署包 | [常规 Docker 部署](docs/docker.md) · [规则来源与更新](docs/rules.md) |
| 只部署 DNS 与基础转发 | [专用 Linux 主机与 systemd](docs/systemd.md) |
| 从源码构建与测试 | [开发与验证](docs/development.md) |

## 本地演示

在空目录执行以下命令。演示使用合成设备，设置只存于内存，不接管终端流量。首次构建需要联网。

```sh
git clone https://github.com/heycmm/lan-steward.git
cd lan-steward
STEWARD_MODE=demo docker compose -p lan-steward-demo up -d --build --wait
```

打开 [使用配额](http://127.0.0.1:8788/#quotas)，选择一台设备和一个应用，再切换到另一台设备核对范围。这个回环入口没有登录保护。若 Docker 在远程机器上运行，请使用 [SSH 转发](docs/standalone.md#访问控制台)。

停止演示并释放端口。

```sh
docker compose -p lan-steward-demo down
```

直接运行 `docker compose up` 默认进入审阅模式，使用的是 [compose.yaml](compose.yaml)。真实旁路转发需要 [独立部署指南](docs/standalone.md) 中的网关配置。

## 工作方式

```text
受管终端
  ├─ 普通 DNS ──→ 域名规则 ──→ 拒绝查询或转发到上游 DNS
  └─ IPv4 连接 ─→ 连接识别与载荷计量 ─→ 配额判定 ─→ 转发或限制
```

- **独立网关**只对已识别连接计时、按连接限制转发。未识别连接会放行，普通 DNS 仍单独按域名判断。仅观察模式不执行应用限制。
- **常规网关**可订阅[签名规则库](https://github.com/heycmm/lan-steward-rules)，也可利用 DNS 应答关联设备与目标地址。爱快原生计时需要单独绑定已有规则。
- **管理页**由可选的 React 控制台提供，通过 Unix 套接字访问网关。关闭网页不会停止后台计时。

## 数据和许可

运行配置、设备标识、会话、私有域名与签名材料应留在部署环境。提交问题时请使用虚构地址和脱敏样本。停止旁路机前先把终端的网关与 DNS 恢复原值。

项目源码采用 [MIT](LICENSE) 许可，[eBPF 过滤程序](meter/count.bpf.c) 使用 [GPL-2.0-only](meter/COPYING)。第三方规则许可见 [LICENSE-V2FLY](LICENSE-V2FLY)，依赖与分发说明见[开发文档](docs/development.md#许可与分发)。本项目独立开发，未获爱快官方背书。
