# RK-Agent 接手速览

本文件帮助新会话和上下文压缩后的会话恢复项目状态。先读这里，再按任务查看 [README](README.md) 和 [技术决策记录](DECISIONS.md)。以用户最新要求、原项目设计与当前代码为准。此处基线核对于 2026-12-14。

## 项目与工作区

实际仓库是 `/Users/xz/projects/i/RK-Agent`，与 `IM-system` 是两个项目。有时会话从 IM-system 启动，操作前先核对路径和 `git status -sb`。保留已有改动和用户的测试问答 TXT。初始基线提交为 `9e77be2`，当前状态以 Git 工作区为准。

RK-Agent 是面向科研团队的任务 Agent。Eino Runtime 负责模型、工具和上下文编排。RAG 知识库、Web Search 和 MCP 是可调用能力。原设计还包含 Prompt、Tool Calling、Memory、Task Planning、Multi-Agent 和 Model Router，按任务需求推进。项目设计正文由用户随历史会话提供，README 转述了已确认的方向。

## 代码入口

| 入口 | 当前实现 |
| --- | --- |
| `main.go` | `--serve` 启动网页。`--ask` 走 Eino。`--ask-fast` 复用网页的一次检索和一次生成。`--index` 导入样例。`--retrieve` 单独观察检索。 |
| `internal/web/server.go`、`internal/web/web.html` | 浏览器聊天界面和 `POST /api/ask`。网页默认 Agent，显示工具和原文。服务用最近三轮已完成的对话补全追问，再调用 `agent.Ask` 重新检索。网页会保留补全后的问题用于后续追问。完整网页历史仍由 `internal/web/conversations.js` 存在浏览器；新会话的短期上下文由 `internal/web/memory.go` 存 MySQL。快速问答和 CLI 仍是单轮。 |
| `internal/agent/quick_answer.go` | 网页快速问答和 CLI `--ask-fast`。直接取一段 Qdrant 结果，再调一次模型。生成失败时可返回原文。 |
| `internal/agent/agent.go` | 网页 Agent 和 CLI `--ask`。`agent.Ask` 配置 Eino ADK 和 `search_papers`，读取工具和模型事件。提示词要求先查知识库。 |
| `internal/knowledge/retrieval.go` | Ollama Embedding、Qdrant 写入和查询。快速问答取一段。Agent 每次取前三段，最多两次检索，网页可展示多个来源。 |

## 验证与部署

