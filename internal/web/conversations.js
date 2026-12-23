(() => {
  const prefix = 'rk-agent.conversation.v1.';
  const memoryPrefix = 'rk-agent.memory.v1.';
  const tokenPattern = /^[a-f0-9]{64}$/;
  const activeKey = 'rk-agent.active-conversation.v1';
  const idPattern = /^[a-f0-9]{32}$/;

  function newID() {
    return Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');
  }

  function read(id) {
    if (!idPattern.test(id)) return null;
    const raw = localStorage.getItem(prefix + id);
    if (raw === null) return null;
    try {
      const conversation = JSON.parse(raw);
      if (conversation?.id !== id || !Array.isArray(conversation.turns) || !Number.isFinite(conversation.updatedAt)) {
        return null;
      }
      conversation.turns = conversation.turns.filter(turn => turn && idPattern.test(turn.id) &&
        typeof turn.question === 'string' && Number.isFinite(turn.startedAt) &&
        (turn.mode === 'agent' || turn.mode === 'fast'));
      return conversation.turns.length ? conversation : null;
    } catch {
      return null;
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
    return records.sort((a, b) => b.updatedAt - a.updatedAt);
  }

  function saveTurn(conversationID, turn, allowCreate) {
    const existing = read(conversationID);
    if (!existing && !allowCreate) return false;
    const turns = existing?.turns ?? [];
    const index = turns.findIndex(item => item.id === turn.id);
    if (index === -1) turns.push(turn);
    else turns[index] = turn;
    turns.sort((a, b) => a.startedAt - b.startedAt || a.id.localeCompare(b.id));
    localStorage.setItem(prefix + conversationID, JSON.stringify({
      id: conversationID, updatedAt: Date.now(), turns,
    }));
    return true;
  }

  window.RKConversations = {
    newID, read, list, saveTurn,
    active() { return sessionStorage.getItem(activeKey); },
    select(id) { sessionStorage.setItem(activeKey, id); },
    memory(id) {
      const token = idPattern.test(id) ? localStorage.getItem(memoryPrefix + id) : null;
      return tokenPattern.test(token) ? token : null;
    },
    setMemory(id, token) {
      if (!idPattern.test(id) || !tokenPattern.test(token)) return false;
      localStorage.setItem(memoryPrefix + id, token);
      return true;
    },
    remove(id) {
      if (!idPattern.test(id)) return;
      localStorage.removeItem(prefix + id);
      localStorage.removeItem(memoryPrefix + id);
    },
  };
})();
