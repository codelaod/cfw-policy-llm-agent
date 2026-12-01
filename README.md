# 基于大模型智能体的云防火墙策略审计与推荐系统设计与实现

以云防火墙策略审计为业务主线，以受限大模型Agent完成工具选择、证据补查、解释与条件推荐；结果由人审阅并在云端手动整改。

**当前进度：需求v0.6／B2与整体设计v0.6已通过。** 2026-11-29在真实北京 ECS、关联安全组和云防火墙上完成互联网入向、有限出向采集、规则、MiniMax 多轮 Agent 和报告。独立采集也能直接选择已发现的 ECS。两方向均取得实际整改后的规则证据。正式业务入口已移除旧 E0 Mock。随后通过真实分页、扩展策略条件、临时 STS 及三轮完整回归，并对照 24 个旅程的 88 个分支补测。待补真实 NAT、标准 Linux 性能与正式评价。开发评价有 59／60 个终态，剩余一项 Agent 运行待补。12 月 1 日完成用户手册复验，真实模型浏览器复测三轮中一轮完整。详见[全量回归](docs/validation/evidence/conversation-implementation-local.md#全量回归与真实环境复验2026-11-29)及[分支证据](docs/validation/evidence/conversation-implementation-local.md#正式旅程分支核对2026-11-29)。历史限定离线结果见[E0](docs/validation/evidence/e0-local.md)／[E1](docs/validation/evidence/e1-local.md)／[E2](docs/validation/evidence/e2-local.md)／[E3](docs/validation/evidence/e3-local.md)／[E4](docs/validation/evidence/e4-adapters-local.md)。

**2026-10-30产品主链代码整改及独立整体Review修复已形成限定本机结果。** 已接正式无快照对话、资源目录／消歧、同一审计任务资料准备与晚封存、合格复用、结构化元数据／SG、共享执行政策及本地引导；业务草稿／表单分项确认、可信归属、完整有限集串行分批与固定模型评价执行器已有正式代码及限定回归；完整旅程和真实验收仍待完成。限定结果见[代码阶段证据](docs/validation/evidence/conversation-implementation-local.md)，剩余项见[实施计划§2.3](docs/development/implementation-plan.md)与[差异台账](docs/development/implementation-gap.md)。[PRD](docs/requirements/product.md)和[24旅程／88分支目录](docs/requirements/customer-journeys.json)仍是目标；历史原型／局部测试不扩大为完整验收。

2026-11-17拉取`7c91181`后继续核查并修复业务声明的跨服务混合、否定误读、端口范围截断和完整性误判。多服务按分号／换行分别绑定，歧义保留原草稿并澄清；真实HTTP回归验证新确认进入下一次实际规则、旧输入不改写及原请求回执重放。业务声明窗口Go696项、Web193项、vet及前后端构建通过，范围见同一[代码阶段证据](docs/validation/evidence/conversation-implementation-local.md#本地进度复核与业务声明修复2026-11-17)。主要M0功能已有正式实现，完整88分支、真实接入／整改／评价与标准性能仍待验收。

同日完成全部外部配置统一及旧入口清理：一份`.env.local`或同名环境变量，Go699项、launcher8项、实验离线回归、vet及后端构建通过；具体范围见[配置窗口](docs/validation/evidence/conversation-implementation-local.md#全部外部配置统一与清理2026-11-17)。

2026-11-18精简任务执行保护。应用／会话累计额度和增额命令已删除，四类任务共用总超时、排队时间和Agent轮数，实际请求与用量继续记录。Go全量、Web 192项、前后端构建及Swagger对账通过。详见[本机证据](docs/validation/evidence/conversation-implementation-local.md#任务执行保护精简2026-11-18)。

## 文档入口

从浏览器开始审计、审阅报告或复审，请看 **[用户手册](docs/usage/user-guide.md)**。

完整分类与阅读顺序见 **[项目文档导航](docs/README.md)**。

| 目的 | 入口 |
| --- | --- |
| 看业务定位和当前决定 | [项目定位](docs/project/overview.md)／[批准决策](docs/project/decisions.md) |
| 看已确认需求与产品流程 | [系统需求](docs/requirements/system.md)／[PRD](docs/requirements/product.md) |
| 看整体方案与详细契约 | [系统架构](docs/design/architecture.md)／[数据与API](docs/design/data-and-api.md) |
| 开始下一阶段研发 | [实施计划](docs/development/implementation-plan.md)／[开发交接](docs/development/handoff.md) |
| 看验证要求和已有证据 | [验证计划](docs/validation/verification-plan.md)／[评价计划](docs/validation/evaluation-plan.md) |
| 查来源与论文材料 | [一手资料](docs/references/README.md)／[开题文稿](docs/thesis-proposal/README.md) |

## 已批准的边界

- 阿里云优先：互联网入向、有限出向、NAT边界ACL；单账号、显式有限地域／资产。不扩多云、复杂路径矩阵或完整SNAT／DNAT转换审计。
- 云端只读；人工确认业务资料、手动应用策略，再重新采集／复审。不接云安全中心，不做自动下发、多Agent协作或微服务平台。
- 单Go服务支持3个不同会话同时推进，同会话1个活动任务；纯Go SQLite WAL＋普通连接池，不为小数据量自研写调度或强制读写分池。
- Go／Gin／Eino；Vue／TS／Vite／Router／Nuxt UI v4／Tailwind；带应用访问头的fetch SSE＋轮询兜底。上游模型暂为非流式Chat Completions兼容适配。
- 20～30独立人工案例不等于VM数量；真实验证优先同一台ECS／同一套防火墙串行复用，至少一次真实人工整改复审不能用离线替代。

设计通过不等于实际功能或真实接口已验收，也不自动产生付费请求、云写、采购或后续提交推送授权。协作规则见[AGENTS](AGENTS.md)。

## 现有可运行内容

- [正式后端](server/README.md)／[Web 工作区](web/README.md)：显式只读采集／身份检查、固定快照、会话／确认／计划、三任务槽位、有界Agent、持久事件／用量和报告复审。E0 调度与事件探针在测试中使用。
- [E1离线业务链](docs/validation/evidence/e1-local.md)：实际规则→保存发现／证据→审阅→公开JSON／Markdown→复审比较；三种边界和复审练习的[公开人工输入](testdata/public/README.md)。
- [实际API规范](docs/api/README.md)：固定Swag生成Swagger JSON／YAML，覆盖当前已注册业务接口，另附八类事件schema。
- [Go＋Eino独立实验](experiments/eino-offline/README.md)：模拟模式和人工loopback协议回归；真实模型配置与调用统一走正式业务服务。
- [离线交互原型](docs/prototypes/audit-workflow/README.md)：原生HTML／CSS／JS、人工数据、内存事件模拟，不是正式组件工程。

仓库根目录可运行的文档／原型检查：

```bash
python3 scripts/check_design_docs.py
python3 scripts/check_references.py
node docs/prototypes/audit-workflow/prototype-smoke.cjs
```

当前离线检查与构建：

```bash
bash scripts/e0.sh test
bash scripts/e0.sh build
bash scripts/e0.sh api
cd web
npm ci
npm test
npm run build
```

本机启动、business schema 6的显式初始化和应用口令见[后端说明](server/README.md)。旧版库保留原数据，schema 6使用新的私库路径。外部设置统一为显式`--env-file`或同名进程环境，配置项见[模板](.env.example)。

许可证：[Apache License 2.0](LICENSE)。
