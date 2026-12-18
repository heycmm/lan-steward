# 专用 Linux 主机与 systemd

[返回首页](../README.md) · [带流量计量的 Docker 网关](standalone.md)

适用于 Debian 12 或更高版本的专用小主机或虚拟机，提供 DNS 和基础 IPv4 转发。需要 systemd、有线 LAN 接口和已配置的固定 IPv4。若需按连接计量、单次时限和自动休息，请使用 Docker 网关。

## 首次安装

请勿在主路由、共享 Docker 宿主机或其他承担转发任务的机器上执行。事先记录终端原来的网关和 DNS，确认旁路机地址未被占用，位于 DHCP 动态地址池外，上游可以通过同一网卡直接到达。上游不能把旁路机的流量再送回旁路机。

1. 在与目标机器架构匹配的 Linux 环境准备二进制。在源码根目录按[构建说明](development.md#本机检查)执行 `make build`，产物是 `./dist/lan-steward`。如使用已有发行包，改用其中的 `./lan-steward`。
2. 在旁路机准备运行依赖和配置。安装包或源码目录应包含 `deploy/` 及服务文件。

```sh
sudo apt-get install -y iproute2 nftables iputils-ping util-linux passwd diffutils mawk ca-certificates
cp -n config.example.json config.json
chmod 600 config.json
```

3. 参照[配置示例](../config.example.json)编辑本机的 `config.json`。`interface` 填 LAN 网卡，`address` 填已配置的 IPv4 和前缀，`upstream` 填同网段下一跳，`dns` 填解析服务器的 IPv4 地址。`clients` 只列固定地址终端，排除网关、解析服务器和上游。源地址转换后上游看到的是旁路机地址，需要单独验证原有分流策略。
4. 在同一目录审查生成的转发脚本。下例使用源码构建的路径。

```sh
binary=./dist/lan-steward
"$binary" plan
```

5. 确认计划后再安装。安装器只接受全新安装。可选环境文件 `/etc/lan-steward.env` 须由 root 持有，权限 0600。

```sh
sudo ./deploy/install.sh "$binary" ./config.json
sudo systemctl status lan-steward-gateway.service lan-steward.service
```

## 验收与运行

管理端只监听回环地址，无账号认证。可在可信管理电脑上运行以下命令，再打开 [本机管理页](http://127.0.0.1:8787)。

```sh
ssh -N -L 127.0.0.1:8787:127.0.0.1:8787 user@gateway-host
```

只在一台受管终端上把 IPv4 网关和 DNS 改为旁路机地址。检查普通 DNS 解析、应用暂停与恢复、互联网访问，以及其他未接入设备。访问信息通过该终端的实际网络路径验证。若旁路机停机，依赖它的终端可能断网。

网关使用专用 nftables 表、路由表 53753 和优先级 1。检查冲突后开启该接口的 IPv4 转发并临时关闭 ICMP 重定向。经过旁路机的普通 TCP/UDP 53 查询转给本地 1053。缓存、既有连接、IPv6、加密 DNS 和隧道都会限制识别能力。

安装目录为 `/opt/lan-steward`。DNS 及本机管理页以低权限账号运行。网关服务以 root 执行已生成的转发脚本。查看日志可使用以下命令。

```sh
sudo journalctl -u lan-steward.service -u lan-steward-gateway.service -n 80 --no-pager
```

## 撤回和变更

先恢复受管终端原网关和 DNS。确认终端联网正常后执行以下命令，再检查专用 nftables 表、路由表和网卡参数是否已恢复。

```sh
sudo systemctl disable --now lan-steward-gateway.service
```

若要修改配置，停用后先备份安装目录中的配置及状态。在 `/opt/lan-steward` 修改 `config.json`，重新审阅计划后更新脚本。保持原来的所有者和访问权限。

```sh
cd /opt/lan-steward
sudo ./lan-steward plan
sudo sh -ec 'umask 077
./lan-steward plan > gateway.new
sh -n gateway.new
install -o root -g lan-steward -m 0740 gateway.new gateway
rm gateway.new'
sudo systemctl enable --now lan-steward-gateway.service
```

重新验收后再让终端接入。服务停用和启动不会自动修改其他终端的设置。
