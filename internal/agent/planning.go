package agent

import "strings"

func splitExplicitSources(question string) (local, public string) {
	if strings.Contains(question, "不要联网") || strings.Contains(question, "只查内部") {
		return "", ""
	}
	isInternal := func(clause string) bool {
		return strings.Contains(clause, "内部") || strings.Contains(clause, "知识库") ||
			strings.Contains(clause, "手册") || strings.Contains(clause, "已上传")
	}
	for _, clause := range strings.FieldsFunc(question, func(r rune) bool { return r == '。' || r == '；' || r == ';' || r == '\n' }) {
		clause = strings.TrimSpace(clause)
		if isInternal(clause) && strings.Contains(clause, "公开") {
			for _, connector := range []string{"，再查", "，同时查", "，并查", ", 再查", ", 同时查", ", 并查", "，以及", "，另查", "，另外查", "，并找", "，并检索"} {
				head, tail, found := strings.Cut(clause, connector)
				if !found || !isInternal(head) || strings.Contains(head, "公开") || !strings.Contains(tail, "公开") {
					continue
				}
				local = strings.TrimSpace(head)
				topic, request, found := strings.Cut(tail, "，给出")
				if found {
					local += "，请仅根据原文给出" + request
				}
				public = "查" + strings.TrimSpace(topic)
				break
			}
			continue
		}
		if strings.Contains(clause, "公开") {
			public = clause
		} else if isInternal(clause) {
			local = clause
		}
	}
	return local, public
}
