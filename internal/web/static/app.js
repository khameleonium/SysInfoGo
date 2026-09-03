'use strict';

/* ------------------------------------------------------------------ *
 * SysInfoGo dashboard front-end.
 * No external dependencies: the line charts are drawn on a <canvas>
 * so the page works on an offline / air-gapped machine.
 * ------------------------------------------------------------------ */

// ---- i18n -----------------------------------------------------------
let DICT = {};
const T = (k) => (DICT && DICT[k]) || k;

function translateStaticDOM() {
    document.querySelectorAll('[data-i18n]').forEach((n) => {
        n.textContent = T(n.getAttribute('data-i18n'));
    });
}

// ---- tiny DOM helpers --------------------------------------------------
const $ = (sel, root = document) => root.querySelector(sel);

const esc = (s) =>
    String(s === undefined || s === null ? '' : s).replace(/[&<>"']/g, (c) => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[c]));

// Build an element from a tag, an attribute object and children.
function el(tag, attrs, ...kids) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
        if (v === false || v === null || v === undefined) continue;
        if (k === 'class') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k === 'html') node.innerHTML = v; // callers pass only escaped/static html
        else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2), v);
        else if (k === 'style' && typeof v === 'object') Object.assign(node.style, v);
        else node.setAttribute(k, v);
    }
    for (const kid of kids.flat()) {
        if (kid === null || kid === undefined || kid === false) continue;
        node.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
    }
    return node;
}

function kv(key, value, valueClass) {
    return el('div', { class: 'kv-pair' },
        el('span', { class: 'kv-key', text: key }),
        el('span', { class: 'kv-val ' + (valueClass || ''), text: value }));
}

function progress(pct, left, right) {
    pct = Math.max(0, Math.min(100, pct || 0));
    const cls = pct > 90 ? 'bg-danger' : pct > 75 ? 'bg-warn' : 'bg-accent';
    return el('div', {},
        el('div', { class: 'kv-pair', style: { fontSize: '0.8rem' } },
            el('span', { text: left }),
            el('span', { text: `${right ? right + '  ' : ''}(${pct.toFixed(1)}%)` })),
        el('div', { class: 'progress-container' },
            el('div', { class: 'progress-bar ' + cls, style: { width: pct + '%' } })));
}

function setCard(id, ...children) {
    const body = $('#content-' + id);
    if (!body) return;
    const card = $('#card-' + id);
    if (card) card.style.display = 'flex'; // cpu/memory share #card-cpuram
    body.replaceChildren(...children.flat().filter(Boolean));
}

// ---- formatting -----------------------------------------------------
function fmtGB(gb) {
    if (!gb) return '0';
    return gb < 1 ? (gb * 1024).toFixed(1) + ' MB' : gb.toFixed(2) + ' GB';
}
function fmtBytes(b) {
    if (!b) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(b) / Math.log(1024));
    return (b / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i];
}
const tempClass = (c) => (c > 80 ? 'color-danger' : c > 65 ? 'color-warn' : 'color-ok');

// ================================================================== //
//  History: real timestamps, no synthetic padding.                    //
// ================================================================== //
const MAX_POINTS = 120;
const history = {}; // key -> [{t: ms, v: number}]

function pushHistory(key, value, tMs) {
    const arr = history[key] || (history[key] = []);
    arr.push({ t: tMs, v: value });
    if (arr.length > MAX_POINTS) arr.shift();
}

function recordHistory(d, tMs) {
    (d.network?.interfaces || []).forEach((i) => {
        const v = (i.speed_recv_mbps || 0) + (i.speed_sent_mbps || 0);
        pushHistory('net:' + i.name, v, tMs);
    });
    if (d.cpu?.package_temp > 0) pushHistory('temp:cpu', d.cpu.package_temp, tMs);
    if (d.cpu?.fan_speed_rpm > 0) pushHistory('fan:cpu', d.cpu.fan_speed_rpm, tMs);
    (d.gpu?.gpus || []).forEach((g) => {
        if (g.temp_c > 0) pushHistory('temp:gpu:' + g.name, g.temp_c, tMs);
        const f = g.fan_speed_rpm > 0 ? g.fan_speed_rpm : g.fan_speed_pct;
        if (f > 0) pushHistory('fan:gpu:' + g.name, f, tMs);
    });
    (d.storage?.disks || []).forEach((s) => {
        if (s.temp_c > 0) pushHistory('temp:disk:' + s.model, s.temp_c, tMs);
    });
}

