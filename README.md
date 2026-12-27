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
| 安装或构建 Android 控制台 App | [LAN Steward Android 与应用内更新](android/companion/README.md) |
| 从源码构建与测试 | [开发与验证](docs/development.md) |

## 本地演示

在空目录执行以下命令。演示使用合成设备，设置只存于内存，不接管终端流量。首次构建需要联网。

```sh
git clone https://github.com/heycmm/lan-steward.git
cd lan-steward
STEWARD_MODE=demo docker compose -p lan-steward-demo up -d --build --wait
```

打开 [今日](http://127.0.0.1:8788/#overview)，点「添加限制」选择设备和应用。保存后点卡片上的应用数量核对范围。这个回环入口没有登录保护。若 Docker 在远程机器上运行，请使用 [SSH 转发](docs/standalone.md#访问控制台)。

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

## 算法参考与论文

爱快原生模式由 LAN Steward 计算时间和配额，爱快执行应用阻断与解除。[计时算法对照](docs/quotas.md#爱快计时算法对照)在同一份累计字节上试算，管理页可对比同期实际扣时。以下研究提供了方法和特征选择依据。项目没有逐包数据、播放进度或真实前台标签，论文中的精度不能直接用于本项目。

- **RouterWeave: A Unified Observation Layer for Cross-Platform Activity Analysis via Home Routers.** Chengeng Liu, Ronghua Li, Yan Long, Shinan Liu. arXiv:2611.26134, 2026. [论文](https://arxiv.org/abs/2611.26134) · [代码](https://github.com/naisslab/routerweave)
  - 参考附录 C.1 的多尺度活动窗口和延迟确认。对照算法合并同一应用 5、10、30 秒的证据。
- **[Periodic Transfers in Mobile Applications](https://web.eecs.umich.edu/~zmao/Papers/periodic_www2012.pdf)**，Feng Qian 等，WWW 2012，第 4.2 节。参考带时间容差的周期检测，识别疑似后台心跳。
- **[Classification of periodic arrivals in event time data for filtering computer network traffic](https://link.springer.com/article/10.1007/s11222-020-09943-9)**，Francesco Sanna Passino 和 Nicholas A. Heard，2020，第 3 节。借鉴固定相位轮询的定义，用同一时钟检查四次小额传输，允许采样抖动。
- **[User Session Identification Based on Strong Regularities in Inter-activity Time](https://arxiv.org/abs/1411.2878)**，Aaron Halfaker 等，第 3.1 节。对活动间隔取对数，用双高斯混合模型估计会话分界。
- **[A Novel Approach to Speed Up Hampel Filter for Outlier Detection](https://www.mdpi.com/1424-8220/25/11/3319)**，Mario Roos-Hoefgeest Toribio 等，Sensors 2025，第 2.1 节。参考标准 Hampel 滤波的中位数和绝对偏差尺度。项目只用已有间隔，单向检查过长的等待时间。
- **[Network Characteristics of Video Streaming Traffic](https://www-sop.inria.fr/members/Chadi.Barakat/CONEXT2011.pdf)**，Ashwin Rao 等，CoNEXT 2011，第 3 节。按下载和随后停传组成的完整周期估算平均消耗速率。
- **[eMIMIC](https://tarunmangla.github.io/files/emimic_tnsm19.pdf)**，Tarun Mangla 等，IEEE TNSM 2019，式 2。参考下载补充、播放消耗的缓存估计方法。
- **[Dashlet](https://www.usenix.org/conference/nsdi23/presentation/li-zhuqi)**，Zhuqi Li 等，NSDI 2023，第 3 节。借鉴划走时间的概率建模，项目以下载间隔近似可观测的持续时间。
- **[Identifying Application Phases in Mobile Encrypted Network Traffic](https://essay.utwente.nl/fileshare/file/79732/TychoTeesselink_MA_EEMCS.pdf)**，Tycho Teesselink，2019 年硕士论文，表 III。借鉴前后台分类与按时间验证的思路。对照算法的随机森林仅用合成样本训练。
- **Requet: Real-Time QoE Metric Detection for Encrypted YouTube Traffic.** Craig Gutterman et al. *ACM Transactions on Multimedia Computing, Communications, and Applications*, 16(2s), 2020. [DOI: 10.1145/3394498](https://doi.org/10.1145/3394498)
  - 本项目用单秒突发和 5 秒滑动窗口识别缓存加载。[MMSys 2019 论文](https://www.columbia.edu/~ebk2141/papers/requet-mmsys19.pdf)第 3.2 节记录了音视频分块传输的现象。离线回放使用[配套公开数据](https://github.com/acmmmsys/2019-RequetDataSet/tree/e5c93e050692fee407f77484106eb1229fe631b6)中的字节数作为输入，用播放器进度单独评分。
- **ViCrypt to the Rescue: Real-Time, Machine-Learning-Driven Video-QoE Monitoring for Encrypted Streaming Traffic.** Sarah Wassermann, Michael Seufert, Pedro Casas, Li Gang, Kuang Li. *IEEE Transactions on Network and Service Management*, 17(4), 2020. [DOI: 10.1109/TNSM.2020.3036497](https://doi.org/10.1109/TNSM.2020.3036497)
  - 参考其 1 秒粒度流特征和短窗口检测思路，用于本项目 1 秒采样与连续观看估算。
- **BUFFEST: Predicting Buffer Conditions and Real-time Requirements of HTTP(S) Adaptive Streaming Clients.** Vengatanathan Krishnamoorthi, Niklas Carlsson, Emir Halepovic, Eric Petajan. *ACM MMSys*, 2017. [DOI: 10.1145/3083187.3083193](https://doi.org/10.1145/3083187.3083193)
  - 参考其用缓冲区状态而非单次字节阈值推断缓存播放持续时间的框架。
- **Digital Phenotyping via Passive Network Traffic Monitoring: Prospective Observational Study in University Students.** Rameen Mahmood et al. *JMIR Formative Research*, 10:e84618, 2026. [DOI: 10.2196/84618](https://doi.org/10.2196/84618)
  - 说明被动网络流量难以可靠区分前台使用、后台进程和完全离线行为，是[文档开头](#lan-steward)所述数据边界依据之一。
- **DeLoad: Demand-Driven Short-Video Preloading with Scalable Watch-Time Estimation.** Tong Liu et al. *ACM Multimedia*, 2025. [DOI: 10.1145/3746027.3754849](https://doi.org/10.1145/3746027.3754849)
  - 研究已缓存时长与观看概率的关系。正式扣时仍使用配置的确认窗口，对照算法另行估计缓存可支持的时长。

## 数据和许可

运行配置、设备标识、会话、私有域名与签名材料应留在部署环境。提交问题时请使用虚构地址和脱敏样本。停止旁路机前先把终端的网关与 DNS 恢复原值。

项目源码采用 [MIT](LICENSE) 许可，[eBPF 过滤程序](meter/count.bpf.c) 使用 [GPL-2.0-only](meter/COPYING)。第三方规则许可见 [LICENSE-V2FLY](LICENSE-V2FLY)，依赖与分发说明见[开发文档](docs/development.md#许可与分发)。本项目独立开发，未获爱快官方背书。
