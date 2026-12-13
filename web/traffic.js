'use strict';

const collection = document.getElementById('collection-content');
const collectionPoll = document.getElementById('collection-poll');
const collectionAnnouncement = document.getElementById('collection-announcement');
const metrics = document.getElementById('metrics');
const nav = Array.from(document.querySelectorAll('.nav a'), link => ({
  link,
  section: document.getElementById(link.hash.slice(1)),
})).filter(item => item.section);

function syncNavigation() {
  if (!nav.length) return;
  let active = nav[0];
  for (const item of nav) {
    const offset = Number.parseFloat(getComputedStyle(item.section).scrollMarginTop) || 0;
    if (item.section.getBoundingClientRect().top <= offset + 4) active = item;
  }
  const page = document.scrollingElement;
  if (page && page.scrollTop > 0 && page.scrollTop + page.clientHeight >= page.scrollHeight - 2) {
    active = nav[nav.length - 1];
  }
  for (const {link} of nav) {
    if (link === active.link) link.setAttribute('aria-current', 'location');
    else link.removeAttribute('aria-current');
  }
}

let navFrame = 0;
function queueNavigation() {
  if (navFrame) return;
  navFrame = requestAnimationFrame(() => {
    navFrame = 0;
    syncNavigation();
  });
}

function openLinkedDetails() {
  const hash = window.location.hash;
  const record = hash === '#routes' || hash === '#sessions' ? document.getElementById(hash.slice(1)) : null;
  if (record) record.open = true;
  queueNavigation();
}

window.addEventListener('scroll', queueNavigation, {passive: true});
window.addEventListener('resize', queueNavigation);
window.addEventListener('hashchange', openLinkedDetails);
openLinkedDetails();

// Keep a normal form action as a no-JS fallback. Polling never touches this form.
const form = document.querySelector('#settings form');
if (form) {
  const editState = document.getElementById('editState');
  const groups = form.elements.namedItem('groups');
  const passwords = Array.from(form.querySelectorAll('input[type="password"]'));
  const baseline = editState.textContent;
  function updateEditState() {
    const dirty = groups.value !== groups.defaultValue || passwords.some(input => input.value.length > 0) ||
      Boolean(form.querySelector('input[type="checkbox"]:checked'));
    const message = dirty ? '有未保存的更改' : baseline;
    if (editState.textContent !== message) editState.textContent = message;
    editState.toggleAttribute('data-dirty', dirty);
  }
  form.addEventListener('input', updateEditState);
  form.addEventListener('change', updateEditState);
  window.addEventListener('pageshow', updateEditState);
  updateEditState();
  const button = form.querySelector('button[type=submit]');
  const saveError = document.getElementById('saveError');
  let saving = false;
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (saving) return;
    saving = true;
    button.disabled = true;
    saveError.hidden = true;
    editState.textContent = '正在保存配置…';
    try {
      const response = await fetch(form.action, {
        method: 'POST', mode: 'same-origin', cache: 'no-store',
        body: new URLSearchParams(new FormData(form)),
      });
      if (response.ok && response.redirected) {
        // Crossing a navigation boundary obtains the new form token and clears
        // the write-only inputs. Never retry a write automatically.
        const destination = new URL(response.url);
        destination.hash = passwords.length ? 'collection' : 'settings';
        history.replaceState(null, '', destination);
        window.location.reload();
        return;
      }
      const message = response.headers.get('Content-Type')?.startsWith('text/plain') ? (await response.text()).trim() : '';
      saveError.textContent = message && message.length <= 200 ? message : '未能保存，请核对配置后重试。';
    } catch {
      saveError.textContent = '未能确认保存结果。请先刷新查看配置，再决定是否重新提交。';
    }
    saveError.hidden = false;
    saving = false;
    button.disabled = false;
    updateEditState();
  });
}