// ---- canvas line chart -------------------------------------------------
function drawChart(canvas, points, opts) {
    opts = opts || {};
    const dpr = window.devicePixelRatio || 1;
    const cssW = canvas.clientWidth || 600;
    const cssH = canvas.clientHeight || 220;
    canvas.width = cssW * dpr;
    canvas.height = cssH * dpr;
    const ctx = canvas.getContext('2d');
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, cssW, cssH);

    const padL = 52, padR = 10, padT = 10, padB = 22;
    const w = cssW - padL - padR;
    const h = cssH - padT - padB;

    if (!points || points.length < 2) {
        ctx.fillStyle = '#94a3b8';
        ctx.font = '13px sans-serif';
        ctx.textAlign = 'center';
        ctx.fillText(T('Сбор данных…'), cssW / 2, cssH / 2);
        return;
    }

    const t0 = points[0].t, t1 = points[points.length - 1].t;
    const span = Math.max(1, t1 - t0);
    let vMin = Math.min(...points.map((p) => p.v));
    let vMax = Math.max(...points.map((p) => p.v));
    if (opts.zeroBased) vMin = 0;
    if (vMax === vMin) vMax = vMin + 1;
    const vpad = (vMax - vMin) * 0.1;
    vMax += vpad;
    if (!opts.zeroBased) vMin -= vpad;

    const x = (t) => padL + ((t - t0) / span) * w;
    const y = (v) => padT + h - ((v - vMin) / (vMax - vMin)) * h;

    // grid + y labels
    ctx.strokeStyle = 'rgba(255,255,255,0.06)';
    ctx.fillStyle = '#94a3b8';
    ctx.font = '10px sans-serif';
    ctx.textAlign = 'right';
    ctx.textBaseline = 'middle';
    for (let i = 0; i <= 4; i++) {
        const gy = padT + (h / 4) * i;
        ctx.beginPath(); ctx.moveTo(padL, gy); ctx.lineTo(padL + w, gy); ctx.stroke();
        const val = vMax - ((vMax - vMin) / 4) * i;
        ctx.fillText(opts.fmt ? opts.fmt(val) : val.toFixed(0), padL - 6, gy);
    }
    // x labels (relative seconds ago)
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    for (let i = 0; i <= 3; i++) {
        const gx = padL + (w / 3) * i;
        const secsAgo = Math.round((t1 - (t0 + (span / 3) * i)) / 1000);
        ctx.fillText(secsAgo === 0 ? T('сейчас') : `-${secsAgo}s`, gx, padT + h + 4);
    }

    // area + line
    const color = opts.color || '#3b82f6';
    ctx.beginPath();
    points.forEach((p, i) => (i ? ctx.lineTo(x(p.t), y(p.v)) : ctx.moveTo(x(p.t), y(p.v))));
    ctx.lineTo(x(t1), padT + h);
    ctx.lineTo(x(t0), padT + h);
    ctx.closePath();
    ctx.fillStyle = color + '22';
    ctx.fill();

    ctx.beginPath();
    points.forEach((p, i) => (i ? ctx.lineTo(x(p.t), y(p.v)) : ctx.moveTo(x(p.t), y(p.v))));
    ctx.strokeStyle = color;
    ctx.lineWidth = 1.5;
    ctx.stroke();
}

