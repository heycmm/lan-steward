# 开发与验证

[返回首页](../README.md) · [独立部署](standalone.md) · [配额验收](quotas.md#如何验收)

## 代码位置

| 路径 | 职责 |
| --- | --- |
| [main.go](../main.go)、[api.go](../api.go)、[web](../web) | 启动、回环 API 和内嵌控制台 |
| [internal/gateway](../internal/gateway)、[internal/resolver](../internal/resolver) | 网络配置、转发规则、DNS 服务 |
| [meter](../meter)、[internal/meter](../internal/meter) | C、eBPF 采集器、nDPI 识别进程和监督逻辑 |
| [internal/quota](../internal/quota)、[internal/session](../internal/session)、[internal/usage](../internal/usage) | 配额状态、C 会话估算和流量增量 |
| [cmd/console](../cmd/console)、[frontend](../frontend) | 登录服务和 React 管理页 |
| [internal/feed](../internal/feed)、[internal/publisher](../internal/publisher) | 公共规则校验与维护者发布逻辑 |

## 本机检查

使用 Go 1.24 或更高版本、支持 C17 的编译器、Make 和 POSIX shell。保持 cgo 开启，否则会跳过 C 会话测试，网关也无法启用会话对照和执行模式。

```sh
CGO_ENABLED=1 make check
CGO_ENABLED=1 go test -race -count=1 ./...
make build
```

`make check` 运行 Go 测试、`go vet` 和部署及实验脚本语法检查。`make build` 输出当前平台的 `dist/lan-steward`。本地试用可运行 `go run . demo` 并打开 [127.0.0.1:8787](http://127.0.0.1:8787)。演示无须执行规则同步。

## 构建两个镜像

在仓库根目录运行。主镜像编译网关和 Linux 采集器。管理页镜像单独执行 Go 控制台测试、TypeScript 检查和 Vite 构建。两份 Dockerfile 各自限制构建上下文。

发布时从确定的提交分别执行 `git archive`。仓库的 `.gitattributes` 让 Git 在导出 `version.go` 和 `cmd/console/version.go` 时分别写入完整提交号。必须传入提交对象，直接导出树对象不会填充版本。无需把 `.git` 复制进镜像。若从工作区直接构建，只有在确认工作区与指定提交一致时才传入 `STEWARD_REVISION`。

```sh
revision=
if changes=$(git status --porcelain) && test -z "$changes"; then
  revision=$(git rev-parse --verify HEAD)
fi
docker build --build-arg STEWARD_REVISION="$revision" -t lan-steward:local .
docker build --build-arg STEWARD_REVISION="$revision" -f Dockerfile.console -t lan-steward-console:local .
```

只开发 React 时，使用 Node.js 24 和 npm 在 [frontend](../frontend) 下运行 `npm ci` 和 `npm run build`。登录、会话、来源校验和网关代理由管理服务实现，单独启动 Vite 无法验证完整路径。

## 核对运行版本

登录后打开「管理 → 运行版本」。网关和控制台分别显示各自程序所带的提交号前 12 位。点复制可取回完整提交号、计量状态和时间。逐项与本次发布回执核对，两个服务可以独立更新。未标记的本地构建显示「未标记」。按分钟生成的运行日志也会记录网关上报的短提交号。

管理页的 `GET /api/version` 需登录，返回 `gateway_revision`、`console_revision`、`gateway_status` 及可用的 `server_time`、`sample_age_seconds`。时间为网关查询时的 Unix 秒，距采样为该时刻与最后一次采样的秒差，零表示同秒。计量状态沿用 `/api/quotas` 的判定。旧网关返回 404 或 405 时显示「旧版网关」，连接失败时保留控制台版本。此接口不拉取远端主线，也不判断有无新版。

网关内嵌页和日志读取 `/api/state.gateway_revision`。原有的 `version` 和 `revision` 仍用于规则数据。控制台的 `/healthz` 只供控制台存活探测。

## 隔离测试

需要 Python 3.9+、Linux Docker 和支持 veth、VRF、nftables 的内核。先运行配置检查，再用上一步构建的镜像测试。以下入口不启动真实 macvlan 网关。

```sh
sh tests/standalone-config.sh
sh tests/standalone.sh lan-steward:local
sh tests/vpn.sh lan-steward:local
sh tests/lan-access.sh lan-steward:local
sh tests/inspection.sh lan-steward:local
sh tests/gateway.sh lan-steward:local
```

| 脚本 | 主要验证内容 |
| --- | --- |
| `standalone-config.sh` | 只渲染 Compose，检查环境与挂载隔离、观察开关、VPN 单地址和管理页端口，不需要镜像 |
| `standalone.sh` | 分开运行 compare 和 enforce。用 5 秒采样窗口验证同 IP 不同连接、内置与本地应用、实际扣时、限制和恢复，以及视频缓存静默/断连重连 |
| `vpn.sh` | 模拟解封装后的单个 VPN 地址，核对回包路径、源地址归属及只观察限制 |
| `lan-access.sh` | 同网段主动接入、名单隔离和回环防护 |
| `inspection.sh` | TLS 握手识别、同地址不同应用、视频缓存假离线/假断连与自动恢复 |
| `gateway.sh` | 真实数据包、短 TTL、手动拦截 IP 范围、重启后的固定截止时间、休息、缓存静默补计与恢复 |

流量实验使用无外部网卡的临时容器和合成数据。只运行表中的入口，切勿在宿主机直接执行 `*-lab.sh`。常规网关在实验中无法连接外部订阅源，会使用内置签名快照。支持 eBPF 和相应权限的宿主机还可运行 `STEWARD_METER=ebpf sh tests/gateway.sh lan-steward:local`，跨网段 VPN 用例仅支持 packet。

## 管理页浏览器验收

使用既有 Node 工具链构建，运行安装了 Python Playwright 与 Chromium 的环境中的合成测试；可用 `CHROMIUM_PATH` 指定已安装的 Chrome/Chromium。测试仅访问随机回环端口上的编译产物，拦截 API 并拒绝所有写入，不用真实设备、账号或网关。

```sh
cd frontend
npm ci --no-audit --no-fund
npm run build
python3 tests/compact-console.py
```

覆盖 320、360 和 1280 像素布局、应用搜索、触摸长按和鼠标右键、键盘菜单、配额精确链接、编辑/删除确认、冲突、观察模式与网站独立安装包入口。

## 许可与分发

项目代码采用 [MIT](../LICENSE) 许可。[eBPF 过滤程序](../meter/count.bpf.c) 使用 [GPL-2.0-only](../meter/COPYING)。动态链接的 nDPI 5.0 使用 LGPLv3，源码来源、摘要、构建步骤和镜像内许可证路径见 [Dockerfile](../Dockerfile)。签名规则中选用的 V2Fly 社区域名条目适用其[单独许可](../LICENSE-V2FLY)。

贡献代码请使用文档网段、合成域名与虚构设备。不要提交本地环境文件、真实网关配置、规则审批记录、令牌、签名种子、TLS 私钥、安装包、抓包数据或运行日志。
