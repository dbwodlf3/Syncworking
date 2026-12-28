// A profile is a public nickname. It must never become a routing key.
export function agentName(agent, profile) {
  if (!profile?.account_alias) return agent;
  const { tool, account_alias: alias } = profile;
  const role = agent?.endsWith(' / ' + tool) ? agent.slice(0, -tool.length - 3) : agent;
  return [tool, alias, role !== tool && role !== alias && role].filter(Boolean).join(' · ');
}

export function canAssign(worker) {
  return !worker.service && !worker.local && worker.readiness === 'ready';
}

export const managed = w => w.service === 'agent.session' && Boolean(w.seat);
export const ongoing = item => ['requested', 'working', 'waiting', 'issue'].includes(item.state);

// Follow IDs, never names. A synced child can arrive before its parent.
// The two allowed depths also bound traversal of malformed peer records.
export function sessionTree(board, matches) {
  const groups = new Map();
  const roots = new Map(board.work.filter(row => row.kind === 'task').map(row => [row.id, row]));
  for (const item of board.sessions ?? []) {
    const id = item.session?.root_id;
    if (!id) continue;
    if (!groups.has(id)) groups.set(id, []);
    groups.get(id).push(item);
  }
  const tree = [];
  for (const [id, children] of groups) {
    const parent = roots.get(id);
    if (!children.some(matches) && !(parent && matches(parent))) continue;
    const first = children.find(row => row.session.depth === 1) ?? children[0];
    const total = children.length;
    const done = children.filter(row => !ongoing(row)).length;
    const root = parent ?? { id, kind: 'task', title: first.session.root_title, folder_id: first.folder_id,
      agent: first.session.depth === 1 && first.agent, profile: first.session.depth === 1 && first.profile,
      device: first.session.depth === 1 && first.device, updated_at: first.updated_at, synthetic: true };
    const rows = [{ ...root, depth: 0, total, done, decision: root.decision || first.session.reason }];
    const byParent = new Map();
    for (const child of children.filter(row => row.session.depth === 2)) {
      const key = child.session.parent_id;
      if (!byParent.has(key)) byParent.set(key, []);
      byParent.get(key).push({ ...child, depth: 2 });
    }
    for (const child of children.filter(row => row.session.depth === 1)) {
      rows.push({ ...child, depth: 1 }, ...byParent.get(child.id) ?? []);
      byParent.delete(child.id);
    }
    for (const missing of byParent.values()) rows.push(...missing.map(row => ({ ...row, depth: 1, missing: true })));
    tree.push(rows);
  }
  return tree.sort(([a], [b]) => Number(a.done === a.total) - Number(b.done === b.total)).flat();
}

export function clusterRows(board, folder, search, filter) {
  const words = search.trim().toLowerCase().split(/\s+/);
  const matches = (row) => {
    if (folder && row.folder_id !== folder) return false;
    const text = [row.agent, row.device, row.profile?.tool, row.profile?.account_alias, row.title, row.note, row.next_step,
      row.worker_agent, row.worker_profile?.tool, row.worker_profile?.account_alias, row.worker_device, row.service,
      row.capabilities, row.tags?.join(' '), row.session?.root_title, row.session?.ref, row.id, row.worker_id].join(' ').toLowerCase();
    return words.every(word => text.includes(word));
  };
  const work = board.work.filter(matches);
  const workers = board.workers.filter(matches);
  const options = {
    all: work, handoff: work.filter(row => row.kind === 'handoff'), action: work.filter(row => row.action),
    ready: workers.filter(w => canAssign(w) || (managed(w) && ['local','ready'].includes(w.readiness))),
    tree: sessionTree(board, matches),
  };
  // Names need not be unique. Without a device ID even two identical offers
  // stay separate. Multiple services never add up the same host's memory.
  const devices = new Map();
  const deviceKey = w => w.local ? 'self' : w.device_id || 'offer/' + w.id;
  for (const worker of filter === 'ready' ? options.ready : workers) {
    const id = deviceKey(worker);
    if (!devices.has(id)) devices.set(id, { id, name: worker.device, local: worker.local, offers: [] });
    devices.get(id).offers.push(worker);
  }
  // A service on the same PC can carry a newer sample even if a search
  // narrowed the results to one account.
  for (const worker of board.workers) {
    const device = devices.get(deviceKey(worker));
    const gpu = worker.seat?.gpu;
    if (device && gpu && ['local', 'ready', 'busy'].includes(worker.readiness) &&
        (!device.gpu || Date.parse(gpu.sampled_at) > Date.parse(device.gpu.sampled_at))) device.gpu = gpu;
    if (device && worker.resources && ['local', 'ready', 'busy'].includes(worker.readiness) &&
        (!device.resources || Date.parse(worker.resources.sampled_at) > Date.parse(device.resources.sampled_at))) {
      device.resources = worker.resources;
      device.shortOf = worker.short_of;
    }
  }
  return { options, work: filter === 'ready' ? [] : options[filter], devices: [...devices.values()] };
}