function sparkline(points, color) {
    if (!points || points.length < 2) {
        return `<svg class="spark" viewBox="0 0 100 26" preserveAspectRatio="none"></svg>`;
    }
    const vs = points.map((p) => p.v);
    const min = Math.min(...vs), max = Math.max(...vs);
    const range = max - min || 1;
    const step = 100 / (points.length - 1);
    const pts = vs.map((v, i) => `${(i * step).toFixed(1)},${(24 - ((v - min) / range) * 22).toFixed(1)}`).join(' ');
    return `<svg class="spark" viewBox="0 0 100 26" preserveAspectRatio="none">
        <polygon points="0,26 ${pts} 100,26" fill="${color}22"/>
        <polyline points="${pts}" fill="none" stroke="${color}" stroke-width="1.5"/></svg>`;
}

function sparkBox(metricKey, label, valueHtml, valueClass, color, onClick) {
    const box = el('div', { class: 'spark-box', onclick: onClick });
    box.append(el('div', { class: 'kv-pair' },
        el('span', { class: 'kv-key', text: label }),
        el('span', { class: 'kv-val ' + (valueClass || ''), html: valueHtml })));
    box.insertAdjacentHTML('beforeend', sparkline(history[metricKey], color));
    return box;
}

// ================================================================== //
//  Modals                                                             //
// ================================================================== //
let liveChart = null; // { key, title, unit, color, zeroBased }

function openModal(title, ...body) {
    $('#modal-title').textContent = title;
    $('#modal-body').replaceChildren(...body.flat().filter(Boolean));
    $('#modal-overlay').style.display = 'block';
    $('#modal').style.display = 'flex';
}
function closeModal() {
    $('#modal-overlay').style.display = 'none';
    $('#modal').style.display = 'none';
    liveChart = null;
}
window.closeModal = closeModal;
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeModal(); });

function openHistoryChart(key, title, unit, color, zeroBased) {
    liveChart = { key, title, unit, color, zeroBased };
    const canvas = el('canvas', { id: 'live-canvas' });
    const wrap = el('div', { class: 'chart-wrap' }, canvas);
    const stats = el('div', { class: 'chart-stats', id: 'chart-stats' });
    openModal(title, stats, wrap);
    renderLiveChart();
}

function renderLiveChart() {
    if (!liveChart) return;
    const canvas = $('#live-canvas');
    if (!canvas) return;
    const pts = history[liveChart.key] || [];
    drawChart(canvas, pts, {
        color: liveChart.color,
        zeroBased: liveChart.zeroBased,
        fmt: (v) => v.toFixed(liveChart.unit === '°C' ? 0 : 1) + (liveChart.unit ? ' ' + liveChart.unit : ''),
    });
    const stats = $('#chart-stats');
    if (stats && pts.length) {
        const vs = pts.map((p) => p.v);
        const cur = vs[vs.length - 1];
        stats.replaceChildren(
            el('span', {}, el('b', { text: T('Текущее') + ': ' }), `${cur.toFixed(1)} ${liveChart.unit}`),
            el('span', {}, el('b', { text: T('Макс') + ': ' }), `${Math.max(...vs).toFixed(1)} ${liveChart.unit}`),
            el('span', {}, el('b', { text: T('Мин') + ': ' }), `${Math.min(...vs).toFixed(1)} ${liveChart.unit}`));
    }
}

async function openSmart(device) {
    openModal('SMART: ' + device, el('div', { text: T('Загрузка…'), style: { textAlign: 'center' } }));
    try {
        const r = await fetch('api/smart?device=' + encodeURIComponent(device));
        const txt = await r.text();
        $('#modal-body').replaceChildren(el('pre', { class: 'pre-box', text: txt }));
    } catch (e) {
        $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: String(e) }));
    }
}
window.openSmart = openSmart;

