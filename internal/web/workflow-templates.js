(() => {
  const prefix = 'rk-agent.literature-template.v1.';
  const idPattern = /^[a-f0-9]{32}$/;

  function read(id) {
    if (!idPattern.test(id)) return null;
    try {
      const record = JSON.parse(localStorage.getItem(prefix + id));
      if (!record || record.id !== id || typeof record.name !== 'string' ||
          !Number.isFinite(record.updatedAt) || typeof record.input?.internalQuestion !== 'string' ||
          typeof record.input.publicTopic !== 'string' || typeof record.input.goal !== 'string' ||
          !Array.isArray(record.input.dois) || !record.input.dois.every(doi => typeof doi === 'string') ||
          (record.documentId != null && (!Number.isSafeInteger(record.documentId) || record.documentId <= 0))) {
        return null;
      }
      return record;
    } catch (error) {
      if (error instanceof SyntaxError) return null;
      throw error;
    }
  }

  function list() {
    const records = [];
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key?.startsWith(prefix)) continue;
      const record = read(key.slice(prefix.length));
      if (record) records.push(record);
    }
    return records.sort((a, b) => b.updatedAt - a.updatedAt || a.name.localeCompare(b.name));
  }

  function save({ id, name, documentId, input }) {
    name = name.trim();
    if (!name || Array.from(name).length > 60) {
      throw new Error('请填写 60 字以内的模板名称。');
    }
    if (id && !read(id)) throw new Error('该模板已删除，请另存为新模板。');
    if (!id) id = window.RKConversations.newID();
    localStorage.setItem(prefix + id, JSON.stringify({ id, name, documentId, input, updatedAt: Date.now() }));
    return id;
  }

  window.RKWorkflowTemplates = {
    read, list, save,
    remove(id) {
      if (idPattern.test(id)) localStorage.removeItem(prefix + id);
    },
  };
})();
