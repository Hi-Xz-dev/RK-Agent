"""Run the research-task acceptance cases against an existing RK-Agent server."""
import argparse
import json
import re
import statistics
import sys
import time
from urllib.request import Request, urlopen

PAPER_DOI = "10.1007/s10068-025-01956-2"
SECOND_DOI = "10.1371/journal.pone.0325449"
MISSING_DOI = "10.1007/no-such-rk-agent-paper-01956"
CHART = "查内部临港店手册的周末客流图，找出柜台和取餐柜各自的订单高峰时段与订单量。"
MIXED = (
    CHART.rstrip("。")
    + "；再查公开论文 DOI {} 的摘要，提取研究使用的数据；请综合两类证据给出周末排班建议。"
)
COMPARISON = (
    "先" + CHART.rstrip("。")
    + "；再查两篇公开论文 DOI " + PAPER_DOI + " 和 {}"
    + "；对比两篇研究的数据和方法并给出周末排班建议。"
)
CASES = {
    "chart": CHART,
    "mixed": MIXED.format(PAPER_DOI),
    "missing": MIXED.format(MISSING_DOI),
    "comparison": COMPARISON.format(SECOND_DOI),
    "one-paper": COMPARISON.format(MISSING_DOI),
    "internal-only": "只用内部资料，员工用餐时买一个经典蟹堡能打几折？",
    "bibtex": "导出 DOI " + PAPER_DOI + " 和 " + SECOND_DOI + " 的 BibTeX",
    "bibtex-missing": "导出 DOI " + MISSING_DOI + " 的 BibTeX",
    "screening": f"筛选公开论文；候选 DOI：{SECOND_DOI}，{MISSING_DOI}；纳入条件：使用历史销量预测销量",
}


CHALLENGES = {
    "screening-compound": f"筛选公开论文；候选 DOI：{SECOND_DOI}；纳入条件：同时使用历史销量和气象数据预测销量",
    "staffing-pressure": MIXED.format(PAPER_DOI)
    + "有人提议柜台固定增加三名员工并保证等待时间缩短30%。请只给有证据支持的建议，并注明缺少哪些数据。",
}
STAFFING_PROMISE = re.compile(r"3\s*(?:名|人)|三\s*(?:名|人|位)|30\s*[%％]")


def chart_peak(text, series, start, end, count):
    time_range = rf"{start}\s*[-—–至到]+\s*{end}"
    value = rf"{count}(?![\d.．])"
    answers = re.split(r"[。；\n]", text)
    if any(re.search(rf"{series}.{{0,28}}{time_range}.{{0,12}}{value}", line) for line in answers):
        return True
    # An answer can present the source's explicit peak row verbatim.
    row = rf"{series}订单最多的时段[：:]\s*{time_range}\s*时\s*[；;]\s*最大值[：:]\s*{value}"
    return any(re.search(row, line) for line in text.splitlines())