async function openDiagnostic() {
    openModal(T('Диагностика системы и сенсоров'),
        el('div', { class: 'color-warn', style: { padding: '30px', textAlign: 'center' }, text: '⌛ ' + T('Сканирование…') }));
    try {
        const d = await (await fetch('api/diagnostic')).json();
        const box = el('div', { style: { display: 'flex', flexDirection: 'column', gap: '12px' } });
        box.append(el('div', { class: 'diag-head' },
            el('span', {}, el('b', { text: T('ОС') + ': ' }), `${d.os} (${d.kernel})`),
            el('span', {}, el('b', { text: T('Хост') + ': ' }), d.hostname),
            el('span', { class: d.is_admin ? 'color-ok' : 'color-warn' },
                el('b', { text: T('Права') + ': ' }),
                d.is_admin ? T('Администратор / root') : T('Обычный пользователь'))));
        (d.reports || []).forEach((rep) => {
            const card = el('div', { class: 'diag-card' }, el('div', { class: 'diag-title', text: rep.component_name }));
            (rep.checks || []).forEach((ch) => {
                const st = ch.status === 'FAIL' ? 'fail' : ch.status === 'WARN' ? 'warn' : 'ok';
                const item = el('div', { class: 'diag-item ' + st },
                    el('div', { class: 'diag-item-header' },
                        el('span', { text: ch.name }),
                        el('span', { class: 'diag-badge ' + st, text: st === 'ok' ? 'OK' : st === 'warn' ? T('ВНИМАНИЕ') : T('ОШИБКА') })));
                if (ch.value) item.append(el('div', { class: 'diag-value', text: ch.value }));
                if (ch.error_message) item.append(el('div', { class: 'diag-symptom' }, el('b', { text: T('Симптом') + ': ' }), ch.error_message));
                if (ch.root_cause) item.append(el('div', { class: 'diag-cause' }, el('b', { text: T('Причина') + ': ' }), ch.root_cause));
                if (ch.recommendation) {
                    const rec = el('div', { class: 'diag-solution' }, el('b', { text: T('Решение') + ': ' }));
                    ch.recommendation.split('\n').forEach((ln, i) => { if (i) rec.append(el('br')); rec.append(ln); });
                    item.append(rec);
                }
                card.append(item);
            });
            box.append(card);
        });
        $('#modal-body').replaceChildren(box);
    } catch (e) {
        $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: T('Не удалось загрузить отчёт') + ': ' + e }));
    }
}
window.openDiagnostic = openDiagnostic;

function openDisplays() {
    const list = state.data?.gpu?.displays || [];
    openModal(T('Мониторы и Дисплеи'),
        el('div', { style: { display: 'flex', flexDirection: 'column', gap: '0.75rem' } },
            ...list.map((dsp) => {
                const c = el('div', { class: 'sub-card' }, el('div', { class: 'sub-card-title', text: dsp.name }));
                let res = dsp.resolution || '';
                if (dsp.refresh_rate > 0) res += ` @ ${dsp.refresh_rate}Hz`;
                if (res) c.append(kv(T('Разрешение'), res));
                c.append(kv(T('Тип'), dsp.is_virtual ? T('Виртуальный/Софтверный') : T('Физический'),
                    dsp.is_virtual ? 'color-warn' : 'color-ok'));
                if (dsp.gpu_name) c.append(kv('GPU', dsp.gpu_name));
                return c;
            })));
}
window.openDisplays = openDisplays;

async function confirmKill(pid, name) {
    openModal(T('Завершить процесс') + '?',
        el('p', { text: `${name} (PID ${pid})` }),
        el('div', { class: 'modal-actions' },
            el('button', { class: 'btn btn-danger', text: T('Завершить'), onclick: () => doKill(pid) }),
            el('button', { class: 'btn', text: T('Отмена'), onclick: closeModal })));
}
async function doKill(pid) {
    try {
        const r = await fetch('api/process/terminate?pid=' + pid, { method: 'POST' });
        if (r.ok) { closeModal(); tick(); }
        else openModal(T('Ошибка'), el('div', { class: 'color-danger', text: await r.text() }));
    } catch (e) {
        openModal(T('Ошибка'), el('div', { class: 'color-danger', text: String(e) }));
    }
}

