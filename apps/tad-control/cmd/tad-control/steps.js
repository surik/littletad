// SPDX-FileCopyrightText: 2026 Yury Gargay
// SPDX-License-Identifier: GPL-3.0-or-later

// The scenario editor: [data-steps] opens the scenario at that URL as the
// steps of a call, each with a form of its own, or as JSON. What a step can
// have is docs/scenario.md. What the forms do not know stays as it is.
// Part of the script in status.html, which has app, busy, so and show.
(function () {
  const $ = id => document.getElementById('st-' + id);
  const dlg = document.getElementById('steps'), addDlg = document.getElementById('addstep');
  const body = $('body'), text = $('text'), saveBtn = $('save');
  const PROMPTS = dlg.dataset.prompts.split(',');
  const DAYS = {mon: 'Mon', tue: 'Tue', wed: 'Wed', thu: 'Thu', fri: 'Fri', sat: 'Sat', sun: 'Sun'};
  const WORK = ['mon', 'tue', 'wed', 'thu', 'fri'];

  // what a step can be, in words, and what a new one starts with
  const KINDS = {
    message: ['Play a message', 'Plays a sound, then goes on', () => ({files: [], next: end()})],
    menu: ['Menu', 'The caller presses a key', () => ({options: [{keys: '1', next: end()}], attempts: 5, exhausted: end()})],
    record: ['Take a message', 'The answering machine: a greeting, a tone, the message', () => ({prompt: {files: ['greeting.wav']}, mailbox: 'main', next: end()})],
    dial: ['Call someone', 'Connects the caller to a phone', () => ({uri: '', timeout_s: 20, failed: end()})],
    hours: ['Opening hours', 'One way when you are open, another when closed', () => ({timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC', week: Object.fromEntries(WORK.map(d => [d, ['09:00-18:00']])), open: end(), closed: end()})],
    input: ['Ask for a PIN', 'The caller types a number', () => ({prompt: {files: ['enter_pin.wav']}, digits: 4, next: end(), invalid: {files: ['pin_wrong.wav']}, attempts: 3, exhausted: end()})],
    room: ['Conference room', 'The caller joins the others in it', () => ({...byPIN(), announce: ['joined.wav']})],
    answer: ['Ring first', 'Lets the phones at home ring before it answers', () => ({ring_s: 5, next: end()})],
    tone: ['Tone', 'Ringing or busy', () => ({tone: 'ringback', s: 5, next: end()})],
    wait: ['Wait', 'Some seconds of nothing', () => ({s: 2, next: end()})],
    transfer: ['Transfer', 'Hands the call over and is out of it', () => ({uri: ''})],
    hangup: ['Hang up', 'Ends the call, or refuses it with a code', () => ({code: 486})],
  };

  // a room is the one of the PIN, or always the same: what each has of its own
  const byPIN = () => ({by_pin: true, prompt: {files: ['enter_pin.wav']}, invalid: {files: ['pin_wrong.wav']}, attempts: 3, exhausted: end()});
  const PIN_ONLY = ['by_pin', 'rooms', 'prompt', 'invalid', 'attempts', 'exhausted', 'silence'], OPEN_ONLY = ['room', 'role', 'max_participants'];
  const how = b => !b.by_pin ? 'open' : b.rooms ? 'some' : 'any';      // which room a step leads to
  const rooms = () => [...app.querySelectorAll('[data-roomid]')].map(r => [r.dataset.roomid, r.dataset.title]);
  const roomName = id => rooms().find(r => r[0] === id)?.[1] || id;

  // the fields of each: [where, form, label, more]; min, max: what a node takes
  const POSITIVE = {min: 1, max: 600};
  const collect = (key, keys) => [
    ['invalid.files', 'files', 'Wrong ' + key, {more: 1}],
    ['invalid.next', 'to', 'Wrong ' + key + ', then', {more: 1, none: 'asks again'}],
    ['attempts', 'num', 'Wrong ' + keys + ', at most', {more: 1, max: 100}],
    ['exhausted', 'to', 'After that many', {more: 1}],
    ['silence', 'silence', 'No key', {more: 1}],
  ];
  const FIELDS = {
    answer: [['ring_s', 'sec', 'Rings for', {max: 60}], ['next', 'to', 'Then']],
    message: [['files', 'files', 'Plays'], ['loop', 'check', 'Again and again, until they hang up'], ['next', 'to', 'Then']],
    menu: [['prompt.files', 'files', 'Plays'], ['prompt.loop', 'check', 'Again and again, until a key is pressed'],
      ['options', 'keys', 'Keys'], ...collect('key', 'keys')],
    input: [['prompt.files', 'files', 'Plays'], ['prompt.loop', 'check', 'Again and again, until a key is pressed'],
      ['digits', 'num', 'Digits', {min: 1, max: 32}], ['accept', 'list', 'Right PINs'], ['next', 'to', 'Then'], ...collect('PIN', 'PINs')],
    record: [['prompt.files', 'files', 'Greeting'], ['mailbox', 'text', 'Mailbox'], ['next', 'to', 'Then'],
      ['empty', 'to', 'Nobody spoke', {more: 1}], ['full', 'to', 'Mailbox full', {more: 1}],
      ['max_s', 'sec', 'At most', {more: 1, eg: 120, ...POSITIVE}], ['silence_s', 'sec', 'Ends after silence of', {more: 1, eg: 5, max: 60}]],
    dial: [['uri', 'uri', 'Calls'], ['timeout_s', 'sec', 'Rings for', {eg: 60, ...POSITIVE}], ['failed', 'to', 'No answer, busy'],
      ['play_to_callee', 'files', 'Tells them first', {more: 1}]],
    hours: [['week', 'week', 'Open'], ['open', 'to', 'When open'], ['closed', 'to', 'When closed'],
      ['holidays', 'dates', 'Holidays'], ['holiday', 'to', 'On a holiday', {none: 'as when closed'}], ['timezone', 'text', 'Time zone', {more: 1}]],
    room: [['by_pin', 'how', 'Joins'], ['rooms', 'rooms', 'Rooms'], ['room', 'room', 'Room'], ['prompt.files', 'files', 'Asks for the PIN with'], ['invalid.files', 'files', 'Wrong PIN plays'],
      ['attempts', 'num', 'Tries', {min: 1, max: 100, eg: 3}], ['exhausted', 'to', 'After the last try'], ['announce', 'files', 'Plays before joining'], ['full', 'to', 'Room is full'],
      ['silence', 'silence', 'No key', {more: 1}], ['role', 'role', 'The caller', {more: 1}]],
    tone: [['tone', 'tone', 'Tone'], ['s', 'sec', 'For', {max: 3600}], ['next', 'to', 'Then'], ['any_key', 'to', 'Any key', {more: 1, none: 'plays on'}]],
    wait: [['s', 'sec', 'For', {min: 1, max: 3600}], ['next', 'to', 'Then']],
    transfer: [['uri', 'uri', 'To']],
    hangup: [['code', 'num', 'Code, if nothing has answered', {min: 400, max: 699, eg: 486}]],
  };
  const fieldsOf = b => (FIELDS[b.type] || []).filter(f => !(f[0] === 'digits' && (b.mask || b.until))
    && !(b.type === 'room' && f[0] !== 'by_pin' && ({any: ['rooms', ...OPEN_ONLY], some: OPEN_ONLY, open: PIN_ONLY})[how(b)].includes(f[0].split('.')[0])));

  let url = '', readOnly = '', note = '', view = 'steps', open = '', more = false, turn = 0;
  let doc = null, was = '';                 // the scenario, and the file as it was opened
  let base = {text: '', key: ''};           // text as written by hand, and the document it is
  const other = new WeakMap();              // a room step -> its fields for the other way
  let sounds = {}, pending = null;          // name -> own; the field a new sound is for

  const esc = s => String(s ?? '').replace(/[&<>"]/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;'}[c]));
  const get = (o, path) => path.split('.').reduce((x, k) => x?.[k], o);
  const list = v => Array.isArray(v) ? v : [];
  const step = id => typeof id === 'string' && Object.hasOwn(doc.blocks, id) ? doc.blocks[id] : undefined;
  const label = id => step(id)?.name || KINDS[step(id)?.type]?.[0] || id;

  // set puts a value, or takes the field out: also what is empty without it
  function set(b, path, v) {
    const [a, k] = path.split('.');
    if (Array.isArray(v) && !v.length && path !== 'files') v = undefined;
    const none = v === undefined || v === '' || v === false;
    if (!k) { if (none) delete b[a]; else b[a] = v; return; }
    if (!none) { (b[a] ??= {})[k] = v; return; }
    if (!b[a]) return;
    delete b[a][k];
    if (!Object.keys(b[a]).length || path === 'prompt.files') delete b[a];
  }

  // a step that only hangs up is shown as that, not as a step
  const plainEnd = id => id === undefined || (step(id)?.type === 'hangup' && !step(id).code);
  function end() {
    const have = Object.keys(doc.blocks).find(plainEnd);
    if (have) return have;
    let id = 'end', n = 1;
    while (step(id)) id = 'end' + ++n;
    doc.blocks[id] = {type: 'hangup'};
    return id;
  }

  // the ways out of a step: [label, where to]
  function exits(b) {
    const out = [];
    for (const [path, form, name] of fieldsOf(b)) {
      if (form === 'to' && get(b, path) !== undefined) out.push([name, get(b, path)]);
      if (form === 'keys') list(b.options).forEach(o => out.push(['Key ' + o.keys, o.next]));
      if (form === 'silence' && b.silence?.next !== undefined) out.push([name, b.silence.next]);
    }
    return out;
  }
  // the steps in the order a call meets them, and those it does not
  function order() {
    const seen = new Set(), walk = id => {
      if (!step(id) || seen.has(id)) return;
      seen.add(id);
      exits(step(id)).forEach(e => walk(e[1]));
    };
    walk(doc.start);
    return [[...seen], Object.keys(doc.blocks).filter(id => !seen.has(id))];
  }

  // "9-12, 13:00-17:30" as a node has it; what cannot be read stays
  function spans(s) {
    return s.split(',').map(x => x.trim()).filter(Boolean).map(x => {
      const m = /^(\d{1,2})(?::(\d\d))?\s*[-–]\s*(\d{1,2})(?::(\d\d))?$/.exec(x);
      return m ? `${m[1].padStart(2, 0)}:${m[2] || '00'}-${m[3].padStart(2, 0)}:${m[4] || '00'}` : x;
    });
  }
  const TIME = '([01]\\d|2[0-3]):[0-5]\\d', SPAN = new RegExp(`^${TIME}-(${TIME}|24:00)$`);
  const spanOK = s => SPAN.test(s) && s.slice(0, 5) < s.slice(6);
  // 25.12. and 26.3.2027, as they are written in Germany, too
  const date = s => s.replace(/^(\d{1,2})\.(\d{1,2})\.(\d{4})?$/, (_, d, m, y) => `${y ? y + '-' : ''}${m.padStart(2, 0)}-${d.padStart(2, 0)}`);
  function dateOK(s) {
    const m = /^(?:(\d{4})-)?(\d\d)-(\d\d)$/.exec(s);
    if (!m) return false;
    const d = new Date(Date.UTC(m[1] || 2028, m[2] - 1, m[3]));
    return d.getUTCMonth() === m[2] - 1 && d.getUTCDate() === +m[3];
  }
  function zoneOK(z) {
    try { return !!Intl.DateTimeFormat('en', {timeZone: z || '-'}); } catch { return false; }
  }

  // what a node would refuse, in words: [step, problem]
  function problems() {
    const out = [];
    for (const [id, b] of Object.entries(doc.blocks)) {
      const say = t => out.push([id, t]);
      for (const [name, to] of exits(b)) if (!step(to)) say(`${name}: choose where to go, the step is gone`);
      for (const [path, form, name, o = {}] of fieldsOf(b)) {
        const v = get(b, path), {min = 0, max = 3600} = o;
        if ((form === 'num' || form === 'sec') && (v === undefined ? ['digits', 's'].includes(path) && min : !Number.isInteger(v) || v < min || v > max)) say(`${name}: a whole number, ${min} to ${max}`);
      }
      switch (b.type) {
      case 'message': if (!list(b.files).length) say('Plays: choose a sound'); break;
      case 'dial': case 'transfer': if (!/^sips?:[^\s@]+(@\S+)?$/i.test(b.uri || '')) say('The address: as sip:**73@192.168.2.1'); break;
      case 'room': if (how(b) === 'open' ? !b.room : b.rooms && !list(b.rooms).length) say('Room: choose one'); break;
      case 'record': if (b.mailbox && !/^[\w-]{1,31}$/.test(b.mailbox)) say('Mailbox: letters without accents, digits, - and _'); break;
      case 'tone': if (b.s && b.next === undefined) say('Then: choose where to go'); break;
      case 'menu': {
        const keys = list(b.options).map(k => k.keys);
        if (!keys.length) say('Keys: at least one');
        if (keys.some(k => !/^(?=.)[\dA-D*#?]*%?$/.test(k)) || new Set(keys).size < keys.length) say('Keys: digits, * or #, each once');
        break;
      }
      case 'input':
        if (list(b.accept).some(p => !/^[\dA-D*#]+$/.test(p) || (b.digits && p.length !== b.digits))) say(b.digits ? `Right PINs: ${b.digits} digits each` : 'Right PINs: digits');
        if (list(b.accept).length > 32) say('Right PINs: 32 at most');
        break;
      case 'hours':
        for (const [d, s] of Object.entries(b.week || {})) if (!list(s).every(spanOK) || s.length > 8) say(`${DAYS[d] || d}: as 09:00-12:00, 13:00-18:00`);
        for (const d of list(b.holidays)) if (!dateOK(d)) say(`Holidays: ${d} is not a date, as 12-25 or 2027-03-26`);
        if (list(b.holidays).length > 64) say('Holidays: 64 at most');
        if (!zoneOK(b.timezone)) say('Time zone: as Europe/Berlin');
        break;
      }
    }
    return out;
  }

  // JSON as people write it: what is short is on one line
  function pretty(v, pad = '') {
    if (!v || typeof v !== 'object') return JSON.stringify(v);
    const [a, z] = Array.isArray(v) ? '[]' : '{}', inner = pad + '  ';
    const all = Array.isArray(v) ? v.map(x => pretty(x, inner)) : Object.entries(v).map(([k, x]) => JSON.stringify(k) + ': ' + pretty(x, inner));
    const line = a + all.join(', ') + z;
    return !all.length || (pad && line.length + pad.length < 96 && !line.includes('\n')) ? line : `${a}\n${all.map(x => inner + x).join(',\n')}\n${pad}${z}`;
  }
  const written = () => JSON.stringify(doc) === base.key ? base.text : pretty(doc) + '\n';
  const dirty = () => doc ? (view === 'json' ? text.value : written()) !== was : false;

  /* ---- the steps as cards ---- */

  const chip = to => plainEnd(to) ? '<span class="to end">Hang up</span>'
    : step(to) ? `<button type="button" class="to" data-go="${esc(to)}">${esc(label(to))}</button>` : '<span class="to none">choose a step</span>';
  const row = (name, v, to = '', key) => `<div class="row"><span class="l${key ? ' k' : ''}">${name}</span><span class="v">${v}</span>${to}</div>`;
  function weekWords(w) {
    const out = [];
    for (const [d, name] of Object.entries(DAYS)) {
      const h = list(w?.[d]).join(', ').replaceAll('-', '–'), last = out.at(-1);
      if (last?.h === h) last.to = name; else out.push({h, from: name, to: name});
    }
    return out.filter(r => r.h).map(r => `${r.from}${r.to !== r.from ? '–' + r.to : ''} ${r.h}`).join('; ') || 'never';
  }
  function rows(b) {
    if (!FIELDS[b.type]) return row('Type', esc(b.type) + ', only as JSON');
    const known = ['type', 'name', 'ui', ...fieldsOf(b).map(f => f[0].split('.')[0])];
    const rest = Object.keys(b).filter(k => !known.includes(k));
    return fieldsOf(b).map(([path, form, name, o = {}]) => {
      const v = get(b, path);
      if (form === 'to') return v === undefined && (o.none || o.more || (b.type === 'message' && b.loop)) ? '' : row(name, '', chip(v));
      if (form === 'keys') return list(b.options).map(k => row(`<span class="key">${esc(k.keys)}</span>`, '', chip(k.next), 1)).join('');
      if (v === undefined || v === false || (Array.isArray(v) && !v.length)) return '';
      switch (form) {
      case 'how': return row(name, how(b) === 'any' ? 'the room whose PIN they type, any' : 'the room whose PIN they type, one of these');
      case 'room': return row(name, esc(roomName(v)));
      case 'rooms': return row(name, list(v).map(id => esc(roomName(id))).join(', '));
      case 'files': return row(name, list(v).map(esc).join(', '));
      case 'week': return row(name, esc(weekWords(v)));
      case 'dates': return row(name, v.length + (v.length === 1 ? ' day' : ' days'));
      case 'silence': return row(`${name} for ${esc(v.s)} s`, '', chip(v.next));
      case 'list': return row(name, v.length + ' set');
      case 'sec': return row(name, esc(v) + ' s');
      case 'check': return row('', name.toLowerCase());
      case 'role': return row(name, v === 'listener' ? 'only hears' : 'speaks and hears');
      case 'tone': return row(name, typeof v === 'string' ? esc(v) : 'one of your own');
      default: return row(name, esc(v));
      }
    }).join('') + (rest.length ? row('Also set', esc(rest.join(', ')) + ' <span class="muted">(as JSON)</span>') : '');
  }

  /* ---- the form of a step ---- */

  function choices(to, none) {
    const opt = (v, t, on) => `<option value="${esc(v)}"${on ? ' selected' : ''}>${esc(t)}</option>`;
    return (none ? opt('', none, to === undefined) : '') + (to !== undefined && !step(to) ? opt('?', 'choose a step', true) : '')
      + order().flat().filter(id => !plainEnd(id)).map(id => opt('=' + id, label(id), id === to)).join('')
      + opt('-', 'Hang up', plainEnd(to) && !(none && to === undefined)) + opt('+', 'New step…');
  }
  function soundRows(v, path, name) {
    const files = list(v).length ? v : [''];
    return `<div class="f">${name}${files.map((f, i) => `<div class="line"><select data-file="${path}" data-i="${i}" aria-label="${name}"><option value="">nothing</option>${
      [...new Set([...Object.keys(sounds), ...PROMPTS, ...(f ? [f] : [])])].sort().map(s => `<option value="${esc(s)}"${s === f ? ' selected' : ''}>${esc(s)}${sounds[s] ? ' (yours)' : ''}</option>`).join('')}</select>${
      sounds[f] ? `<button type="button" data-hear="${esc(f)}">Play</button>` : ''}${
      app.querySelector('#sounds [data-sound=""]') ? `<button type="button" data-sound="" data-for="${path}" data-i="${i}">New…</button>` : ''}</div>`).join('')}</div>`;
  }
  function field(b, [path, form, name, o = {}]) {
    const v = get(b, path), wrap = (x, hint = '') => `<label>${name}${hint}${x}</label>`;
    const plain = 'autocomplete="off" autocapitalize="off" spellcheck="false"';
    switch (form) {
    case 'how': return `<fieldset class="how" aria-label="Which room">${[
      ['any', 'Any room, by its PIN', 'One number for all rooms: the PIN the caller types decides which.'],
      ['some', 'Only some rooms, by their PINs', 'You choose the rooms here. The PINs of the others do not work.'],
      ['open', 'One room, without a PIN', 'Callers join the room you choose here and are asked for nothing. Anyone who knows the number can get in.'],
    ].map(([x, t, hint]) => `<label><input type="radio" name="how" data-how value="${x}"${x === how(b) ? ' checked' : ''}><span>${t}<small>${hint}</small></span></label>`).join('')}</fieldset>`;
    case 'room': {
      const all = rooms();
      if (v && !all.some(r => r[0] === v)) all.push([v, v]);
      return wrap(`<select data-text="${path}">${v ? '' : '<option value="">choose a room</option>'}${all.map(([id, t]) => `<option value="${esc(id)}"${id === v ? ' selected' : ''}>${esc(t)}</option>`).join('')}</select>`)
        + (all.length ? '' : '<p class="muted small">There is none yet: add one on the tab Rooms.</p>');
    }
    case 'rooms': {
      const all = rooms();
      for (const id of list(v)) if (!all.some(r => r[0] === id)) all.push([id, id]);
      return `<fieldset class="some" aria-label="${name}">${all.map(([id, t]) => `<label class="check"><input type="checkbox" data-in="${esc(id)}"${list(v).includes(id) ? ' checked' : ''}><span>${esc(t)}</span></label>`).join('')
        || '<p class="muted small">There is none yet: add one on the tab Rooms.</p>'}</fieldset>`;
    }
    case 'files': return soundRows(v, path, name);
    case 'to': return wrap(`<select data-to="${path}">${choices(v, o.none)}</select>`);
    case 'num': case 'sec': return wrap(`<input data-num="${path}" type="number" inputmode="numeric" min="${o.min || 0}" max="${o.max}" placeholder="${o.eg || ''}" value="${esc(v)}">`, form === 'sec' ? ', seconds' : '');
    case 'check': return path === 'prompt.loop' && !b.prompt ? '' : `<label class="check"><input type="checkbox" data-check="${path}"${v ? ' checked' : ''}>${name}</label>`;
    case 'list': return wrap(`<input data-list="${path}" inputmode="numeric" ${plain} value="${esc(list(v).join(', '))}">`, ', with commas; empty: any number');
    case 'dates': return wrap(`<textarea data-dates="${path}" rows="4" ${plain}>${esc(list(v).join('\n'))}</textarea>`, ', one in each line: 12-25 every year, 2027-03-26 once');
    case 'role': return wrap(`<select data-text="${path}"><option value="">speaks and hears</option><option value="listener"${v === 'listener' ? ' selected' : ''}>only hears</option></select>`);
    case 'tone': return wrap(typeof v === 'object' ? '<input disabled value="one of your own, change it as JSON">' : `<select data-text="${path}">${['ringback', 'busy', 'congestion'].map(x => `<option${x === v ? ' selected' : ''}>${x}</option>`).join('')}</select>`);
    case 'uri': return wrap(`<input data-text="${path}" ${plain} inputmode="email" placeholder="sip:**73@192.168.2.1" value="${esc(v)}">`) + '<p class="muted small">A node calls only what its dial_allow allows (Nodes, Config).</p>';
    case 'week': return `<div class="f">Open, as 9-12, 13:00-18:00; empty: closed${Object.entries(DAYS).map(([d, n]) => `<div class="line"><span class="day">${n}</span><input data-day="${d}" aria-label="${n}" placeholder="closed" ${plain} value="${esc(list(v?.[d]).join(', '))}"></div>`).join('')}<div class="line"><button type="button" data-same>Monday’s for Tue–Fri</button></div></div>`;
    case 'keys': return `<div class="f">The caller presses${list(v).map((k, i) => `<div class="line"><input class="k" data-key="${i}" aria-label="Key" maxlength="32" ${plain} value="${esc(k.keys)}"><select data-option="${i}" aria-label="Then">${choices(k.next)}</select><button type="button" data-unkey="${i}" aria-label="Remove the key ${esc(k.keys)}">✕</button></div>`).join('')}<div class="line"><button type="button" data-morekeys>Add a key</button></div></div>`;
    case 'silence': return `<div class="grid"><label>No key for, seconds<input data-num="silence.s" type="number" inputmode="numeric" min="1" max="3600" placeholder="waits" value="${esc(v?.s)}"></label>${v ? `<label>Then<select data-to="silence.next">${choices(v.next)}</select></label>` : ''}</div>`;
    default: return wrap(`<input data-text="${path}" ${plain} value="${esc(v)}">`);
    }
  }
  function form(id, b) {
    const main = fieldsOf(b).filter(f => !f[3]?.more), rest = fieldsOf(b).filter(f => f[3]?.more);
    const ways = Object.values(doc.blocks).reduce((n, x) => n + exits(x).filter(e => e[1] === id).length, 0);
    return `<form novalidate><label>Name<input data-text="name" maxlength="60" autocomplete="off" placeholder="${esc(KINDS[b.type]?.[0])}" value="${esc(b.name)}"></label>
      ${main.map(f => field(b, f)).join('')}${rest.length ? `<details${more ? ' open' : ''}><summary>More</summary>${rest.map(f => field(b, f)).join('')}</details>` : ''}
      <div class="btns">${id === doc.start ? '<span class="muted small">Every call begins here</span>'
        : `<button type="button" class="danger" data-del>Delete</button><button type="button" data-first>Begin calls here</button><span class="muted small">${ways ? ways + (ways === 1 ? ' way leads' : ' ways lead') + ' here' : ''}</span>`}
      <span class="sp"></span><button type="submit" class="primary">Done</button></div><p class="err" role="alert"></p></form>`;
  }

  const card = (id, bad) => {
    const b = step(id), on = id === open;
    return `<article class="step${!on && bad.some(p => p[0] === id) ? ' bad' : ''}" data-step="${esc(id)}"><header><b>${esc(label(id))}</b>${
      b.name && KINDS[b.type] && b.name !== KINDS[b.type][0] ? `<span class="tag">${KINDS[b.type][0]}</span>` : ''}${
      on || readOnly || !FIELDS[b.type] ? '' : `<button type="button" data-open="${esc(id)}">Edit</button>`}</header>${on ? form(id, b) : `<div class="rows">${rows(b)}</div>`}</article>`;
  };

  // the bar: it stays while the steps are drawn anew
  function bar(bad = view === 'steps' ? problems() : []) {
    saveBtn.hidden = !!readOnly;
    saveBtn.disabled = !dirty() || bad.length > 0;
    $('view').textContent = view === 'steps' ? 'JSON' : 'Steps';
    $('note').textContent = readOnly ? 'View only: ' + readOnly
      : dirty() ? 'Changed, not saved yet: callers still get the old one.' : note + ' A change is for the next call; calls that are on are not cut off.';
  }
  function say(t) { $('err').textContent = t || ''; $('err').hidden = !t; }

  function draw() {
    if (!doc) return;
    body.hidden = view !== 'steps';
    text.hidden = view === 'steps';
    $('name').hidden = view !== 'steps';
    const bad = view === 'steps' ? problems() : [];
    bar(bad);
    if (view !== 'steps') return;
    const y = dlg.scrollTop, [on, off] = order(), rest = off.filter(id => !plainEnd(id)), others = bad.filter(p => p[0] !== open);
    const at = document.activeElement, field = body.contains(at) && at.form ? [...at.form.elements].indexOf(at) : -1;
    if (document.activeElement !== $('name')) $('name').value = doc.name || '';
    body.innerHTML = (others.length ? `<ul class="problems">${others.map(([id, t]) => `<li><button type="button" data-open="${esc(id)}">${esc(label(id))}</button>: ${esc(t)}</li>`).join('')}</ul>` : '')
      + on.filter(id => !plainEnd(id) || id === doc.start).map(id => card(id, bad)).join('') + (readOnly ? '' : '<button type="button" data-new>Add a step…</button>')
      + (rest.length ? `<h4>Nothing leads here yet</h4>${rest.map(id => card(id, bad)).join('')}` : '');
    dlg.scrollTop = y;
    if (field >= 0) body.querySelector('form')?.elements[field]?.focus({preventScroll: true});
  }
  function formSay() {
    const p = body.querySelector('form .err'), bad = problems().find(x => x[0] === open);
    if (p) p.textContent = bad ? bad[1] : '';
    return !bad;
  }
  function go(id) {
    const e = [...body.querySelectorAll('[data-step]')].find(x => x.dataset.step === id);
    if (!e) return;
    e.scrollIntoView({block: 'start'});
    e.classList.add('flash');
    setTimeout(() => e.classList.remove('flash'), 1200);
  }

  function take(t) {                        // the JSON as steps
    const d = JSON.parse(t), object = v => v && typeof v === 'object' && !Array.isArray(v);
    if (!object(d) || !object(d.blocks) || !Object.values(d.blocks).every(object)) throw new Error('Not a scenario: it has no blocks');
    doc = d;
    if (!step(d.start)) throw new Error('start: no such block');
    base = {text: t, key: JSON.stringify(d)};
  }
  function showAs(v) {
    say('');
    if (v === 'json') { text.value = written(); view = v; }
    else {
      const old = doc;
      try { take(text.value); view = v; problems(); draw(); }
      catch (err) { doc = old; view = 'json'; say(err instanceof SyntaxError ? 'Not JSON: ' + err.message : err.message); }
    }
    open = '';
    draw();
  }

  /* ---- what the buttons do ---- */

  let place = null;                         // puts the new step where it was asked for
  function add(put) { place = put; addDlg.showModal(); }
  $('kinds').innerHTML = Object.entries(KINDS).map(([k, [n, t]]) => `<button type="button" data-kind="${k}">${n}<small>${t}</small></button>`).join('');
  $('kinds').addEventListener('click', e => {
    const kind = e.target.closest('[data-kind]')?.dataset.kind;
    if (!kind) return;
    let n = 1, id = kind;
    while (step(id)) id = kind + ++n;
    const b = {type: kind, ...KINDS[kind][2]()};
    const same = Object.values(doc.blocks).filter(x => (x.name || KINDS[x.type]?.[0] || '').startsWith(KINDS[kind][0])).length;
    if (same && kind !== 'hangup') b.name = `${KINDS[kind][0]} ${same + 1}`;
    doc.blocks[id] = b;
    place?.(id);
    place = null;
    open = id;
    addDlg.close();
    draw();
    go(id);
  });
  addDlg.addEventListener('close', () => { place = null; draw(); });
  $('addclose').addEventListener('click', () => addDlg.close());

  body.addEventListener('submit', e => {
    e.preventDefault();
    if (!formSay()) return;
    const id = open;
    open = '';
    draw();
    go(id);
  });
  body.addEventListener('toggle', e => { if (e.target.matches('details')) more = e.target.open; }, true);
  body.addEventListener('click', e => {
    const x = e.target.closest('button'), b = step(open);
    if (!x) return;
    const d = x.dataset;
    if (d.open) { open = d.open; draw(); go(open); }
    else if (d.go) go(d.go);
    else if ('new' in d) add(null);
    else if ('del' in d) {
      if (!confirm(`Delete the step ${label(open)}?`)) return;
      delete doc.blocks[open];
      open = '';
      draw();
    }
    else if ('first' in d) { doc.start = open; draw(); go(open); }
    else if (d.unkey) { b.options.splice(+d.unkey, 1); draw(); formSay(); }
    else if ('morekeys' in d) {
      b.options = list(b.options);
      b.options.push({keys: [...'1234567890*#'].find(k => !b.options.some(o => o.keys === k)) || '', next: end()});
      draw();
    }
    else if ('same' in d) { for (const t of WORK) if (list(b.week?.mon).length) b.week[t] = [...b.week.mon]; else if (b.week) delete b.week[t]; draw(); formSay(); }
    else if (d.for) pending = {id: open, path: d.for, i: +d.i};      // [data-sound] opens the dialog for a sound
    else if (d.hear) hear(d.hear);
  });

  function file(b, path, i, name) {
    const files = [...list(get(b, path))];
    files[i] = name;
    set(b, path, files.filter(Boolean));
  }
  // fields that are typed in: the steps are not drawn anew under one's hands
  body.addEventListener('input', e => {
    const x = e.target, d = x.dataset, b = step(open), v = x.value.trim();
    if (!b) return;
    if (d.key) b.options[+d.key].keys = v;
    else if (d.num) {
      set(b, d.num, v === '' && !x.validity.badInput ? undefined : v === '' ? NaN : +v);
      if (d.num === 'attempts' && !b.attempts) delete b.exhausted;     // a node wants both
      if (d.num === 'silence.s') { if (v === '') delete b.silence; else b.silence.next ??= end(); }
    }
    else if (d.list) set(b, d.list, v.split(/[\s,]+/).filter(Boolean));
    else if (d.dates) set(b, d.dates, v.split(/[\s,]+/).filter(Boolean).map(date));
    else if (d.day) { b.week ??= {}; if (v) b.week[d.day] = spans(v); else delete b.week[d.day]; }
    else if (d.text && x.tagName === 'INPUT') { if (d.text === 'uri') b.uri = v; else set(b, d.text, v); }
    else return;
    body.querySelector('form .err').textContent = '';
    bar();
  });
  body.addEventListener('change', e => {
    const x = e.target, d = x.dataset, b = step(open), v = x.value;
    if (!b) return;
    if (d.to || d.option) {
      const put = id => {
        if (d.option) { b.options[+d.option].next = id; return; }
        set(b, d.to, id);
        if (d.to === 'exhausted') b.attempts ||= 3;
      };
      if (v === '+') { add(put); return; }
      if (v !== '?') put(v === '-' ? end() : v === '' ? undefined : v.slice(1));
      draw();
    }
    else if ('how' in d) {                  // what the other way had comes back with it
      const had = other.get(b) || {}, kept = {...had}, first = rooms().slice(0, 1).map(r => r[0]);
      const gone = !b.by_pin === (v === 'open') ? [] : b.by_pin ? PIN_ONLY : OPEN_ONLY;
      for (const k of gone) if (k in b) { kept[k] = b[k]; delete b[k]; }
      if (gone.length) for (const k of b.by_pin || v !== 'open' ? PIN_ONLY : OPEN_ONLY) if (k in had) b[k] = had[k];
      if (v !== 'open' && !b.by_pin) Object.assign(b, byPIN());
      if (b.rooms) kept.rooms = b.rooms;
      if (v === 'some') b.rooms = kept.rooms || (kept.room ? [kept.room] : first); else delete b.rooms;
      if (v === 'open') b.room ||= first[0] || '';
      other.set(b, kept);
      draw();
    }
    else if (d.file) { file(b, d.file, +d.i, v); draw(); }
    else if ('in' in d) { b.rooms = x.checked ? [...list(b.rooms), d.in] : list(b.rooms).filter(r => r !== d.in); bar(); }
    else if (d.check) { set(b, d.check, x.checked); bar(); }
    else if (d.text && x.tagName === 'SELECT') { set(b, d.text, v); bar(); }
    else if (d.num === 'silence.s') draw();
    formSay();
  });

  // a sound recorded or spoken here is the one the step plays
  so.addEventListener('close', () => {
    const p = pending, name = so.returnValue;
    pending = null;
    if (!p || !name || !dlg.open || !step(p.id)) return;
    sounds[name] = true;
    file(step(p.id), p.path, p.i, name);
    draw();
    formSay();
  });
  const player = new Audio();
  function hear(name) {
    const src = '/api/sound?name=' + encodeURIComponent(name), on = !player.paused && player.dataset.name === name;
    player.pause();
    if (on) return;
    player.dataset.name = name;
    player.src = src + '&t=' + Date.now();              // it may have been replaced
    player.play().catch(err => { if (err.name !== 'AbortError') say('this cannot be played'); });
  }

  $('name').addEventListener('input', () => { set(doc, 'name', $('name').value.trim()); bar(); });
  text.addEventListener('input', () => { say(''); bar(); });
  $('view').addEventListener('click', () => { if (doc || view === 'json') showAs(view === 'steps' ? 'json' : 'steps'); });

  document.addEventListener('click', e => {
    const a = e.target.closest('[data-steps]');
    if (!a) return;
    e.preventDefault();
    const t = ++turn;
    url = a.dataset.steps;
    note = a.dataset.note || '';
    doc = null;
    was = text.value = readOnly = open = '';
    view = 'steps';
    more = false;
    sounds = {};
    app.querySelectorAll('#sounds [data-own]').forEach(s => { sounds[s.dataset.own] = true; });
    app.querySelectorAll('#sounds td .mono').forEach(s => { sounds[s.textContent] ??= false; });
    $('name').value = '';
    $('note').textContent = 'loading…';
    body.textContent = '';
    text.hidden = saveBtn.disabled = true;
    say('');
    busy++;
    dlg.showModal();
    dlg.focus();                            // not in a field: a phone would open its keyboard
    dlg.scrollTop = 0;
    fetch(url, {cache: 'no-store'})
      .then(r => r.text().then(s => {
        if (t !== turn || !dlg.open) return;
        if (!r.ok) throw new Error(s.trim() || r.statusText);
        readOnly = (r.headers.get('X-Read-Only') || '').replace(/^read-only: /, '');
        text.readOnly = !!readOnly;
        $('name').readOnly = !!readOnly;
        was = text.value = s;
        doc = {blocks: {}};
        showAs('steps');
        $('name').value = doc.name || '';
      }))
      .catch(err => { if (t === turn) { $('note').textContent = ''; say(err.name === 'TypeError' ? 'request failed' : err.message); } });
  });

  const mayClose = () => !dirty() || confirm('Close without saving?');
  dlg.addEventListener('cancel', e => { if (e.target === dlg && !mayClose()) e.preventDefault(); });
  dlg.addEventListener('close', () => { turn++; player.pause(); busy--; refresh(); });
  $('close').addEventListener('click', () => { if (mayClose()) dlg.close(); });
  saveBtn.addEventListener('click', () => {
    const t = view === 'json' ? text.value : written();
    try { JSON.parse(t); } catch (err) { say('Not JSON: ' + err.message); return; }
    say('');
    saveBtn.disabled = true;
    fetch(url, {method: 'POST', body: t})
      .then(r => r.text().then(s => {
        if (!r.ok) { say(s.trim() || r.statusText); return; }
        dlg.close();
        show(s.trim());
      }))
      .catch(() => say('request failed'))
      .then(() => { if (dlg.open) bar(); });
  });
})();