// Roving tab stop: one Tab into the chart, then arrows or Home/End within it.
let selectedHour = null;
const chartBars = () => Array.from(metrics.querySelectorAll('.bar[data-hour]'));
const chartBar = event => event.target.closest('.bar[data-hour]');
function showHour(bar) {
  const readout = metrics.querySelector('#point');
  if (readout) readout.textContent = bar ? bar.dataset.point : '选择柱形查看请求量';
}
function setupChart() {
  const bars = chartBars();
  const selected = bars.find(bar => bar.dataset.hour === selectedHour);
  if (!selected) selectedHour = null;
  for (const bar of bars) {
    bar.tabIndex = bar === (selected || bars[0]) ? 0 : -1;
    bar.toggleAttribute('data-selected', bar === selected);
  }
  const hint = metrics.querySelector('[data-chart-keys]');
  if (hint) hint.hidden = false;
  showHour(selected);
}
function selectHour(bar) {
  selectedHour = bar.dataset.hour;
  setupChart();
}
if (metrics) {
  setupChart();
  metrics.addEventListener('focusin', event => {
    const bar = chartBar(event);
    if (bar) selectHour(bar);
  });
  metrics.addEventListener('click', event => {
    const bar = chartBar(event);
    if (bar) selectHour(bar);
  });
  metrics.addEventListener('pointerover', event => {
    const bar = chartBar(event);
    if (bar && event.pointerType !== 'touch') showHour(bar);
  });
  metrics.addEventListener('pointerout', event => {
    const bar = chartBar(event);
    if (bar && !event.relatedTarget?.closest?.('.bar[data-hour]')) {
      showHour(metrics.querySelector('.bar[data-selected]'));
    }
  });
  metrics.addEventListener('keydown', event => {
    const bar = chartBar(event);
    if (!bar || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const bars = chartBars();
    const index = bars.indexOf(bar);
    let next;
    switch (event.key) {
      case 'ArrowLeft': next = Math.max(0, index - 1); break;
      case 'ArrowRight': next = Math.min(bars.length - 1, index + 1); break;
      case 'Home': next = 0; break;
      case 'End': next = bars.length - 1; break;
      default: return;
    }
    event.preventDefault();
    bars[next].focus();
  });
}

function hasChildFocus(region) {
  return region !== document.activeElement && region.contains(document.activeElement);
}

function updatePollLabel(label, text, offline = false) {
  if (!label) return;
  if (label.textContent !== text) label.textContent = text;
  label.toggleAttribute('data-offline', offline);
  label.hidden = false;
}

async function getPartial(path, marker) {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 8000);
  try {
    const response = await fetch(path, {
      method: 'GET', cache: 'no-store', mode: 'same-origin', redirect: 'error', signal: controller.signal,
    });
    if (!response.ok) throw new Error('Partial unavailable');
    const next = document.createElement('template');
    next.innerHTML = await response.text();
    if (!next.content.querySelector(marker)) throw new Error('Unexpected partial');
    return next;
  } finally {
    clearTimeout(timeout);
  }
}

function collectionMeaning(board) {
  if (!board) return [];
  const title = board.querySelector('[data-collection-title]').textContent.trim();
  return [board.dataset.demo, board.dataset.state, title];
}

async function refreshCollection() {
  if (document.hidden || hasChildFocus(collection)) return;
  try {
    const next = await getPartial('/collection', '[data-collection-board]');
    if (document.hidden || hasChildFocus(collection)) return;
    const wasOffline = collectionPoll.hasAttribute('data-offline');
    let meaningfulChange = false;
    if (collection.innerHTML.trim() !== next.innerHTML.trim()) {
      const previous = collectionMeaning(collection.querySelector('[data-collection-board]'));
      const status = collectionMeaning(next.content.querySelector('[data-collection-board]'));
      collection.replaceChildren(next.content);
      meaningfulChange = status.some((value, index) => value !== previous[index]);
      if (meaningfulChange) {
        const mode = status[0] === 'true' ? '演示模式' : '实际采集';
        collectionAnnouncement.textContent = `${mode}：${status[2]}`;
      }
      queueNavigation();
    }
    updatePollLabel(collectionPoll, '约每 3 秒检查');
    if (wasOffline && !meaningfulChange) collectionAnnouncement.textContent = '采集状态已恢复更新。';
  } catch {
    if (!collectionPoll.hasAttribute('data-offline')) {
      collectionAnnouncement.textContent = '暂未刷新采集状态，页面保留上次显示的结果。';
    }
    updatePollLabel(collectionPoll, '刷新失败，显示上次结果', true);
  }
}

async function refreshMetrics() {
  if (document.hidden || hasChildFocus(metrics)) return;
  try {
    const next = await getPartial('/metrics', '#sync');
    if (document.hidden || hasChildFocus(metrics)) return;
    const expanded = Array.from(metrics.querySelectorAll('details[id][open]'), item => item.id);
    const positions = Array.from(metrics.querySelectorAll('[data-keep-scroll]'), item => [item.id, item.scrollLeft]);
    metrics.replaceChildren(next.content);
    for (const id of expanded) {
      const details = document.getElementById(id);
      if (details) details.open = true;
    }
    for (const [id, position] of positions) {
      const scroller = document.getElementById(id);
      if (scroller) scroller.scrollLeft = position;
    }
    setupChart();
    updatePollLabel(metrics.querySelector('[data-metrics-poll]'), '约每 15 秒检查');
    queueNavigation();
  } catch {
    updatePollLabel(metrics.querySelector('[data-metrics-poll]'), '刷新失败，显示上次统计', true);
  }
}

// Keep independent, non-overlapping read loops; configuration writes are never retried.
function poll(refresh, delay) {
  async function tick() {
    try {
      await refresh();
    } finally {
      setTimeout(tick, delay);
    }
  }
  setTimeout(tick, delay);
}

if (collection) {
  updatePollLabel(collectionPoll, '约每 3 秒检查');
  poll(refreshCollection, 3000);
}
if (metrics) {
  updatePollLabel(metrics.querySelector('[data-metrics-poll]'), '约每 15 秒检查');
  poll(refreshMetrics, 15000);
}