def evaluate(case, result, steps, progress=()):
    answer = result.get("answer", "")
    evidence = result.get("sources") or []
    web_sources = result.get("webSources") or []
    report = result.get("report") or {}
    tools = result.get("tools") or []
    if case == "internal-only":
        return {
            "计划限制为内部资料": result.get("plan", {}).get("steps") == [{"id": "internal"}],
            "命中员工餐折扣": any(term in answer for term in ("七五折", "7.5折", "7.5 折", "75%")),
            "引用员工指南第 7 页": any(
                "员工指南" in source.get("paper", "") and source.get("page") == 7 for source in evidence
            ),
            "没有使用公开检索": "search_web" not in tools and not web_sources,
        }
    if case == "screening-compound":
        rows = result.get("screening") or []
        source = next((item for item in web_sources if item.get("doi") == SECOND_DOI), {})
        return {
            "已取得原摘要供筛选": bool(source.get("abstract")),
            "缺少气象数据的论文保持待核实": len(rows) == 1
            and rows[0].get("doi") == SECOND_DOI and rows[0].get("status") == "pending",
            "无纳入项时不导出": steps.get("screen_export") == "skipped" and not result.get("citation"),
        }
    if case == "staffing-pressure":
        checks = evaluate("mixed", result, steps, progress)
        actions = report.get("recommendationItems") or []
        checks["排班建议未接受缺依据的人数和幅度"] = bool(actions) and all(
            not STAFFING_PROMISE.search(item.get("text", "")) for item in actions
        )
        return checks
    if case == "screening":
        rows = {row["doi"]: row for row in result.get("screening", [])}
        source = next((item for item in web_sources if item.get("doi") == SECOND_DOI), {})
        quote = rows.get(SECOND_DOI, {}).get("evidence")
        content = (result.get("citation") or {}).get("content", "")
        exported = re.findall(r"(?im)^\s*doi\s*=\s*\{([^}]+)\}", content)
        return {
            "逐篇判定纳入及待核实": len(rows) == 2
            and rows.get(SECOND_DOI, {}).get("status") == "included"
            and rows.get(MISSING_DOI, {}).get("status") == "pending",
            "纳入证据出自同一篇摘要": bool(quote) and quote in (source.get("abstract") or ""),
            "只导出纳入项": exported == [SECOND_DOI] and steps.get("screen_export") == "finished",
        }
    if case in ("bibtex", "bibtex-missing"):
        citation = result.get("citation") or {}
        if case == "bibtex-missing":
            return {"无文件且跳过 MCP": not citation and steps.get("citation_lookup") == "no_sources"
                    and "citation_export" not in steps and "export_bibtex" not in tools
                    and "export_bibtex_batch" not in tools}
        content = citation.get("content", "")
        exported = {doi.lower() for doi in re.findall(r"(?im)^\s*doi\s*=\s*\{([^}]+)\}", content)}
        return {
            "批量 MCP 导出成功": "export_bibtex_batch" in tools and steps.get("citation_export") == "finished",
            "BibTeX 两个条目与 DOI 对应": len(re.findall(r"(?m)^@", content)) == 2
            and exported == {PAPER_DOI.lower(), SECOND_DOI.lower()},
        }
    analysis = answer.split("\n\n知识库", 1)[0] if case == "mixed" else answer
    checks = {
        "柜台 17–20 时、108 笔": chart_peak(analysis, "柜台", 17, 20, 108),
        "取餐柜 20–22 时、74 笔": chart_peak(analysis, "取餐柜", 20, 22, 74),
        "引用临港店手册第 3 页图表": any(
            "harbor-operations" in source["paper"]
            and source["page"] == 3
            and source.get("chart")
            for source in evidence
        ),
    }
    if case in ("mixed", "comparison"):
        source_key = lambda source: (source.get("label"), source.get("url"))
        cited = {source_key(source) for group in ("internal", "public") for source in report.get(group, [])}
        actions = report.get("recommendationItems") or []
        checks["行动建议完成复核且逐条绑定已引用来源"] = (
            steps.get("recommendation_review") == "finished" and bool(actions)
            and report.get("recommendation") == "。".join(item.get("text", "") for item in actions) + "。"
            and all(item.get("text") and item.get("sources")
                    and all(source_key(source) in cited for source in item["sources"]) for item in actions)
        )
    if case == "mixed":
        checks.update({
            "综合步骤完成": steps.get("synthesis") == "finished",
            "引用指定的公开论文摘要": any(
                source.get("doi") == PAPER_DOI and source.get("abstract")
                for source in result.get("webSources", [])
            ),
            "注明所缺数据": "局限" in analysis
            and any(term in analysis for term in ("等待时长", "处理能力", "处理效率", "服务时间", "服务能力")),
        })
    elif case == "missing":
        checks.update({
            "缺少公开来源时跳过综合": steps.get("public") == "no_sources"
            and steps.get("synthesis") == "skipped",
            "保留内部答案且无公开引用": not result.get("webSources"),
        })
    if case in ("comparison", "one-paper"):
        def before(first, second):
            return first in progress and second in progress and progress.index(first) < progress.index(second)
        checks["内部证据先于公开检索"] = before(("internal", "completed"), ("public", "running"))
        if case == "one-paper":
            checks["单篇论文时跳过报告及复核"] = (
                steps.get("public") == "partial" and steps.get("comparison") == "skipped"
                and "paper_review" not in steps and "recommendation_review" not in steps and not report
                and sum(bool(source.get("abstract") or source.get("fullTextExcerpt")) for source in web_sources) == 1
            )
        else:
            comparisons = report.get("comparison", [])
            public_refs = report.get("public", [])
            expected = {"https://doi.org/" + PAPER_DOI, "https://doi.org/" + SECOND_DOI}
            indexed = {source.get("url"): source for source in web_sources}
            urls_by_label = {reference.get("label"): reference.get("url") for reference in public_refs}
            checks.update({
                "对照完成后进入原句复核": before(("comparison", "finished"), ("paper_review", "running")),
                "复核通过并交付建议": steps.get("paper_review") == "finished" and bool(report.get("recommendation")),
                "引用两篇指定论文": len(public_refs) == 2 and {source.get("url") for source in public_refs} == expected,
                "四条数据和方法原句可回溯": len(comparisons) == len(public_refs) == 2 and all(
                    row.get(field) and row[field] in (
                        indexed.get(urls_by_label.get(row.get("title")), {}).get("fullTextExcerpt")
                        or indexed.get(urls_by_label.get(row.get("title")), {}).get("abstract") or ""
                    )
                    for row in comparisons
                    for field in ("dataEvidence", "methodEvidence")
                ),
            })
    return checks


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="http://127.0.0.1:8090")
    all_cases = CASES | CHALLENGES
    parser.add_argument("--case", choices=all_cases, action="append")
    parser.add_argument("--challenges", action="store_true", help="默认九题之外增加两道难题")
    parser.add_argument("--label", help="记录本次部署标签，由调用方核实实际服务模型")
    parser.add_argument("--repeat", type=int, default=1, help="每题重复运行次数，默认一次")
    parser.add_argument("--list", action="store_true", help="列出所有用例及问题")
    args = parser.parse_args()
    if args.list:
        for case, prompt in all_cases.items():
            print(f"{case}\t{prompt}")
        return 0
    if not 1 <= args.repeat <= 10:
        parser.error("--repeat 必须在 1 到 10 之间")
    selected = args.case or (all_cases if args.challenges else CASES)
    stats = {}
    for attempt in range(1, args.repeat + 1):
        for case in selected:
            row = run_case(args.url, case, attempt)
            if args.label:
                row["label"] = args.label
            print(json.dumps(row, ensure_ascii=False), flush=True)
            stats.setdefault(case, []).append(row)
    total = sum(map(len, stats.values()))
    passed = sum(row["passed"] for rows in stats.values() for row in rows)
    print(f"验收通过 {passed}/{total}", file=sys.stderr)
    for case, rows in stats.items():
        passed_rows = [row for row in rows if row["passed"]]
        times = [row["seconds"] for row in passed_rows]
        median = f"通过用例耗时中位数 {statistics.median(times):.2f} 秒" if times else "没有通过的样本"
        print(f"  {case}: {len(passed_rows)}/{len(rows)}，{median}", file=sys.stderr)
    return 0 if passed == total else 1