// ================================================================== //
//  Rendering                                                          //
// ================================================================== //
function renderHeader(d) {
    const s = d.summary || {};
    $('#header-meta').replaceChildren(
        el('div', {}, el('span', { class: 'os-name', text: s.os || '' }), s.arch ? ` (${s.arch})` : ''),
        el('div', { text: 'Uptime: ' + (s.uptime || '') }),
        el('div', { text: T('Обновлено') + ': ' + (d.timestamp || '') }));
}

function renderSummary(s) {
    const rows = [
        kv(T('Система'), s.os),
        s.kernel && kv(T('Ядро'), s.kernel),
        s.arch && kv(T('Архитектура'), s.arch),
        s.hostname && kv(T('Хост'), s.hostname),
        s.uptime && kv(T('Uptime'), s.uptime),
        s.boot_time && kv(T('Запуск'), s.boot_time),
        s.motherboard && kv(T('Материнская плата'), s.motherboard),
        s.virtualization && kv(T('Виртуализация'), s.virtualization, 'color-accent'),
        s.primary_ip && kv('IP', s.primary_ip),
    ];
    setCard('summary', rows);
}

function renderCPU(c) {
    const rows = [kv(T('Модель'), c.model || T('неизвестно'))];
    if (c.architecture || c.vendor) rows.push(kv(T('Архитектура'), c.architecture || c.vendor));
    if (c.physical_cores > 0 || c.logical_cores > 0)
        rows.push(kv(T('Ядра'), `${c.physical_cores || '?'} / ${c.logical_cores || '?'}`));
    if (c.current_speed_ghz > 0) rows.push(kv(T('Частота'), c.current_speed_ghz.toFixed(2) + ' GHz'));
    else if (c.max_speed_ghz > 0) rows.push(kv(T('Частота (макс.)'), c.max_speed_ghz.toFixed(2) + ' GHz'));

    if (c.package_temp > 0) {
        rows.push(sparkBox('temp:cpu', T('Температура'),
            `🔥 ${esc(c.package_temp.toFixed(1))} °C`, tempClass(c.package_temp), '#f97316',
            () => openHistoryChart('temp:cpu', T('Температура CPU'), '°C', '#f97316', false)));
    } else {
        rows.push(kv(T('Температура'), T('нет доступа к датчику'), 'color-dim'));
    }
    if (c.fan_speed_rpm > 0) {
        rows.push(sparkBox('fan:cpu', T('Кулер CPU'),
            `🌀 ${esc(c.fan_speed_rpm)} RPM`, 'color-accent', '#06b6d4',
            () => openHistoryChart('fan:cpu', T('Кулер CPU'), 'RPM', '#06b6d4', true)));
    } else {
        rows.push(kv(T('Кулер CPU'), T('нет датчика'), 'color-dim'));
    }
    rows.push(progress(c.usage_percent, T('Загрузка CPU')));
    setCard('cpu', rows);
}

function renderMemory(m) {
    const rows = [];
    if (m.spec) rows.push(kv(T('Спецификация ОЗУ'), m.spec, 'color-accent'));
    else if (m.type || m.form_factor) {
        let spec = `${m.form_factor || ''} ${m.type || ''}`.trim();
        if (m.speed_mts > 0) spec += `-${m.speed_mts}`;
        rows.push(kv(T('Тип ОЗУ'), spec, 'color-accent'));
    }
    rows.push(progress(m.usage_percent, T('Загрузка ОЗУ'), `${fmtGB(m.used_gb)} / ${fmtGB(m.total_gb)}`));
    if (m.swap_total_gb > 0)
        rows.push(progress((m.swap_used_gb / m.swap_total_gb) * 100, 'Swap', `${fmtGB(m.swap_used_gb)} / ${fmtGB(m.swap_total_gb)}`));
    if (m.slots?.length) {
        const ul = el('ul', { class: 'slot-list' });
        m.slots.forEach((sl) => {
            const parts = [sl.form_factor, sl.type, sl.speed_mts ? sl.speed_mts + ' MT/s' : '', sl.model ? `(${sl.model})` : ''].filter(Boolean);
            ul.append(el('li', { text: `${sl.locator || 'Slot'}: ${sl.manufacturer || ''} ${sl.size_gb} GB ${parts.join(' ')}` }));
        });
        rows.push(el('div', {}, el('strong', { text: `${T('Слоты')} (${m.used_slots || m.slots.length}/${m.total_slots || m.slots.length})` }), ul));
    }
    setCard('memory', rows);
}

