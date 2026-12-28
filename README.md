# Sessy local read-only connector · TP-819-v2 P044

免费基础功能，用 ThingsPanel Connector Kit service-go 与 SDK v1.1.0 接入 Sessy Smart Battery 和其 P1 电表。**不控制电池，不修改充放电策略，不写设备。** 本插件不存在生产控制 API 路由/请求实现。

### 为什么不能直接复用 P001

Smart Battery 的即时 SOC、功率、各相电压来自一个 GET；累计充/放电量来自另一个 GET。单端点的 P001 会产生两个逻辑设备，不能保证同一轮读回、原子失败和单一发现身份。P044 只新增固定型号的这一配对读取能力，复用 P001 生命周期、HTTP 安全传输和 MQTT 机制，不重做通用 HTTP 映射器。T151（Sessy P1）用同一服务插件的 p1 型号；有双向累计电量减法及设备状态门槛，不另开插件仓。两种型号不要混用地址和凭据。

## 配置和安装

候选安装清单 `device-connector.yaml`、`plugin-catalog-entry.example.json` 尚无正式镜像；必须在独立验证平台上以运营方批准的镜像 ID、架构和签名安装。管理运行身份、每设备 MQTT token 与厂商本地 HTTP 凭据分开，禁止复制进仓库/模板。以实际设备授权、专用隔离网络为前提；`SESSY_ALLOWED_CIDRS` 配置运营方允许的精确目标 CIDR（如设备 /32）；无托管 allowlist 拒绝启动。不得向租户开放可到达后台/管理服务的通用网络；SSID、用户密码均不得写入设备配置 JSON、URL 或日志。

1. 运营方确认目标 LAN 地址、具体型号，生成正式授权运行清单，服务标识 `sessy-local`、健康 `/health`、回调端口 9001。
2. 租户选择服务接入，把 [battery config](examples/battery-voucher.json) 或 [P1 config](examples/p1-voucher.json) 的 `sessy_config` JSON 填入表单，替换保留文档地址和物理资产 ID。电池必须单独填厂商本地 Basic 用户名/密码；P1 公开本地接口默认无认证，兼容授权 Basic（无真机确认）。仅隔离 LAN 的明文 HTTP，若目标支持 https 则用证书校验。
3. 物理 ID 由运营方指定稳定资产号/序列号，区分不同设备，避免误合并。不进行网络扫描、云发现、自动控制。配置保留物理 ID，外部发现号由型号和 ID 稳定计算，不随地址/密码轮换改变。发现结果 `protocol_config` 仅有 remote_id、device_number，后者精确等于发现号；v1.4.10 平台命名空间后的 svc-* 不覆盖它。
4. 电池请先在当地授权设备验证相电压单位：固定 evcc v1 资料使用 mV，厂商 OpenAPI 例子用 V、未明示一致的单位。必须显式选择 battery_phase_voltage_unit=mV 或 V；禁止猜倍率，映射异常相电压 >500 V 拒绝。P1 官方资料明确毫伏/毫安，不受此选项影响。
5. 发现并绑定设备到只读物模型（见下列映射），核实现值、历史、在线状态及解绑。没有真实平台或真机通过记录前禁止生产启用。

## 帧和字段

| 型号 | 读取（均 GET） | 只读遥测含义 |
|---|---|---|
| smart-battery | /api/v1/power/status | battery_power_w：正放电输出，负充电；soc_pct：state_of_charge ×100；voltage_l1_v / l2 / l3：按显式 mV÷1000 或 V 原值，属于 renewable/外接相关测量，不等同于电池逆变器电流 |
| smart-battery | /api/v1/energy/status | charged_energy_kwh＝sessy_energy.import_wh÷1000；discharged_energy_kwh＝export_wh÷1000。只供能耗观察，不用于计费 |
| p1 | /api/v2/p1/details | grid_power_w＝power_total（正购电，负输网）；import_energy_kwh＝两个 consumed tariff Wh 合计÷1000；export_energy_kwh＝两个 produced tariff 合计÷1000；net_energy_kwh＝前两者之差，可负；电压/电流 l1/l2/l3 原 mV/mA÷1000 |
| p1 | 同一返回 | P1 必须 status=ok 且 state=P1_OK；厂家说明部分表计不提供所有值、设备会回报 0，电流/电压每相附 `*_zero_or_unavailable` 布尔标签。0 保留其原始报告含义，不冒称已验证真实零测量；缺字段/null/非法数不生成快照 |

P001 共有安全策略保留：GET only；限制 JSON 1 MiB；HTTPS 正常证书校验、禁止跳转/环境代理，DNS 到所有实际目标 IP 检查；固定路径不接收任意 URL path、query、凭据。电池两次设备请求同行同一时间预算，两端都成功且字段完整时才上报，不把旧累计数据拼入新 SOC。请求失败、业务状态不成功、缺测、非法倍率、SOC 超出区间即报告离线，不发正常遥测；客户端缓存按完整配置+凭据隔离；默认 15s、可配置 5..86400s（电池预算含两请求）、timeout 1..30s。连续失败退避及 Retry-After；重新获取成功后恢复。SDK 运行身份拒绝会清空绑定；解绑后停止采集、旧 generation 结果不可发。现场网络隔离、broker ACL、权限和设备硬件仍需实测。

## 本地验证（只触及 loopback）

Go 1.22+；安装本机 mosquitto 时可跑 MQTT wire 测试（无 Docker，临时环回 broker）。
```sh
go test -race -v ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/sessy-local-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o /tmp/sessy-local-arm64 .
```
端口由 SDK `CONNECTOR_LISTEN_ADDR` 配置，托管身份通过 SDK FROMENV；实际目标运营方指定环境变量。未提交正式镜像。若仅在本机 mock mode，限制到环回。

[查重与协议依据](docs/sources.md) · [验收记录](docs/acceptance.md) · [许可范围](LICENSE_SCOPE.md)。公开源码仅表示开发交付，不是平台或真机验收、生产授权、资源中心批准。

### 许可证及验收记录
第一方 Apache-2.0 授权见 [LICENSE_SCOPE.md](LICENSE_SCOPE.md)。此前官方 v1.4.10 Linux 合成设备平台验收：[52160059782](https://github.com/ThingsPanel/thingspanel-connector-sessy-local/actions/runs/52160059782)，源提交 `b7e68d669cbf1fa8386cad48ba08d9532ab4887b`；本次授权后镜像和平台需独立复核。物理设备和资源中心批准未完成。

## 1.0.1 stock installer compatibility test-only candidate
Exact licensed baseline a29dabd4308817231d19d3222b3298f362ae14ea; no production Go source changes. Required operator-approved SESSY_ALLOWED_CIDRS without defaults; /0 rejected; image UID:GID 65534:65534. Only unique test-only candidate tag. No approved main/tag, marketplace submission or production signing changed.
