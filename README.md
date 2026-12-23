# Research Knowledge Agent

RK-Agent 面向科研团队，提供知识获取、信息检索、任务分析和任务执行能力。系统以大语言模型为基础，由 Agent Runtime 统一编排模型、工具、知识库和上下文，完成科研任务。RAG 知识库、Web Search 和 MCP Tools 都是 Runtime 可调用的外部能力。

## 总体架构

```text
用户 → 前端 → Go 后端 → Eino Agent Runtime
                        ├─ Prompt、Memory、Task Planning
                        ├─ LLM / Model Router
                        └─ Tool Calling → RAG 知识库 / Web Search / MCP
```

设计采用 Go 后端、Eino Agent 框架和 TypeScript 前端，业务存储规划使用 MySQL，向量库随 RAG 需求验证。Agent Runtime 与模型运行环境通过接口解耦，便于替换模型和部署位置。原设计考虑 8B 或 14B 开源模型，部署路径为 Mac 开发、Docker 容器化、Linux 运行。

## 当前实现

| 入口 | 当前行为 | 代码 |
| --- | --- | --- |
| 网页问答 | 默认「Agent（可追问）」，使用 Eino 流程并展示工具和检索原文。「快速问答（单轮）」固定检索一次后生成。 | [web.go](internal/web/server.go)、[knowledge.go](internal/agent/quick_answer.go)、[agent.go](internal/agent/agent.go)、[web.html](internal/web/web.html) |
| 命令行 Agent | `--ask` 通过 Eino ADK 让模型调用 `search_papers`，验证工具调用。 | [main.go](main.go)、[agent.go](internal/agent/agent.go) |
| 知识库 | `--index` 将[员工指南](internal/knowledge/krusty-krab-staff-guide.md)、[顾客点餐指南](internal/knowledge/krusty-krab-customer-guide.md)和两段论文样例写入 Qdrant，共 15 段。`--retrieve` 查看相似度最高的原文。 | [retrieval.go](internal/knowledge/retrieval.go)、[测试题集](krusty-krab-test-cases.md) |

快速问答和 `--retrieve` 取一段。网页 Agent 和 CLI `--ask` 每次查询取前三段，依据不足时可改写查询再查一次。Agent 显示模型从候选中引用的出处。

## 原设计的后续方向

- **Agent 任务拆分优化**。提高复杂任务的理解、分解和执行质量。
- **多智能体并行调度**。按任务特点协作，对相互独立的子任务并行执行。
- **模型自动择优**。根据任务类型、复杂度和执行需求选择模型，平衡效果、速度和成本。
- **AI 自动化工作流**。将论文检索、信息整理、知识更新和内容生成接入实际科研流程。
- **Agent 能力二次开发**。随需求扩展 Tool、Memory、RAG、MCP 等能力。

各能力按需求逐步实现。具体内部方案和开发顺序随实际使用与验证结果确定。评估关注检索质量、任务完成率、响应时间与资源消耗，同时核查文档切片和网页正文提取的信息遗漏、数据来源可信度、模型幻觉及工具调用和任务编排错误。原设计也将 AI Coding 用于需求分析、开发、重构、排错、单元测试和代码审查。

## 开发环境与部署硬件

### Mac 开发环境

项目在 macOS（ARM64）上开发，生产式联调在 PVE 的 Ubuntu 虚拟机上进行。Go 程序在 `golang:1.26.11-alpine` 容器内执行，模块声明的 Go 版本是 `1.26.0`。

项目使用 Eino `v0.9.23`、Ollama 默认聊天模型 `qwen3:4b`、向量模型 `qwen3-embedding:0.6b` 和 Qdrant `v1.17.1`。Mac 上的默认 Compose 配置使用 Ollama CPU 镜像。

### Linux 推理与部署服务器

以下是项目设计文档记录的现有服务器硬件，用于后续本地模型推理和部署。

| 硬件 | 配置 |
| --- | --- |
| GPU | AMD Radeon RX 9070 XT，16 GB 显存 |
| CPU | Intel Xeon E5-2696 v4 × 2 |
| 内存 | 64 GB DDR4-2133 RECC |
| 系统盘 | 1 TB SSD |
| 数据盘 | 2 TB HDD |

Ubuntu 虚拟机已验证 `qwen3:14b` 能运行。显卡直通与 ROCm 加速尚无实测结果。仓库已有 [ROCm Compose 覆盖配置](compose.rocm.yaml)，供 GPU 联调使用。