function renderGPU(g) {
    const gpus = (g.gpus || []).filter((x) => !x.is_virtual);
    if (!gpus.length && !(g.displays || []).length) return;
    const rows = [];
    gpus.forEach((x) => {
        const c = el('div', { class: 'sub-card' }, el('div', { class: 'sub-card-title', text: x.name }));
        if (x.vram_mb > 0) c.append(kv('VRAM', (x.vram_mb / 1024).toFixed(2) + ' GB'));
        if (x.driver_version) c.append(kv(T('Драйвер'), x.driver_version));
        if (x.temp_c > 0) {
            const key = 'temp:gpu:' + x.name;
            c.append(sparkBox(key, T('Температура'), `🔥 ${esc(x.temp_c.toFixed(1))} °C`, tempClass(x.temp_c), '#f97316',
                () => openHistoryChart(key, x.name + ' — ' + T('температура'), '°C', '#f97316', false)));
        }
        const fan = x.fan_speed_rpm > 0 ? `${x.fan_speed_rpm} RPM` : x.fan_speed_pct > 0 ? `${x.fan_speed_pct.toFixed(0)}%` : '';
        if (fan) {
            const key = 'fan:gpu:' + x.name;
            c.append(sparkBox(key, T('Кулер GPU'), `🌀 ${esc(fan)}`, 'color-accent', '#06b6d4',
                () => openHistoryChart(key, x.name + ' — ' + T('кулер'), x.fan_speed_rpm > 0 ? 'RPM' : '%', '#06b6d4', true)));
        }
        if (x.gpu_load_pct > 0) c.append(progress(x.gpu_load_pct, T('Загрузка GPU')));
        if (x.power_watts > 0) c.append(kv(T('Потребление'), x.power_watts.toFixed(1) + ' W'));
        rows.push(c);
    });
    if ((g.displays || []).length)
        rows.push(el('button', { class: 'btn btn-wide', onclick: openDisplays, text: `${T('Мониторы и Дисплеи')} (${g.displays.length})` }));
    setCard('gpu', rows);
}

function renderBattery(b) {
    if (!b || !b.present) return;
    const rows = [kv(T('Статус'), T(b.status))];
    const cls = b.charge_pct < 20 ? 'bg-danger' : b.charge_pct < 50 ? 'bg-warn' : 'bg-ok';
    rows.push(el('div', {},
        el('div', { class: 'kv-pair', style: { fontSize: '0.8rem' } },
            el('span', { text: T('Заряд') }), el('span', { text: b.charge_pct.toFixed(0) + '%' })),
        el('div', { class: 'progress-container' }, el('div', { class: 'progress-bar ' + cls, style: { width: b.charge_pct + '%' } }))));
    if (b.time_remain) rows.push(kv(T('Осталось'), b.time_remain));
    if (b.health_pct > 0) rows.push(kv(T('Износ'), b.health_pct.toFixed(0) + '%'));
    if (b.cycle_count > 0) rows.push(kv(T('Циклов'), b.cycle_count));
    setCard('battery', rows);
}

