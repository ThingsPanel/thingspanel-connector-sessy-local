# P044 原有 Sessy 电池监测插件：停止功率控制候选（未发版）

## 依据和边界
TP-819-v2 P044 免费独立插件、原 meter/sessy-smart-battery；T151 P1 模板只是计量，保持只读。复核原任务清单所有 Sessy 行只有 P044 本体和 T151 P1。既有仓 ThingsPanel/thingspanel-connector-sessy-local，远程 main fe91aedcd0f2a9310d48cb9935e31e6eba84371e；仅开放 T151 只读历史回放 PR #1，与本增量无关。公开资源中心实际 GET /api/market/plugins 核对 1.0.1 approved，名称 Sessy 电池/P1 电表（只读）；未修改该版本、目录或 PR。

[厂商 Open 模式](https://www.sessy.nl/hoe-werkt-de-open-modus-van-sessy/) 明确邀请第三方系统接入；链接的[厂商 OpenAPI 1.1.0](https://www.sessy.nl/wp-content/uploads/2026/01/api_docs_dongle.txt) 实际下载 SHA256 a64850eb0797307443b9398112b822d7a3c1346bc16a3709430661515d4bf52a。厂商允许仅在 POWER_STRATEGY_API 下用 POST /api/v1/power/setpoint 写整数 setpoint；GET /api/v1/power/active_strategy 独立确认模式，GET /api/v1/power/status 独立报告当前功率、当前策略设定值、覆盖标志与系统状态；命令成功对象 status=ok。厂商 12/25 [安装手册](https://www.sessy.nl/wp-content/uploads/2025/12/Installatiehandleiding-Sessy-122025.pdf#page=55) 表明备用转运行可能需要一分钟，电网/BMS 安全机制有独立控制优先权；[固件记录](https://www.sessy.nl/firmware-updates/) 1.12.0 新代内部功率控制重写，不据通用描述扩展型号。仅原 Sessy Smart Battery、运营者确认已获授权且本机 /api 显示兼容 1.1.0 规范。本候选没有远程探测真机型号/序列号或固件版本；物主必须核对本机型号和 API 版本。API 文档对网络丢失说明回零，但无明确控制会话租期/客户端失联 TTL，不实现非零功率设定、恢复、充放电启停策略或自动续期。禁止切换模式、覆盖现有控制者、影响 P1、配置/计量值/安全互锁、固件升级或第三方能量交易。

## 候选操作与授权
由物主按厂商正常本地界面选择 Open/API 模式，绑定唯一实际电池，核对本机 API 1.1.0 与实际物理资产、端点。仅用于确认可暂停充放电的非关键家庭储能；不得用于承诺的紧急断电、备用、保护或紧急停止功能。运营者指定精确本地授权 IP CIDR，绑定时每资产默认关闭 control_enabled；仅在物主明确授权且手动启用时，protocol_config 设为原 remote_id、device_number，加 control_enabled=true，control_api_version=1.1.0（不能从服务凭据启用）。控制仅限明确 IP；HTTPS正常证书校验，明文Basic仅在隔离可信 LAN。现有监测可用普通合法 DNS 配置；控制不允许 DNS 主机名。实际平台设备号（不是外部发现号）来自经过认证的托管 SDK 绑定列表；活跃且启用，凭据、租户、资产、发现号精确相配；多绑定同一 IP 则拒绝控制。先读设备模式/覆盖和实际状态，即使是零也不能绕过电池安全。P1 永远无此命令授权。

原生 ThingsPanel 命令模型单一方法 stop_power，参数 confirm:Boolean，必须 true（显式请求零 setpoint）。只订阅该设备实际授权 topic（plugin/sessy-local/devices/command/<平台设备号>/+），不接受 retained、重复、错误参数、跨设备、额外字段或任意 POST。正确定义 ACK 前，仅写一次 literal zero，无自动重发。每次请求前都重新验证绑定；执行前短时间独占同一端点并重新核实权限。启动/重连/轮询/配置变更无自动写；撤销清除控制上下文和连接。命令超时/权限失效/状态不支持/读回不一致则不能成功。独立 GET 要求模式仍 Open、无外部覆盖、状态仅 RUNNING_SAFE/STANDBY、实际 setpoint=0 且实测 power=0（非响应中的回显）；2 秒以内有限 GET 复核、总预算 12 秒，不再 POST 写。若实际设备因功率衰减、频率保护或其他原因不能严格回读零，报告未确认，不执行补偿或恢复控制；系统可按自身安全需求自行动作。不是机器物理执行的持久保证，也不能用来替代现场安全保护。后续遥测由普通 GET 采样，不由请求值生成。

## 实际证据
仅本机 loopback HTTP 和实际独立本地 Mosquitto ACL（不是真机平台）。Go race、vet、Linux AMD64 + ARM64 编译通过；端到端合成验证实测非零到零且一次写、ACK、独立轮询、拒绝非零/伪造命令、未授权/租户/设备号/失活、错误 API、重复/跨绑定、retained、授权撤销、重新授权、重连、解绑；错误 HTTP/业务状态/重定向/缺失字段/认证失败/非 Open/覆盖/不安全状态/设定值零但实际功率非零均不成功。仅在隔离合成环境。1.4.10 原生平台 CI 初次本地候选模拟验收通过（52299093157，1ac21ae62cd9ccda6e0026c1432cc29a4dcfb6ee）；真机、正式签名和资源中心新版本均未执行，最终镜像的正式契约须再独立验收；不得宣传已发布或完全充放电控制。现有 1.0.1 不受影响。


### 补充审查：设备身份、重复包与平台测试
精确 OEM 1.1.0 公开 OpenAPI 只列 power/status、active_strategy、setpoint、energy/status、dynamic/schedule；没有序列号、硬件型号及固件/API 版本的 GET 端点。厂商新 1.12.0 固件说明新增 network/status，但没有证明它属于原 1.1.0 contract 或提供所需完整身份字段。不得猜测额外 GET 路径或由第三方逆向实现替代；绑定的资产号及 API 版本依赖物主现场核对，平台授权及独立实测状态不能替代设备序列号证明。生产若无法核实该本地规格，保持控制关闭。
MQTT retained、DUP（即使本进程尚未见过消息 ID）和非 QoS1 一律拒绝；失败后不自动补发，须物主重新下发新指令。端点独占锁使用规范化 IP（IPv4 与 IPv4-mapped IPv6 等视为同一目标，端口不能绕过），当前绑定及刷新 SDK 列表内同 IP 多设备均拒绝。
平台隔离 CI 候选测试脚本新增两个不同 /32 的合成目标、原监测和故障恢复后实际原生 stop_power、命令完成状态和独立观察、实际 current/history、默认关闭拒绝、P1 即便误配置控制也拒绝、跨租户拒绝、授权撤销拒绝；不以 stock 禁用容器日志作为就绪依据。初次技术候选在模拟设备上通过，最终镜像须再按正式 10s 和显式 CIDR 运行验收。


## 版本包装候选
初次 CI 52299093157 的实际回执 SHA256 4aaac01810552865bd659b32f739dbf669fa103905b24a25a431a9dff0c12395，真实平台安装/bind/双型号监测与独立测量停止回读通过。正式旧 v1.0.1 v104/v106 契约：固定 SERVICE_SYNC_INTERVAL=10s；SESSY_ALLOWED_CIDRS 由管理员必填、无默认、拒绝 /0。候选 v1.0.2 清单继承这一契约，不含真实设备凭据。最终镜像 build/pull 以唯一候选 tag、实际双架索引与 child/config digest 校验；随后以 exact AMD64 registry image 验证实际 stock v1.4.10 API 的必填/非法/合法 CIDR、真实命令与独立读回、拒绝用例。未取得该新回执前，不称最终正式验收或公开发布。
