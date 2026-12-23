/* The agents the list of terminals knows, by their program: name and Iwato's
   own mark (one 24x24 path). The logos are their owners': Iwato ships none,
   and shows those the owner fetched (agent_logos.go) unchanged. */
(() => {
  'use strict';
  const agents = {
    claude: { name: 'Claude Code', path: 'M12 2l9 10-9 10-9-10z' },
    codex: { name: 'Codex', path: 'M6 3h12a3 3 0 0 1 3 3v12a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3V6a3 3 0 0 1 3-3zm3 6v6h6V9z' },
    agy: { name: 'Antigravity CLI', path: 'M15 2.5a10 10 0 1 0 6.5 13A9 9 0 0 1 15 2.5z' },
    grok: { name: 'Grok', path: 'M12 3l10.5 18h-21z' },
  };
  let logos = {};
  function setLogos(next) {
    logos = {};
    for (const id of Object.keys(agents)) if (/^data:image\/svg\+xml;base64,[A-Za-z0-9+/=]+$/.test(next?.[id] || '')) logos[id] = next[id];
  }
  const clean = (title) => title.replace(/^[^\p{L}\p{N}/~.]+/u, '').trim();
  // What follows the agent's own name in its title, null when it does not start with it.
  function rest(id, title) {
    const { name } = agents[id];
    if (!title.startsWith(name)) return null;
    if (title === name) return '';
    return title.slice(name.length).match(/^(?:\s*[·•|:]\s*|\s+[—–-]\s+)(.+)$/u)?.[1] ?? null;
  }
  // The daemon tells the program; an older one leaves only the title.
  function agentOf(program, title = '') {
    if (program) return Object.hasOwn(agents, program) ? program : '';
    return Object.keys(agents).find((id) => rest(id, clean(title)) !== null) || '';
  }
  // The title without the agent's name, unless that is all it has.
  const titleOf = (id, title) => id && rest(id, title) || title;

  function mark(id) {
    const node = document.createElement('span');
    node.className = 'agent-mark';
    node.dataset.agent = id;
    node.setAttribute('role', 'img');
    node.setAttribute('aria-label', agents[id].name);
    if (logos[id]) {
      const image = document.createElement('img');
      image.src = logos[id];
      image.alt = '';
      node.append(image);
      return node;
    }
    const ns = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(ns, 'svg');
    svg.setAttribute('viewBox', '0 0 24 24');
    const path = document.createElementNS(ns, 'path');
    path.setAttribute('d', agents[id].path);
    path.setAttribute('fill-rule', 'evenodd');
    svg.append(path);
    node.append(svg);
    return node;
  }
  window.IwatoAgents = Object.freeze({ agentOf, titleOf, mark, nameOf: (id) => agents[id]?.name || '', ids: Object.keys(agents), setLogos, logoOf: (id) => logos[id] || '' });
})();
