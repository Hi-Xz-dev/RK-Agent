import copy
import unittest

from eval_research import PAPER_DOI, SECOND_DOI, evaluate


class EvaluationChecks(unittest.TestCase):
    def test_comparison_rejects_borrowed_sentence_and_wrong_order(self):
        first = "https://doi.org/" + PAPER_DOI
        second = "https://doi.org/" + SECOND_DOI
        verdict = {
            "answer": "柜台 17—20 时 108 笔。取餐柜 20—22 时 74 笔。",
            "sources": [{"paper": "harbor-operations.pdf", "page": 3, "chart": True}],
            "webSources": [
                {"url": first, "abstract": "Sales and weather records. Neural network."},
                {"url": second, "abstract": "Store inventory records. Random forest."},
            ],
            "report": {
                "public": [{"label": "论文二", "url": second}, {"label": "论文一", "url": first}],
                "comparison": [
                    {"title": "论文一", "dataEvidence": "Sales and weather records.", "methodEvidence": "Neural network."},
                    {"title": "论文二", "dataEvidence": "Store inventory records.", "methodEvidence": "Random forest."},
                ],
                "internal": [{"label": "客流图", "url": "/api/documents/17/pdf#page=3"}],
                "recommendation": "按高峰配置人手。",
                "recommendationItems": [
                    {"text": "按高峰配置人手", "sources": [{"label": "客流图", "url": "/api/documents/17/pdf#page=3"}]},
                ],
            },
        }
        progress = [("internal", "completed"), ("public", "running"),
                    ("comparison", "finished"), ("paper_review", "running"), ("paper_review", "finished"),
                    ("recommendation_review", "running"), ("recommendation_review", "finished")]
        self.assertTrue(all(evaluate("comparison", verdict, dict(progress), progress).values()))
        wrong = copy.deepcopy(verdict)
        wrong["report"]["comparison"][1]["methodEvidence"] = "Neural network."
        wrong["report"]["recommendationItems"][0]["sources"][0]["url"] = "/api/documents/99/pdf#page=3"
        checks = evaluate("comparison", wrong, dict(progress), list(reversed(progress)))
        self.assertFalse(checks["四条数据和方法原句可回溯"])
        self.assertFalse(checks["内部证据先于公开检索"])
        self.assertFalse(checks["对照完成后进入原句复核"])
        self.assertFalse(checks["行动建议完成复核且逐条绑定已引用来源"])

    def test_compound_screening_requires_abstract_and_refuses_partial_match(self):
        result = {
            "screening": [{"doi": SECOND_DOI, "status": "pending"}],
            "webSources": [{"doi": SECOND_DOI, "abstract": "Historical sales were used."}],
        }
        steps = {"screen_export": "skipped"}
        self.assertTrue(all(evaluate("screening-compound", result, steps).values()))
        result["screening"][0]["status"] = "included"
        self.assertFalse(evaluate("screening-compound", result, steps)["缺少气象数据的论文保持待核实"])
        result["webSources"][0]["abstract"] = ""
        self.assertFalse(evaluate("screening-compound", result, steps)["已取得原摘要供筛选"])

    def test_chart_accepts_explicit_peak_rows_and_rejects_larger_number(self):
        answer = "柜台订单最多的时段：17—20 时；最大值：108\n取餐柜订单最多的时段：20—22 时；最大值：74"
        checks = evaluate("chart", {"answer": answer}, {})
        self.assertTrue(checks["柜台 17–20 时、108 笔"])
        self.assertTrue(checks["取餐柜 20–22 时、74 笔"])
        checks = evaluate("chart", {"answer": answer.replace("最大值：108", "最大值：1080")}, {})
        self.assertFalse(checks["柜台 17–20 时、108 笔"])

    def test_chart_rejects_digit_prefix(self):
        checks = evaluate("chart", {"answer": "柜台 17—20 时 1080 笔。"}, {})
        self.assertFalse(checks["柜台 17–20 时、108 笔"])


if __name__ == "__main__":
    unittest.main()