- [测试题集](krusty-krab-test-cases.md) 有 22 题。第 15 题可做网页冒烟测试，预期是经典蟹堡员工餐七五折、实付 6 枚，检索来源《蟹堡王员工指南》第 7 页。第 10 题需《蟹堡王顾客点餐指南》第 2、3 页，适合验证多段检索。第 14 题用于验证资料不足和改写重查。第 22 题「周末晚上还能点单吗？」用于验证 Agent 能引用排名第二的营业时间资料。
- 当前知识库包含员工指南 8 段、顾客点餐指南 5 段和论文样例 2 段。两份指南独立编号。参考答案用于核对结果。
- 开发在 Mac，部署在 PVE 的 Ubuntu 24.04 虚拟机。服务地址以 Ubuntu 当前局域网 IP 和 Compose 状态为准。Mac 上的项目服务与临时转发曾按用户要求关闭。
- 基础 Compose 默认聊天模型为 `qwen3:4b`，Ubuntu 已验证能运行 `qwen3:14b`，ROCm 加速待实测。Mac 使用 `compose.mac.yaml` 将推理指向原生 Ollama，默认 `qwen3:4b-instruct`。两套环境都使用 `qwen3-embedding:0.6b`，更换聊天模型时可复用索引。启动、索引和环境变量见 [README](README.md)。
- Mac 套餐题的 Eino 路径由 57.20 秒降至 8.95 秒。网页接口为 2.96 秒，`--ask-fast` 为 2.80 秒。完整题集和并发还没复测。复测时区分 CLI 整体、HTTP 接口和模型生成时间，详见 [技术决策记录](DECISIONS.md#2026-12-14--mac-推理与问答提速)。

## 接续工作

网页 Agent 模式已接入。正文 PDF 上传和页码引用已实现，入口在 `internal/knowledge/documents.go` 和网页「文档」。同一文档的版本更新已实现。可按 [项目大纲](PROJECT_FRAMEWORK.md#pdf-入库和版本更新) 复测版本切换与失败处理。PDF 正文、表格、柱状图、OCR 和版本更新已完成联合验收。Agent 已接入公开资料工具 `search_web`，默认使用 Crossref，配密钥后可用 Brave。论文阅读入口在 `internal/papers/reading.go`，按 DOI 补查 PubMed 摘要和 PMC 开放正文。网页会标明实际读到的内容和全文入口。入口规划在 `internal/agent/task_plan.go`，选择单路、并行或依赖流程。明确的双来源任务由 `internal/agent/research_task.go` 并行启动内部、公开两个 Agent。网页通过 `POST /api/ask` 的 NDJSON 响应读取实时进度。显式先后依赖的两篇论文对照任务在 `internal/agent/literature_workflow.go`。双来源综合分析在 `internal/agent/research_synthesis.go`，用已取得的材料生成结论并校验两类引用编号。BibTeX 导出走 `internal/agent/citation_task.go`，MCP 工具在 `internal/citations/export.go`。综合暂停和请求阶段日志在 `internal/ops/operations.go` 和 `internal/agent/research_task.go`，操作见 README。检索排序优化、逐条引用校验、通用任务规划、跨设备记忆、多模型调度和多智能体协作也是后续能力，按用户确定的优先级推进。

双论文报告先选各栏原句再归纳，发布前复核四栏的原句相关性和归纳支持度。初稿的结构、数字检查和逐栏复核共用一次重新选句机会，修订版直接展示原句并仍需复核。改该流程时用 `python3 eval_research.py --case comparison --repeat 3` 测交付稳定性，再跑完整八题。

两条报告路径在发布前共用 `internal/agent/recommendation_review.go`。逐条验证建议与来源，最多一次按证据重写。聊天和 Markdown 读取 `recommendationItems`，旧报告仍读 `recommendation`。回归重点跑 `python3 eval_research.py --case mixed --case comparison` 并用 Go 测试确认人数、效果承诺和引用错配被拦截。

服务端记忆只保存有来源的问答文本。核验时用同一会话先问周末堂食，再重启 web 后裸发时间追问，确认取回同一文档范围的上下文。新会话、换范围和删除后的凭证必须隔离。完整聊天与报告仍由浏览器管理。

当前路线见 `PROJECT_FRAMEWORK.md` 的「当前里程碑与后续路线」。并行综合和顺序对照的检索由 `internal/agent/task_executor.go` 调度。公开文献筛选在 `internal/agent/screening.go`，使用同一执行器。任务恢复先覆盖筛选后的 BibTeX 交付，快照及导出缓存实现在 `internal/web/screening_checkpoint.go`。候选与逐篇判定的恢复在 `internal/web/screening_progress.go`，按同一会话、原请求和轮次绑定。双论文对照的证据快照在 `internal/web/research_evidence.go`，恢复键还绑定问题、公开查询及活动 PDF 版本。恢复后仍需完整复核报告。其他科研工作流的恢复待扩展，大小模型路由放到最后。

双路并行任务与双论文对照共用取证快照存储，各自的任务绑定独立。并行任务有摘要或正文要求时，仅把满足内容要求的分支作为可用来源保存。调试用 `research_internal_checkpoint` 和 `research_public_checkpoint`。

本地质量检查入口为 `bash scripts/check.sh`，GitHub PR 使用同一命令。涉及模型、知识库或断点恢复时，另按 [演示手册](DEMO.md) 验收对应场景。

网页健康检查在 `internal/web/health.go`。先看 `/healthz` 是否能访问，再读 `/readyz` 的 MySQL、Qdrant 和模型状态。Compose 使用后者标记健康。健康检查验证依赖就绪，真实调用仍走评测或演示。