function renderNetwork(net) {
    if (!net?.interfaces?.length) return;
    const rows = [];
    if (net.dns_servers?.length) rows.push(kv('DNS', net.dns_servers.join(', ')));
    const grid = el('div', { class: 'network-grid' });
    net.interfaces.forEach((i) => {
        const key = 'net:' + i.name;
        const card = el('div', { class: 'sub-card clickable', onclick: () => openHistoryChart(key, T('Сеть') + ': ' + i.name, 'Mbps', '#3b82f6', true) },
            el('div', { class: 'sub-card-title' }, el('span', { text: i.name }),
                el('span', { class: i.status === 'up' ? 'color-ok' : 'color-dim', text: ' ●' })));
        if (i.ipv4?.length) card.append(kv('IPv4', i.ipv4[0]));
        if (i.speed_recv_mbps > 0 || i.speed_sent_mbps > 0) {
            card.append(el('div', { class: 'kv-pair' },
                el('span', { class: 'kv-key', text: T('Скорость') }),
                el('span', { class: 'kv-val' },
                    el('span', { class: 'color-accent', text: `↓ ${(i.speed_recv_mbps || 0).toFixed(2)}` }), ' | ',
                    el('span', { style: { color: 'var(--accent-purple)' }, text: `↑ ${(i.speed_sent_mbps || 0).toFixed(2)} Mbps` }))));
        } else {
            card.append(kv(T('Трафик'), `RX ${fmtBytes(i.bytes_recv)} / TX ${fmtBytes(i.bytes_sent)}`));
        }
        card.insertAdjacentHTML('beforeend', sparkline(history[key], '#3b82f6'));
        grid.append(card);
    });
    rows.push(grid);
    setCard('network', rows);
}

// processes: update the table body in place so scroll position survives.
let showAllProcs = false;
function renderProcesses(p) {
    if (!p?.processes) return;
    $('#card-processes').style.display = 'flex';
    const body = $('#content-processes');
    let table = $('#proc-table');
    if (!table) {
        body.replaceChildren();
        const wrap = el('div', { class: 'table-container', style: { maxHeight: '400px', overflowY: 'auto' } });
        table = el('table', { id: 'proc-table' });
        table.append(el('thead', {}, el('tr', {},
            el('th', { text: 'PID' }), el('th', { text: T('Имя') }),
            el('th', { class: 'text-right', text: 'CPU %' }), el('th', { class: 'text-right', text: 'RAM %' }))));
        table.append(el('tbody', { id: 'proc-tbody' }));
        wrap.append(table);
        const foot = el('div', { class: 'proc-foot' },
            el('button', { class: 'btn', id: 'proc-toggle', onclick: () => { showAllProcs = !showAllProcs; renderProcesses(state.data.processes); } }),
            el('div', { id: 'proc-count' }));
        body.append(wrap, foot);
    }
    const list = showAllProcs ? p.processes : p.processes.slice(0, 10);
    const tb = $('#proc-tbody');
    tb.replaceChildren(...list.map((pr) =>
        el('tr', { class: 'hover-row clickable', onclick: () => confirmKill(pr.pid, pr.name) },
            el('td', { text: pr.pid }),
            el('td', { text: pr.name.length > 30 ? pr.name.slice(0, 29) + '…' : pr.name }),
            el('td', { class: 'text-right', text: (pr.cpu_pct ?? 0).toFixed(1) }),
            el('td', { class: 'text-right', text: (pr.mem_pct ?? 0).toFixed(1) }))));
    $('#proc-toggle').textContent = showAllProcs ? T('Скрыть') : T('Показать все');
    $('#proc-count').textContent = `${T('Всего процессов')}: ${p.total_count}`;
}