## 运行当前版本

首次部署，在安装好 Docker Compose 的机器上进入项目目录并执行：

```sh
docker compose up -d --wait ollama qdrant
docker compose exec ollama ollama pull qwen3:4b
docker compose exec ollama ollama pull qwen3-embedding:0.6b
docker compose run --rm -T agent --index
docker compose up -d web
```

默认网页地址为 [http://localhost:8090/](http://localhost:8090/)。索引命令成功时会输出 `已索引 15 段摘录`。已有模型和索引时，直接启动网页即可。切换聊天模型不需要重新构建向量索引。从旧版《蟹堡王规范守则》升级时，重新运行一次 `--index`，更新已有片段和来源。

在网页输入框上方可选「快速问答」或「Agent」。用「Agent」发送「员工用餐时买一个经典蟹堡能打几折？」后，应看到 `search_papers`、七五折和《蟹堡王员工指南》第 7 页来源。网页使用同一个 `POST /api/ask` 接口，`mode` 可选 `fast` 或 `agent`。旧请求省略 `mode` 时仍走快速问答。新网页会话使用服务端记忆；旧会话和直接 API 调用仍可附带最近三轮的 `history`。服务先结合历史补全追问，再用完整问题重新检索。如果补全成功，接口在 `resolvedQuestion` 中返回完整问题，供下一轮延续上下文。例如先问「周末晚上还能点单吗？」，再问「那 21:50 呢？」。刷新页面会恢复当前浏览器中所选会话和最近三轮可用上下文。

单独观察检索阶段可执行：

```sh
docker compose run --rm -T agent --retrieve '顾客买 15 个单点经典蟹堡，有一张有效的 5 枚优惠券。哪种优惠更省钱？'
```

`RK_THINK` 默认为 `false`。需要对比开启思考的表现时，在命令前设置 `RK_THINK=true`。

### 公开资料搜索

选择网页的 Agent 模式，或运行 CLI 的 `--ask`。没有搜索密钥时，`search_web` 通过 Crossref 查询公开论文的题名、DOI 和可用摘要。把 Brave Search API 密钥设置为 `RK_WEB_SEARCH_API_KEY` 后，可用 Brave 搜索公开网页。论文摘要和正文请求继续走 Crossref。快速问答继续查询内部资料。

查摘要或正文时，Agent 用 DOI 匹配 PMC 记录并补查 PubMed 摘要。用户要求正文时，Agent 尝试从 PMC BioC 读取结果、讨论或结论段落。网页来源卡显示摘要来源、实际取得的正文摘录和公开全文入口。只有题录、摘要或链接时，页面会说明取得了哪些资料。

在网页 Agent 模式中可问「查公开论文 DOI 10.1007/s10068-025-01956-2 的摘要，这项研究使用了哪些数据？」应看到 PubMed 摘要和 PMC 入口。再单独问同一 DOI 的正文，接口没有正文时应说明只取得摘要。用「查公开论文 DOI 10.1371/journal.pone.0000217 的正文摘录」验证 PMC 正文摘录。

测试时可问「从公开论文索引查 Deep Residual Learning for Image Recognition，给出题名和 DOI」。页面应显示 `search_web` 和可打开的 DOI 链接。再在同一句请求中增加一道内部员工餐问题，核对两个工具与两类来源。搜索工具向公开服务提交查询关键词。

### 网页会话历史

页面顶部的「新对话」会开启独立上下文，已有对话仍可从「历史」切回。刷新后会恢复当前会话中的问题、回答、来源和 BibTeX 下载。也可以在「历史」里删除单条对话。

完整聊天记录、来源和下载结果保存在当前站点的浏览器存储中。新对话还会创建独立的 MySQL 会话记忆。Agent 从同一会话、同一文档范围读取最近三条有来源的问答来补全追问，再重新检索。后台最多保留每个会话最近 64 条有效问答，每条问题和回答各保留 2000 字。网页服务重启后仍可接续。

服务端随机会话凭证保存在创建对话的浏览器里。其他设备或浏览器不会自动同步。已有浏览器对话沿用原先交互方式。数据库暂不可用时使用网页附带的本地历史。通过网页「历史」删除会话会同时清除其服务端记忆；清除浏览器站点数据前，可先在网页删除需清除的会话。

### BibTeX 引文导出

在网页选择 Agent 模式，输入「导出 DOI 10.1007/s10068-025-01956-2 的 BibTeX」，完成后点「下载 BibTeX」。有三种用法。

- **已知 DOI。** 可以一次输入最多八个不同的 DOI。重复 DOI 自动去重，成功的论文合并到一份 `.bib`。
- **只有论文题名。** 输入「导出《完整论文题名》的 BibTeX」。唯一精确匹配可直接导出。只找到近似结果或有多篇同名论文时，可以展开公开来源，核对并勾选后导出。
- **已经查到公开论文。** 展开来源卡片，单篇直接点「导出 BibTeX」，多篇勾选后点「导出所选 BibTeX」。

服务按 DOI 再核对 Crossref 的题名、作者、年份、期刊和卷期页码。查不到或暂时查不了的 DOI 会单独列出。没有任何一条核对成功时，网页不提供下载。

可用 `go run . --serve-citations-mcp` 通过 stdio 给独立 MCP 客户端提供 `export_bibtex` 和 `export_bibtex_batch`。工具接收已核对的元数据并返回 BibTeX 文本。项目使用 Go 1.26，Compose 已使用 Go 1.26.11。

### 科研任务与执行进度

在网页选择 Agent 模式，输入「查知识库里经典蟹堡的员工价；再查公开论文 DOI 10.1007/s10068-025-01956-2 的摘要，它用了哪些数据？」。回答前会出现「查公开资料」和「查知识库」两步。在各步结束后可以看到是否取得来源。最终答案应保留员工价 6 枚海螺币、公开论文摘要和两类来源。把 DOI 换成一个不存在的值，可复查公开步骤缺少来源时仍有内部答案。

目前支持能明确拆成内部与公开两部分的任务。提示词中可以用分号分开两部分。两路各创建独立的 Eino Agent 实例并行执行。内部 Agent 只查知识库，公开 Agent 只收到公开子问题。需要综合时，等待两路结束后再校验和汇总。任一分支失败仍保留另一路已有的依据。进度随当次 HTTP 请求实时返回。如果刷新时请求尚未结束，恢复后的对话可手动重试。

需要一份综合建议时，可以问「查内部临港店手册的周末客流图，找出柜台和取餐柜各自的订单高峰时段与订单量；再查公开论文 DOI 10.1007/s10068-025-01956-2 的摘要，提取研究使用的数据；请综合两类证据给出周末排班建议。」网页会出现「综合两类证据」。预期能在综合分析中核对柜台 17–20 时 108 笔、取餐柜 20–22 时 74 笔，以及论文提出的需求预测思路。测试需要知识库中已上传临港店运营手册。公开论文只找到题录时，综合步骤会跳过，仍可查看两路取得的资料。

双路任务使用服务端会话记忆时会分别保存可用的内部和公开依据。某一支失败，可点「继续双路任务」重查该分支；断线时重试原消息即可。需要摘要或正文的任务只保存满足当次内容要求的依据。继续执行会重新生成和复核综合结论。输入或活动 PDF 版本变化时重新取证。

### 网页任务计划

Agent 会在答复上方显示选择的执行计划。简单问题走单路，明确同时需要两类来源的独立任务走并行，排班等明确需要结合内部证据和两篇论文的任务可自动按依赖执行。例如「根据临港店周末客流，参考两篇餐厅需求预测论文，给我一份排班建议」。也可在请求中提供两篇论文的 DOI，以便复现。

第一版按可识别的目标和来源措辞选择现有流程。自然语言里的餐厅需求预测能转换为公开检索主题；其他主题可明确写「公开主题：」或提供 DOI。计划缺少公开主题时会要求补充。使用「只用内部资料」、禁止联网或指定某份 PDF 时，只走内部问答。追问改写不能扩大来源范围。

### 通过表单发起论文对照

点击输入框上方的「论文对照」，选择内部资料范围、填写内部问题，再填写公开主题或一至两个 DOI。任务目标可选，例如「比较预测方法，并给出周末排班建议」。表单会启动已有的依赖任务，先核对内部证据，再查公开资料，最后生成对照报告。

选定的 PDF 只限制内部检索。联网时只提交公开主题或 DOI。公开栏二选一，恢复浏览器历史后可以查看原问题并下载报告；重试沿用此前的表单输入。

### 复用论文对照模板

填写论文对照表单后，为这组配置命名，点「保存为新模板」。下次从「载入模板」选择，核对后再点「开始对照」。修改字段后可更新原模板，也可另存为新模板。模板保存在当前浏览器，保存和载入均不会启动检索。

模板中的 PDF 范围指向同一文档，执行时仍取最新可用版本。若原文档已归档，需要恢复文档或手动选择其他范围。删除模板不会影响已有问答和报告。

### 先核对内部证据，再对照两篇公开论文

在 Agent 模式保留「全部知识库」范围，用分号分开步骤。例如「先查内部临港店手册的周末客流图，找出柜台和取餐柜各自的订单高峰时段与订单量；再查两篇公开论文 DOI 10.1007/s10068-025-01956-2 和 10.1371/journal.pone.0325449；对比两篇研究的数据和方法并给出周末排班建议。」

第二步也可以填写「再查两篇公开论文（公开主题：restaurant demand forecasting）」。只有第一步取得可用的内部证据才查公开论文，公开查询只使用第二步声明的 DOI 或公开主题。两篇论文都取得可用内容才执行对照。下载的报告会在每篇论文的数据和方法下分别列出相应摘要或正文原句，便于手工核对。生成时先选每栏的原句，再提炼其中直接描述数据或方法的内容。发布前逐栏独立复核，既检查归纳能否由原句支持，也检查原句是否足以说明该栏。初稿未通过报告校验或原句复核时，共用一次重新选择原句并复核的机会，修订版直接展示数据和方法的原文。仍无法通过或复核无法完成时，保留内部答案和公开来源，暂缓交付报告。只有一篇时保留内部答案与已有公开来源，内部资料不足时直接跳过公开查询。对照通过后可下载含两篇论文数据与方法的 Markdown 报告。

使用服务端会话记忆时，双论文对照会分步保存内部依据及取得的两篇可用公开论文。请求断开时重试原消息；若文献对照未交付报告且已保存依据，可点「继续论文对照」。服务复用同一会话和同一轮次的成功步骤。任务输入或活动 PDF 版本变化时重新取证。继续执行会重新生成报告并通过原句和行动建议复核。只有一篇论文或缺少内部依据时，该步骤会在重试中重新检索。

### 筛选公开论文

在 Agent 模式使用「筛选公开论文；主题：restaurant demand forecasting；纳入条件：使用历史销量预测餐厅需求」。最多核对三篇。如需复测固定论文，可用「候选 DOI：」列出一至三个 DOI。主题或 DOI 发给公开检索服务，纳入条件由本地模型在摘要筛选阶段使用。

网页文献表标出纳入、排除及待核实。纳入和排除均附有该论文的摘要原句。题录存在但缺摘要、证据不足或复核失败时保留待核实。BibTeX 由已经核对 DOI 的纳入项生成。模型判定适合初筛，阅读全文后可由研究人员复核。

新会话的文献筛选在导出前把文献表和已核对的引文元数据保存到 MySQL。初次导出失败时，点击「仅重试导出 BibTeX」即可从该轮结果继续。重试只执行本地 MCP 导出。成功文件可随聊天刷新恢复，重复请求复用已生成的文件。删除会话时随 MySQL 记忆一起清除快照。候选检索成功后也会保存候选列表和逐篇判定。摘要复核失败时点击「继续筛选」，请求中断时用原消息的「重试」。同一轮会跳过已保存的检索和判定，全部审核完成后再导出。检索尚未完成时需要重新检索；只取得题录的候选仍按待核实处理。旧的浏览器会话和 CLI 可照常使用。

使用请求编号查看筛选任务日志。检索、摘要复核和首次导出分别记录在 `screen_lookup`、`screen_review` 和 `screen_export`；候选恢复记录在 `screen_lookup_checkpoint`，导出恢复记录在 `screen_export_retry`，包含状态和 `duration_ms`。保存成功的文件还附有生成耗时，缓存读取时会返回原生成耗时。

### 下载科研报告

上述双来源综合任务通过证据校验后，回答下方会出现「下载科研报告」。Markdown 文件包含原问题、关键数据、综合结论、证据局限和实际引用的两类资料。 用户要求行动建议时，网页会显示「复核行动建议」。每条通过复核的建议会在聊天和 Markdown 中列出对应的 PDF 页码或公开来源。建议全部被拒绝时，服务可按现有证据重写一次并复核。仍缺少可发布建议时，页面保留两路检索结果。内部 PDF 链接指向当前网页地址及原始页码，需要能够访问该部署。纯文本内容可离线阅读。打开历史对话仍可下载同一版报告。

两路资料不足、综合暂停或校验失败时，页面保留可查看的检索结果，报告下载按钮不会出现。

### 代码目录

| 路径 | 职责 |
| --- | --- |
| `main.go` | 命令行入口和依赖初始化 |
| `internal/agent` | Eino 执行、提示词、对话上下文、研究任务和引用校验 |
| `internal/knowledge` | Qdrant 检索、文档管理、索引写入和样例 |
| `internal/pdf` | PDF 表格、图表和 OCR 提取 |
| `internal/papers` | 公开论文搜索、DOI 元数据核对、摘要和正文读取 |
| `internal/citations` | MCP 引文工具和 BibTeX 格式化 |
| `internal/web` | 网页、问答接口和进度推送 |
| `internal/ops` | 请求日志和综合暂停开关 |

### 证据校验与验收

启动网页并确认已有临港店运营手册后，运行 `python3 eval_research.py`。默认运行九道固定题，覆盖图表、混合问答、缺少公开来源、双论文复核、只有一篇论文、仅查内部、BibTeX 成功和失败，以及公开文献筛选。

- 用 `--list` 查看题目，用 `--case comparison` 单跑双论文复核，用 `--repeat 3` 重复同一题。可用 `--url` 指定 PVE 或其他部署。
- 标准输出是 JSONL，记录请求编号、检查结果、步骤时间和答案。终端摘要给出通过率和通过样本耗时中位数。任一题失败时退出码为 1。
- `go test ./...` 验证应用逻辑，`python3 -B -m unittest -v test_eval_research` 验证评测规则能识别错配原句、乱序和错误数字。网页用例依赖模型和公开接口，遇到失败可用请求编号查日志。

综合环节会检查结论中的阿拉伯数字是否出现在此次引用的材料里。行动建议使用自己的引用范围核对数字。客流量可以支持按高峰试调值守，公开预测研究可以支持试做预测。具体增员数量、未经验证的改善幅度和效果承诺会被拦截。遇到找不到的数字时保留两路检索结果，页面显示「数字校验未通过」。Go 测试覆盖数字正确、只出现在未引用材料、未在任何材料中出现等情况。综合任务引用规则提取的分时段柱状图时，会核对图例、时段和数值的组合。询问高峰时还会核对最大值。页面只展示通过校验的综合读数。

### PR 质量检查

在项目目录运行 `bash scripts/check.sh`，需要 Go、Python 3 和 Node.js。命令执行 Go 静态检查和竞态测试、Python 评测单测，以及 Python 和网页脚本的语法检查。

配置进入 GitHub 后，面向 `main` 的 PR 和 `main` 的推送会运行同一命令，检查名是 **Verify changes**。首次运行后，可在仓库 **Settings → Rules → Rulesets** 为 `main` 启用 **Require status checks to pass**，并选择该检查来约束合并。 [GitHub 合并检查文档](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets#require-status-checks-to-pass-before-merging)

涉及检索、模型、文档更新或任务恢复的改动，再用 [演示手册](DEMO.md) 跑对应的真实验收，并在 PR 记录结果。

### 交付验收与面试演示

完整流程、自动验收命令和讲解顺序见 [演示手册](DEMO.md)。演示覆盖 PDF 版本切换、双论文对照、断线恢复及 Markdown 交付。

### 在 Mac 对照聊天模型

保持同一份知识库、相同的向量模型和 `RK_THINK=false`。先跑默认网页，再启动一个独立网页容器测候选模型，使用同一组题。默认九题加 `--challenges` 后共十一题。下面的候选可替换为已安装的聊天模型。

```sh
python3 -B eval_research.py --challenges --label qwen3:4b-instruct > baseline.jsonl

docker compose -f compose.yaml -f compose.mac.yaml run --rm --no-deps \
  -p 127.0.0.1:18090:8080 -e RK_MODEL=qwen3:8b -e RK_THINK=false web
```

候选网页启动后，从另一个终端运行以下命令。评测按顺序执行，`--label` 用于标注已核对的服务配置。

```sh
python3 -B eval_research.py --url http://127.0.0.1:18090 \
  --challenges --label qwen3:8b > candidate.jsonl
python3 -B compare_research.py baseline.jsonl candidate.jsonl
```

汇总检查用例与重复次数一致，展示通过率、通过样本耗时中位数和失败阶段。公开资料短缺需要单独复测，路由规则以多轮同题结果确认。

### 综合分析暂停与故障定位

线上若发现综合分析持续给出错误结论，在 **运行 Compose 的服务器项目目录**执行 `touch .rk-synthesis-disabled`。服务会在综合开始前和返回结果前检查此文件，无需重启。网页会显示「已暂停」，两路检索有结果时仍可查看。用验收题确认停用后再排查。修复后删除该文件（`rm -f .rk-synthesis-disabled`），复测综合题和缺失来源题。

用户报告答复异常时，记下网页显示的请求编号。HTTP 客户端可读取响应头 `X-Request-ID`。在项目目录运行 `docker compose logs --since 15m web | rg -F '请求编号'`，查看该次请求的阶段、状态和毫秒耗时。Mac 原生 Ollama 配置可加 `-f compose.yaml -f compose.mac.yaml`。两路都无法运行时会明确报错。若一边超时，另一边的有效来源仍会返回。

### PDF 上传和页码引用

用 `docker compose up -d --build web` 启动带 PDF 解析器的网页。Mac 原生 Ollama 模式在命令里同时指定 `-f compose.yaml -f compose.mac.yaml`。Compose 的 MySQL 保存文档状态，`pdf-files` 卷保留原始文件。MySQL 密码可用 `RK_MYSQL_PASSWORD` 和 `RK_MYSQL_ROOT_PASSWORD` 设置。

在聊天页右上角点「文档」，上传文字版或扫描版 PDF。状态变成「可查询」后提问，展开来源即可打开对应的 PDF 页。单次上传支持 20 MB、100 页以内的文件，普通上传创建一份文档。在当前版本旁点「上传新版」，为同一文档更新 PDF。新版索引成功后，后续问答使用新版，旧引用仍可打开。一次 Agent 问答内使用同一版本。支持有文字层且数值列对齐的表格。入库时保留表头、数值和原页码。已有 PDF 可用「上传新版」重新解析。对没有可提取文字的页面，使用 Tesseract 识别简体中文和英文。引用标注 OCR，并链接到原 PDF 页。带图注的 PDF 页支持读取有柱顶标值的图片分组柱状图，并按图例与横轴组装数据。原图仍通过 PDF 页码打开。规则解析不了的带图注页面可交给 Ollama 图文模型。启动网页前，把已下载的 `qwen3-vl:2b-instruct` 设置为 `RK_PDF_VISION_MODEL`。图像模型给出的精确数据需对照原图。

### 归档和恢复 PDF

打开网页「文档」，在当前版本旁点「归档」。同一文档的全部版本都会退出新问答的检索范围，旧答案里的 PDF 页码链接仍可打开。归档期间先恢复才能继续上传新版。在归档文档旁点「恢复检索」，下一次查询即可使用当前最新的成功版本，无需重新上传或生成向量。

### 指定文档问答

在输入框上方的「全部知识库」下拉框选择一份已入库的 PDF。快速问答和 Agent 都只从这份 PDF 的最新成功版本取资料。引用保留实际使用的版本和原页。资料不足时按当前范围作答。如果该文档后来被归档，网页会提示重新选择。选择「全部知识库」即可恢复原来的检索和多工具任务。

切换范围后，Agent 的追问只参考当前会话中同一范围的问答。历史消息中的来源仍指向原先引用的版本。

### Mac 使用原生 Ollama

使用 `compose.mac.yaml` 时，Go 和 Qdrant 继续在 Docker 中运行，模型和向量请求交给 Mac 原生 Ollama。原生服务仅监听 `127.0.0.1:11534`，模型放在项目专用目录。若已按此方式准备 Ollama 便携程序，先在一个终端执行：

```sh
rk_ollama="$HOME/.local/share/rk-agent/ollama"
OLLAMA_HOST=127.0.0.1:11534 OLLAMA_MODELS="$rk_ollama/models" \
  OLLAMA_NO_CLOUD=1 OLLAMA_NUM_PARALLEL=1 "$rk_ollama/ollama" serve
```

Mac 配置默认使用 `qwen3:4b-instruct`。首次使用时，从另一个终端下载聊天模型和向量模型：

```sh
rk_ollama="$HOME/.local/share/rk-agent/ollama"
OLLAMA_HOST=127.0.0.1:11534 "$rk_ollama/ollama" pull qwen3:4b-instruct
OLLAMA_HOST=127.0.0.1:11534 "$rk_ollama/ollama" pull qwen3-embedding:0.6b
```

在另一个终端进入项目目录启动网页，访问 `http://127.0.0.1:8090/`：

```sh
docker compose -f compose.yaml -f compose.mac.yaml up -d --wait web
```

测试 CLI 时使用同一份覆盖配置：

```sh
docker compose -f compose.yaml -f compose.mac.yaml run --rm -T agent --ask '员工用餐时买一个经典蟹堡能打几折？'
```

普通查资料也可以从命令行运行 `--ask-fast`，复用网页的一次检索、一次模型生成流程。

```sh
docker compose -f compose.yaml -f compose.mac.yaml run --rm -T agent --ask-fast '员工用餐时买一个经典蟹堡能打几折？'
```

现有 Qdrant 索引可继续使用。关闭网页和 Qdrant 可执行 `docker compose -f compose.yaml -f compose.mac.yaml stop web qdrant`，原生 Ollama 可在启动它的终端按 Ctrl+C 关闭。

#### Mac 问答性能实测

在 Mac 原生 Ollama 上，同一道套餐计算题通过 Eino `--ask` 回答的耗时从 Thinking 模型的 57.20 秒降到 Instruct 模型的 8.95 秒，减少约 84%。Instruct 下，网页接口用时 2.96 秒，`--ask-fast` 用时 2.80 秒，均答对 19 枚并给出第 6 页来源。本轮实测覆盖少量问答。CPU 与 GPU 对照、测试口径和后续复测范围见 [技术决策记录](DECISIONS.md#2026-12-14--mac-推理与问答提速)。

### 部署健康检查

从部署机器执行：

```sh
curl -i http://127.0.0.1:8090/healthz
curl -i http://127.0.0.1:8090/readyz
```

`/healthz` 返回 200 表示 Go 网页进程能接收请求。`/readyz` 分别报告 `mysql`、`qdrant`、`chat_model` 和 `embedding_model`。全部必需依赖就绪时返回 200；连接失败、检查超时或配置的模型缺失时返回 503。未配置 MySQL 的本地模式显示 `disabled`，Compose 配置会检查 MySQL。探针只访问本部署的依赖和模型列表，实际问答能力用交付脚本验收。 [Ollama 模型列表接口](https://docs.ollama.com/api/tags) · [Qdrant 健康接口](https://qdrant.tech/documentation/ops-monitoring/monitoring/)

`docker compose ps web` 使用就绪检查显示容器健康状态。看到 `missing_model` 时核对服务实际配置的模型与 Ollama 列表；看到 `unavailable` 时先检查对应服务是否启动及网页容器能否连接。Mac 使用 `compose.mac.yaml` 时，给 Compose 命令加上同一组 `-f` 参数。 [Docker Compose 健康检查](https://docs.docker.com/reference/compose-file/services/#healthcheck)

### Ubuntu 局域网部署

已使用 PVE 中的 Ubuntu 24.04 虚拟机部署，Ubuntu 通过自己的 Wi-Fi 网卡接入局域网，Mac 用于开发和访问。将虚拟机的当前局域网 IP 和已安装的聊天模型写入服务器项目目录的 `.env`：

```dotenv
RK_WEB_BIND=192.168.1.100
RK_WEB_PORT=8090
RK_MODEL=qwen3:14b
```

`192.168.1.100` 是示例地址。以 Ubuntu 的 `ip -br -4 addr` 输出为准。先确认 Ollama 和 Qdrant 已启动，再执行：

```sh
sudo docker compose up -d --no-deps --pull never web
sudo docker compose ps web
```

`--pull never` 适用于 Go 镜像已加载到服务器的情况。局域网设备访问 虚拟机的局域网 IP 和网页端口，例如问「员工买经典蟹堡能打几折？」并核对《蟹堡王员工指南》第 7 页。Ollama 和 Qdrant 通过 Compose 内部网络访问。

如果其他设备打不开，先在 Ubuntu 本机请求同一地址。若本机返回 HTTP 200，且外部客户端在抓包时没有请求到达，检查 Wi-Fi 连接和局域网路径。上次 Ubuntu 关闭当前连接的 Wi-Fi 省电并重连后一度恢复互访，仍需区分省电与重连各自的影响。
