(() => {
  function markdownText(value) {
    if (typeof value !== 'string') return '';
    return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/[\\`*_{}\[\]#|]/g, '\\$&').replace(/^([+-])(?=\s)/gm, '\\$1')
      .replace(/^([0-9]+)\.(?=\s)/gm, '$1\\.').trim();
  }

  function referenceLine(source, origin, internal) {
    const label = markdownText(source?.label).replace(/\s+/g, ' ');
    if (!label) return '';
    try {
      const raw = source.url;
      if (typeof raw === 'string' && raw &&
          (!internal || /^\/api\/documents\/\d+\/pdf#page=\d+$/.test(raw))) {
        const link = internal ? new URL(raw, origin) : new URL(raw);
        if (!link.username && !link.password && ['http:', 'https:'].includes(link.protocol)) {
          return '- [' + label + '](<' + link.href + '>)';
        }
      }
    } catch {}
    return '- ' + label;
  }

  function markdown(report, origin) {
    const question = markdownText(report?.question);
    const analysis = markdownText(report?.analysis);
    const limitation = markdownText(report?.limitation);
    const lines = (sources, internal) => Array.isArray(sources) ?
      sources.map(source => referenceLine(source, origin, internal)).filter(Boolean) : [];
    const internal = lines(report?.internal, true);
    const external = lines(report?.public, false);
    if (!question || !analysis || !limitation || !internal.length || !external.length) return '';
    const findings = Array.isArray(report.findings) ?
      report.findings.map(markdownText).filter(Boolean).map(fact => '- ' + fact.replace(/\s+/g, ' ')) : [];
    const sections = ['# 科研分析报告', '## 研究问题\n\n' + question];
    if (findings.length) sections.push('## 关键数据\n\n' + findings.join('\n'));
    if (Array.isArray(report.comparison) && report.comparison.length) {
      const rows = report.comparison.map(paper => {
        const fields = ['### ' + markdownText(paper.title)];
        for (const [label, claim, excerpt] of [
          ['数据', paper.data, paper.dataEvidence],
          ['方法', paper.method, paper.methodEvidence],
        ]) {
          const text = markdownText(claim);
          const evidence = markdownText(excerpt);
          if (!evidence || text !== evidence) fields.push('- ' + label + '：' + text);
          if (evidence) fields.push('- ' + label + '原句：' + evidence);
        }
        return fields.join('\n');
      });
      sections.push('## 论文对照\n\n' + rows.join('\n\n'));
    }
    sections.push('## 综合结论\n\n' + analysis);
    if (Array.isArray(report.recommendationItems) && report.recommendationItems.length) {
      const actions = report.recommendationItems.map(item => {
        const sources = Array.isArray(item.sources) ? item.sources.map(source =>
          referenceLine(source, origin, source?.url?.startsWith?.('/api/documents/') === true)).filter(Boolean) : [];
        return '- ' + markdownText(item.text) + sources.map(line => '\n  ' + line).join('');
      });
      sections.push('## 行动建议\n\n' + actions.join('\n'));
    } else {
      const recommendation = markdownText(report.recommendation);
      if (recommendation) sections.push('## 行动建议\n\n' + recommendation);
    }
    sections.push(
      '## 证据局限\n\n' + limitation,
      '## 内部依据\n\n' + internal.join('\n'),
      '## 公开依据\n\n' + external.join('\n'),
    );
    return sections.join('\n\n') + '\n';
  }

  window.RKReport = { markdown };
})();