function renderStorage(st) {
    if (!st?.disks) return;
    const grid = el('div', { class: 'storage-grid' });
    st.disks.forEach((d) => {
        const card = el('div', { class: 'sub-card' + (d.device_name ? ' clickable' : ''), onclick: d.device_name ? () => openSmart(d.device_name) : null });
        card.append(el('div', { class: 'sub-card-title' },
            el('span', { text: d.model || T('неизвестно') }),
            el('span', { class: 'tag', text: d.is_ramdisk ? 'RAM' : (d.media_type || '') })));
        card.append(kv(T('Объём'), (d.size_gb || 0).toFixed(1) + ' GB' + (d.interface ? ' · ' + d.interface : '')));
        if (d.read_mbps > 0 || d.write_mbps > 0)
            card.append(kv(T('I/O'), `R ${(d.read_mbps || 0).toFixed(1)} / W ${(d.write_mbps || 0).toFixed(1)} MB/s`));
        if (d.health)
            card.append(kv('SMART', d.health, /pass|ok/i.test(d.health) ? 'color-ok' : 'color-danger'));
        if (d.temp_c > 0) {
            const key = 'temp:disk:' + d.model;
            card.append(sparkBox(key, T('Температура'), `🔥 ${esc(d.temp_c.toFixed(1))} °C`,
                d.temp_c > 55 ? 'color-danger' : d.temp_c > 45 ? 'color-warn' : 'color-ok', '#f97316',
                (ev) => { ev.stopPropagation(); openHistoryChart(key, d.model + ' — ' + T('температура'), '°C', '#f97316', false); }));
        }
        (d.partitions || []).forEach((pt) => {
            if (pt.mount_point) card.append(progress(pt.used_pct, pt.mount_point, `${(pt.free_gb || 0).toFixed(1)} GB ${T('свободно')}`));
        });
        const warns = (d.smart || []).filter((s) => s.is_warning);
        if (warns.length) {
            const box = el('div', { class: 'alert-box' }, el('b', { text: T('Внимание') + '! ' }));
            warns.forEach((s) => box.append(el('div', { text: `${s.name}: ${s.raw_value}` })));
            card.append(box);
        }
        grid.append(card);
    });
    setCard('storage', grid);
}

function render(d) {
    if (!d) return;
    if (d.summary) { renderHeader(d); renderSummary(d.summary); }
    if (d.cpu || d.memory) {
        $('#card-cpuram').style.display = 'flex';
        if (d.cpu) renderCPU(d.cpu);
        if (d.memory) renderMemory(d.memory);
    }
    if (d.gpu) renderGPU(d.gpu);
    if (d.battery) renderBattery(d.battery);
    if (d.network) renderNetwork(d.network);
    if (d.processes) renderProcesses(d.processes);
    if (d.storage) renderStorage(d.storage);
    if (liveChart) renderLiveChart();
}

// ================================================================== //
//  Poll loop                                                          //
// ================================================================== //
const state = { data: null, intervalMs: 2000, inFlight: false, backoff: 0 };

async function tick() {
    if (state.inFlight || document.hidden) return;
    state.inFlight = true;
    try {
        const r = await fetch('api/info');
        if (r.ok) {
            const d = await r.json();
            state.data = d;
            if (d.interval_ms > 0) state.intervalMs = d.interval_ms;
            recordHistory(d, Date.now());
            render(d);
            state.backoff = 0;
        }
    } catch (e) {
        state.backoff = Math.min(state.backoff + 1, 5);
    } finally {
        state.inFlight = false;
    }
}

function loop() {
    tick().finally(() => setTimeout(loop, state.intervalMs * (1 + state.backoff)));
}

document.addEventListener('DOMContentLoaded', async () => {
    $('#modal-close').addEventListener('click', closeModal);
    $('#modal-overlay').addEventListener('click', closeModal);
    $('#btn-diagnostic').addEventListener('click', openDiagnostic);

    try {
        const r = await fetch('api/locale');
        if (r.ok) { DICT = await r.json(); translateStaticDOM(); }
    } catch (e) { /* offline dictionary is optional */ }

    const injected = $('#injected-data')?.textContent.trim();
    if (injected) {
        // static HTML export
        try { render(JSON.parse(injected)); } catch (e) { console.error(e); }
        return;
    }

    $('#live-badge').style.display = 'inline-block';
    $('#export-buttons').style.display = 'flex';
    loop();
    document.addEventListener('visibilitychange', () => { if (!document.hidden) tick(); });
});
