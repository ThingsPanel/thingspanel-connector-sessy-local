# P044/T151 任务与查重证据（2026-12-28 北京时间）

- TP-819-v2 P044 免费独立插件 source meter/sessy-smart-battery；T151 P1 设备模板依赖本仓。按只读版本实现，不复制 control、控制回执或收费能力。
- 实时 GitHub 255 个可见 ThingsPanel 仓，名称/描述 Sessy 匹配 0，开放相关 PR 0。资源中心增量批准目录 20 项、公开模板目录 16 项无品牌同名；不覆盖任何不可见存量。
- 现有 P001 可读单 JSON 端点，不能以一个真实设备身份合并双端点并在一端失败时拒绝整轮；其 sum_paths 只支持同号累加，P1 原方案需要四个计数做正负加权。这里复用 P001 已授权 Apache-2.0 生命周期及传输守卫，不实现通用映射器；两个型号使用同一独立插件，不为 T151 新建仓。
- Kit 模板 service-go / SDK v1.1.0，P001 采用相同基础代码。SDK 精确 go.sum 保留，官方 PR #1 明确涵盖该已发布源快照；许可证范围另附。
- 官方厂商 [Open API](https://www.sessy.nl/hoe-werkt-de-open-modus-van-sessy/) 允许本地读取/集成；[电池 OpenAPI 1.1.0](https://www.sessy.nl/wp-content/uploads/2026/01/api_docs_dongle.txt) SHA256 a64850eb0797307443b9398112b822d7a3c1346bc16a3709430661515d4bf52a；[P1 OpenAPI 1.1.4](https://www.sessy.nl/wp-content/uploads/2026/01/api_docs_p1.txt) SHA256 a0982e7257da3a69190172805f6c65ca9be5feadadc18ffa88d7258d8aa3ef25。只保存端点/字段等接口事实，不复刻厂商文档。
- [2026 安装手册](https://www.sessy.nl/wp-content/uploads/2025/10/Installatiehandleiding-Sessy-032026.pdf#page=61) 确认电池 V1 GET；[2025 安装手册](https://www.sessy.nl/wp-content/uploads/2025/01/Installatiehandleiding-Sessy-062025.pdf#page=43) 确认 P1 V2 JSON。官方 [固件记录](https://www.sessy.nl/firmware-updates/) 说明后续另有 power status V2、本版本只按 P044 固定 V1 schema，不宣称支持新代全部型号。官方电池相电压示例为 230.0 而旧 evcc 使用 mV÷1000；要求现场明确单位配置而不猜测。电池能量非计费用。
- 任务指定的固定 evcc [meter/sessy-smart-battery.yaml](https://github.com/evcc-io/evcc/blob/458a0261dd771587cf944ce4dc2971eade9f9942/templates/definition/meter/sessy-smart-battery.yaml) SHA256 61c271f681408dd49d2ac637c51394e84238928ec9310f6cc1882c39452a07bf；[meter/sessy-p1.yaml](https://github.com/evcc-io/evcc/blob/458a0261dd771587cf944ce4dc2971eade9f9942/templates/definition/meter/sessy-p1.yaml) SHA256 ee88648bac366177977783dcbdb26725f137ac8c2456fd1e87e829fd3a5050a1。根 LICENSE MIT，固定 tree 未见两文件单独许可证，模板不含 sponsor-only 标记。只读字段以供应商文档和上述事实独立实现；MIT notice 保留。不复制 evcc 可执行代码或写策略，无赞助能力。
- 合成样本为自制数值，仅用于本机离线回归；无连接厂商现场设备、客户网段、厂商云、生产服务。
