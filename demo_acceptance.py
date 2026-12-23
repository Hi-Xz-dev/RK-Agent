"""Run the RK-Agent Mac delivery demo against the local Compose stack."""
import argparse
import json
import re
import subprocess
import time
import uuid
from pathlib import Path
from urllib.request import Request, urlopen

from eval_research import CHART, PAPER_DOI, SECOND_DOI, evaluate

BASE = "http://127.0.0.1:8090"
ROOT = Path(__file__).resolve().parent
COMPOSE = ["docker", "compose", "-f", "compose.yaml", "-f", "compose.mac.yaml"]
HOURS = "临港店周末堂食最后接单时间是几点？只回答最后接单时间并标明出处。"
DOIS = [PAPER_DOI, SECOND_DOI]


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def request(path, data=None, *, content_type="application/json", stream=False):
    headers = {}
    if data is not None:
        headers["Content-Type"] = content_type
        if not isinstance(data, bytes):
            data = json.dumps(data).encode()
    if stream:
        headers["Accept"] = "application/x-ndjson"
    return urlopen(Request(BASE + path, data, headers), timeout=185)


def read_json(path, data=None):
    with request(path, data) as response:
        return json.load(response)


def upload(path, fixture, prefix):
    name = prefix + "-" + fixture.name
    boundary = uuid.uuid4().hex
    head = (f'--{boundary}\r\nContent-Disposition: form-data; name="pdf"; filename="{name}"\r\n'
            f'Content-Type: application/pdf\r\n\r\n').encode()
    body = head + fixture.read_bytes() + f'\r\n--{boundary}--\r\n'.encode()
    with request(path, body, content_type=f"multipart/form-data; boundary={boundary}") as response:
        return json.load(response)


def original(id, fixture):
    with request(f"/api/documents/{id}/pdf") as response:
        require(response.read() == fixture.read_bytes(), f"PDF {id} 原始文件与样例不同")


def check_hours(root_id, doc_id, version, minute):
    answer = read_json("/api/ask", {"mode": "fast", "question": HOURS, "documentId": root_id})
    sources = answer.get("sources") or ([answer["source"]] if answer.get("source") else [])
    matches = any(source.get("documentId") == doc_id and source.get("version") == version
                  and source.get("page") == 1 for source in sources)
    hour = rf"(?<!\d)21\s*[：:]\s*{minute}(?!\d)"
    require(matches and bool(re.search(hour, answer.get("answer", ""))), f"v{version} 堂食时间或引用不匹配")
    return {"version": version, "documentId": doc_id, "page": 1, "lastOrder": f"21:{minute}"}


def stream_ask(payload, disconnect=False):
    steps, events = {}, []
    result = None
    with request("/api/ask", payload, stream=True) as response:
        require(response.headers.get("X-Conversation-Memory") == "server", "当前请求未启用服务端记忆")
        request_id = response.headers["X-Request-ID"]
        for raw in response:
            message = json.loads(raw)
            if "error" in message:
                raise RuntimeError(message["error"])
            if "progress" in message:
                progress = message["progress"]
                step, status = progress["step"], progress["status"]
                steps[step] = status
                events.append((step, status))
                if disconnect and (step, status) == ("public", "completed"):
                    break
            if "result" in message:
                result = message["result"]
    return request_id, steps, events, result


def restart_web():
    subprocess.run([*COMPOSE, "restart", "web"], check=True, cwd=ROOT)
    for _ in range(40):
        try:
            with urlopen(BASE + "/", timeout=2):
                return
        except OSError:
            time.sleep(1)
    raise RuntimeError("网页重启后未恢复")


def check_restored(request_id):
    logs = subprocess.run([*COMPOSE, "logs", "--since", "15m", "web"], cwd=ROOT, check=True,
                          capture_output=True, text=True).stdout
    lines = [line for line in logs.splitlines() if f"request_id={request_id} " in line]
    for stage in ("literature_internal_checkpoint", "literature_public_checkpoint"):
        require(any(f"stage={stage} status=restored" in line for line in lines), f"未观察到已恢复的 {stage}")
    return lines


def markdown(report):
    renderer = """
const fs = require('node:fs');
const vm = require('node:vm');
const [path, origin] = process.argv.slice(1);
const context = {window: {}, URL};
vm.runInNewContext(fs.readFileSync(path, 'utf8'), context);
process.stdout.write(context.window.RKReport.markdown(JSON.parse(fs.readFileSync(0, 'utf8')), origin));
"""
    return subprocess.run(["node", "-e", renderer, str(ROOT / "internal/web/report.js"), BASE],
                          input=json.dumps(report, ensure_ascii=False), capture_output=True, text=True,
                          check=True).stdout