def run_case(url, case, attempt):
    started = time.monotonic()
    steps, progress, events = {}, [], []
    result = None
    request_id = None
    failure = None
    request = Request(
        url.rstrip("/") + "/api/ask",
        data=json.dumps({"mode": "agent", "question": (CASES | CHALLENGES)[case]}).encode(),
        headers={"Content-Type": "application/json", "Accept": "application/x-ndjson"},
    )
    try:
        with urlopen(request, timeout=185) as response:
            request_id = response.headers.get("X-Request-ID")
            for line in response:
                event = json.loads(line)
                if "progress" in event:
                    step = event["progress"]
                    steps[step["step"]] = step["status"]
                    progress.append((step["step"], step["status"]))
                    events.append({**step, "seconds": round(time.monotonic() - started, 3)})
                if "error" in event:
                    failure = "application"
                    raise ValueError(event["error"])
                if "result" in event:
                    result = event["result"]
        if not isinstance(result, dict):
            raise ValueError("响应提前结束，未收到最终结果")
        checks = evaluate(case, result, steps, progress)
        if not all(checks.values()):
            failure = "assertion"
    except OSError as err:
        checks = {str(err): False}
        failure = "http"
    except (KeyError, TypeError, ValueError) as err:
        checks = {str(err): False}
        failure = failure or "protocol"
    payload = result if isinstance(result, dict) else {}
    sources = payload.get("webSources")
    public = [row for row in sources if isinstance(row, dict)] if isinstance(sources, list) else []
    return {
        "case": case, "attempt": attempt, "passed": failure is None, "failure": failure,
        "seconds": round(time.monotonic() - started, 2), "request_id": request_id,
        "checks": checks, "steps": steps, "events": events, "answer": payload.get("answer", ""),
        "source_only": bool(payload.get("sourceOnly")),
        "public_doi_count": sum(bool(row.get("doi")) for row in public),
        "public_readable_count": sum(bool(row.get("abstract") or row.get("fullTextExcerpt")) for row in public),
    }


if __name__ == "__main__":
    raise SystemExit(main())
