# P044 验收分级 · 2026-12-28

| 阶段 | 实际状态 |
|---|---|
| 查重 | 公开及可见范围 PASS，见 sources.md |
| 代码 | 双 GET 原子采集、P1 净电量、认证隔离、固定端点、只读 SDK、外部/平台 ID 分离、安装候选清单已完成 |
| 离线 SDK/HTTP/MQTT 模拟 | PASS：电池 2 次 GET+Basic，单一身份、符号、SOC、mV/V 显式倍率、Wh/kWh、第二端点失败舍弃全量；P1 净负电量、相电压/电流、零值不确定标签、非 P1_OK 拒绝；实际 SDK HTTP discovery/form/health，mock 平台授权对账重连、凭据轮换、解绑，旧 generation 禁止发布；真实临时本地 Mosquitto wire 遥测/状态；SSRF 允许网段、跳转和写入拒绝 |
| Go test/race/vet | PASS，独立 Linux arm64/amd64 二进制交叉构建成功（未构建容器） |
| 平台验收 | NOT PERFORMED。须官方 v1.4.10 独立安装启用、真实租户发现/绑定/当前值/历史/在线/解绑、身份/ACL、隔离网络；任何未通过不能计正式发布 |
| 真机 | NOT PERFORMED。厂商不同固件两端点 schema、Basic 权限/相电压单位、P1 缺值及状态语义待逐型号真机核实 |
| 正式发布 | NOT PERFORMED。来源可公开；新 P044 第一方授权、生产镜像摘要、真实平台及审查未完成。无市场提交、镜像推送、API 控制 |

严禁为赶进度放宽授权、认证或网段；P1 零值明确为可能缺项，由消费系统区分。只读不宣传充放电控制。