def demo(destination, restart):
    first, second = [ROOT / f"output/pdf/krusty-krab-harbor-operations-v{version}.pdf" for version in (1, 2)]
    for fixture in (first, second):
        require(fixture.is_file(), f"缺少演示 PDF {fixture.name}")
    destination.mkdir(parents=True, exist_ok=True)
    require(not any((destination / name).exists() for name in ("acceptance.json", "research-report.md")),
            "输出目录已有验收文件，请为本次验收选择新目录")
    trace = {"restart": restart, "attempts": [], "passed": False}
    token, root_id = None, None
    try:
        prefix = "demo-" + uuid.uuid4().hex[:10]
        doc1 = upload("/api/documents", first, prefix)
        root_id = doc1.get("rootId") or doc1["id"]
        trace["v1"] = check_hours(root_id, doc1["id"], 1, 35)
        print("v1：21:35，引用第 1 页。", flush=True)
        doc2 = upload(f"/api/documents/{root_id}/versions", second, prefix)
        trace["v2"] = check_hours(root_id, doc2["id"], 2, 30)
        original(doc1["id"], first)
        print("v2：21:30，继续使用同一文档范围，旧版 PDF 仍可下载。", flush=True)
        token = read_json("/api/memory/session", {})["token"]
        payload = {"mode": "agent", "question": "交付演示用论文对照", "documentId": root_id,
                   "memory": {"token": token, "turnId": uuid.uuid4().hex, "startedAt": int(time.time() * 1000)},
                   "literature": {"internalQuestion": CHART, "dois": DOIS,
                                  "goal": "对比两篇研究的数据和方法并给出周末排班建议。"}}
        for _ in range(3):
            request_id, steps, events, _ = stream_ask(payload, disconnect=True)
            trace["attempts"].append({"phase": "lookup", "requestId": request_id, "steps": steps, "events": events})
            if steps.get("public") == "completed":
                break
        else:
            raise RuntimeError("未取得两篇可用公开论文，无法进入恢复验收")
        print("两路取证完成，主动关闭回答流。", flush=True)
        if restart:
            restart_web()
        for _ in range(3):
            request_id, steps, events, result = stream_ask(payload)
            logs = check_restored(request_id)
            trace["attempts"].append({"phase": "resume", "requestId": request_id, "steps": steps,
                                      "events": events, "checkpointLogs": logs})
            if result and result.get("report"):
                break
        else:
            raise RuntimeError("两路证据已恢复，报告未通过发布门槛")
        checks = evaluate("comparison", result, steps, events)
        require(all(checks.values()), "报告断言失败：" + "、".join(key for key, ok in checks.items() if not ok))
        report = result["report"]
        expected_path = f"/api/documents/{doc2['id']}/pdf#page=3"
        require(any(ref.get("url") == expected_path for ref in report["internal"]), "报告未引用新版第 3 页")
        rendered = markdown(report)
        require(all(text in rendered for text in [BASE + expected_path, *DOIS, "## 论文对照", "## 行动建议"]),
                "导出 Markdown 缺少来源、论文对照或行动建议")
        (destination / "research-report.md").write_text(rendered)
        trace["checks"] = checks
        trace["passed"] = True
        print("已恢复两路证据，原句与建议复核通过，Markdown 已保存。", flush=True)
    except Exception as exc:
        trace["error"] = str(exc)
        raise
    finally:
        cleanup = {}
        for label, path, data in (
            ("sessionDeleted", "/api/memory/delete", {"token": token} if token else None),
            ("documentArchived", f"/api/documents/{root_id}/archive", {} if root_id else None),
        ):
            if data is None:
                continue
            try:
                with request(path, data):
                    cleanup[label] = True
            except OSError:
                cleanup[label] = False
        trace["cleanup"] = cleanup
        trace["passed"] = trace["passed"] and all(cleanup.values())
        (destination / "acceptance.json").write_text(json.dumps(trace, ensure_ascii=False, indent=2) + "\n")
        if "error" not in trace:
            require(all(cleanup.values()), "演示清理未全部完成，请核对 acceptance.json")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-dir", type=Path, required=True)
    parser.add_argument("--restart-web", action="store_true", help="在断开后重启本机 Compose 网页服务")
    args = parser.parse_args()
    try:
        demo(args.output_dir, args.restart_web)
    except (RuntimeError, OSError, subprocess.SubprocessError) as exc:
        parser.exit(1, f"演示验收失败：{exc}\n")


if __name__ == "__main__":
    main()
