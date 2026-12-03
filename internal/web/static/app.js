'use strict';

/* ------------------------------------------------------------------ *
 * SysInfoGo dashboard front-end (offline-first, zero external deps).
 * ------------------------------------------------------------------ */

// ---- i18n -----------------------------------------------------------
let DICT = {};
const T = (k) => (DICT && DICT[k]) || k;

function translateStaticDOM() {
    document.querySelectorAll('[data-i18n]').forEach((n) => {
        n.textContent = T(n.getAttribute('data-i18n'));
    });
}

// ---- DOM helpers ----------------------------------------------------
const $ = (sel, root = document) => root.querySelector(sel);

function el(tag, attrs, ...kids) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
        if (v === false || v === null || v === undefined) continue;
        if (k === 'class') node.className = v;
        else if (k === 'text') node.textContent = v;
        else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2), v);
        else if (k === 'style' && typeof v === 'object') Object.assign(node.style, v);
        else node.setAttribute(k, String(v));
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

function progress(pct, left, right, customCls) {
    pct = Math.max(0, Math.min(100, pct || 0));
    const cls = customCls || (pct > 90 ? 'bg-danger' : pct > 75 ? 'bg-warn' : 'bg-accent');
    return el('div', { class: 'progress-block' },
        el('div', { class: 'kv-pair progress-meta' },
            el('span', { text: left }),
            el('span', { text: `${right ? right + '  ' : ''}(${pct.toFixed(1)}%)` })),
        el('div', {
            class: 'progress-container',
            role: 'progressbar',
            'aria-label': left,
            'aria-valuemin': 0,
            'aria-valuemax': 100,
            'aria-valuenow': Math.round(pct),
        }, el('div', { class: 'progress-bar ' + cls, style: { width: pct + '%' } })));
}

function setCard(id, ...children) {
    const body = $('#content-' + id);
    if (!body) return;
    const card = $('#card-' + id);
    if (card) card.classList.remove('hidden');
    body.replaceChildren(...children.flat().filter(Boolean));
}

function showToast(msg) {
    const t = $('#toast');
    if (!t) return;
    t.textContent = msg;
    t.classList.remove('hidden');
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(() => t.classList.add('hidden'), 3200);
}

// ---- formatting -----------------------------------------------------
function fmtGB(gb) {
    if (!gb) return '0 MB';
    return gb < 1 ? (gb * 1024).toFixed(1) + ' MB' : gb.toFixed(2) + ' GB';
}

function fmtBytes(b) {
    if (!b || b < 0) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB'];
    const i = Math.min(u.length - 1, Math.floor(Math.log(b) / Math.log(1024)));
    return (b / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + u[i];
}

const tempClass = (c) => (c > 80 ? 'color-danger' : c > 65 ? 'color-warn' : 'color-ok');

// ================================================================== //
//  History: real timestamps, unique keys per device                   //
// ================================================================== //
const MAX_POINTS = 120;
const history = {};

function pushHistory(key, value, tMs) {
    const arr = history[key] || (history[key] = []);
    arr.push({ t: tMs, v: value });
    if (arr.length > MAX_POINTS) arr.shift();
}

function gpuKey(prefix, g, idx) {
    return `${prefix}:gpu:${idx}:${g.name || ''}`;
}

function diskKey(prefix, d, idx) {
    return `${prefix}:disk:${idx}:${d.device_name || d.model || ''}`;
}

function recordHistory(d, tMs) {
    (d.network?.interfaces || []).forEach((i) => {
        const v = (i.speed_recv_mbps || 0) + (i.speed_sent_mbps || 0);
        pushHistory('net:' + i.name, v, tMs);
    });
    if (d.cpu?.package_temp > 0) pushHistory('temp:cpu', d.cpu.package_temp, tMs);
    if (d.cpu?.fan_speed_rpm > 0) pushHistory('fan:cpu', d.cpu.fan_speed_rpm, tMs);
    (d.gpu?.gpus || []).filter((g) => !g.is_virtual).forEach((g, idx) => {
        if (g.temp_c > 0) pushHistory(gpuKey('temp', g, idx), g.temp_c, tMs);
        const f = g.fan_speed_rpm > 0 ? g.fan_speed_rpm : g.fan_speed_pct;
        if (f > 0) pushHistory(gpuKey('fan', g, idx), f, tMs);
    });
    (d.storage?.disks || []).forEach((s, idx) => {
        if (s.temp_c > 0) pushHistory(diskKey('temp', s, idx), s.temp_c, tMs);
    });
}

// ---- canvas line chart ---------------------------------------------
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

    const padL = 56, padR = 12, padT = 12, padB = 24;
    const w = cssW - padL - padR;
    const h = cssH - padT - padB;

    if (!points || points.length < 2) {
        ctx.fillStyle = '#cbd5e1';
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

    ctx.strokeStyle = 'rgba(255,255,255,0.08)';
    ctx.fillStyle = '#cbd5e1';
    ctx.font = '11px sans-serif';
    ctx.textAlign = 'right';
    ctx.textBaseline = 'middle';
    for (let i = 0; i <= 4; i++) {
        const gy = padT + (h / 4) * i;
        ctx.beginPath(); ctx.moveTo(padL, gy); ctx.lineTo(padL + w, gy); ctx.stroke();
        const val = vMax - ((vMax - vMin) / 4) * i;
        ctx.fillText(opts.fmt ? opts.fmt(val) : val.toFixed(0), padL - 6, gy);
    }

    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    for (let i = 0; i <= 3; i++) {
        const gx = padL + (w / 3) * i;
        const secsAgo = Math.round((t1 - (t0 + (span / 3) * i)) / 1000);
        ctx.fillText(secsAgo === 0 ? T('сейчас') : `-${secsAgo} с`, gx, padT + h + 5);
    }

    const color = opts.color || '#60a5fa';
    ctx.beginPath();
    points.forEach((p, i) => (i ? ctx.lineTo(x(p.t), y(p.v)) : ctx.moveTo(x(p.t), y(p.v))));
    ctx.lineTo(x(t1), padT + h);
    ctx.lineTo(x(t0), padT + h);
    ctx.closePath();
    ctx.fillStyle = color + '28';
    ctx.fill();

    ctx.beginPath();
    points.forEach((p, i) => (i ? ctx.lineTo(x(p.t), y(p.v)) : ctx.moveTo(x(p.t), y(p.v))));
    ctx.strokeStyle = color;
    ctx.lineWidth = 1.75;
    ctx.stroke();
}

function buildSparkSVG(points, color) {
    const svgNS = 'http://www.w3.org/2000/svg';
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('class', 'spark');
    svg.setAttribute('viewBox', '0 0 100 26');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('aria-hidden', 'true');
    if (!points || points.length < 2) return svg;

    const vs = points.map((p) => p.v);
    const min = Math.min(...vs), max = Math.max(...vs);
    const range = max - min || 1;
    const step = 100 / (points.length - 1);
    const pts = vs.map((v, i) => `${(i * step).toFixed(1)},${(24 - ((v - min) / range) * 22).toFixed(1)}`).join(' ');

    const poly = document.createElementNS(svgNS, 'polygon');
    poly.setAttribute('points', `0,26 ${pts} 100,26`);
    poly.setAttribute('fill', color + '28');
    const line = document.createElementNS(svgNS, 'polyline');
    line.setAttribute('points', pts);
    line.setAttribute('fill', 'none');
    line.setAttribute('stroke', color);
    line.setAttribute('stroke-width', '1.5');
    svg.append(poly, line);
    return svg;
}

function sparkBox(metricKey, label, valueText, valueClass, color, onClick) {
    const disabled = state.isStatic || !onClick;
    const btn = el('button', {
        type: 'button',
        class: 'spark-btn',
        disabled,
        title: disabled ? '' : 'Открыть подробный график',
        onclick: disabled ? null : onClick,
    },
        el('div', { class: 'kv-pair' },
            el('span', { class: 'kv-key', text: label }),
            el('span', { class: 'kv-val ' + (valueClass || ''), text: valueText })),
        buildSparkSVG(history[metricKey], color));
    return btn;
}

// ================================================================== //
//  Accessible Modals (focus trap, Escape, restore focus, Abort)       //
// ================================================================== //
let liveChart = null;
let lastFocusedEl = null;
let modalAbort = null;

function cancelModalFetch() {
    if (modalAbort) {
        modalAbort.abort();
        modalAbort = null;
    }
}

function openModal(title, ...body) {
    cancelModalFetch();
    if (!lastFocusedEl || !$('#modal').contains(document.activeElement)) {
        lastFocusedEl = document.activeElement;
    }
    $('#modal-title').textContent = title;
    $('#modal-body').replaceChildren(...body.flat().filter(Boolean));
    $('#modal-overlay').classList.remove('hidden');
    $('#modal').classList.remove('hidden');
    document.body.classList.add('modal-open');
    $('#modal-close').focus();
}

function closeModal() {
    cancelModalFetch();
    $('#modal-overlay').classList.add('hidden');
    $('#modal').classList.add('hidden');
    document.body.classList.remove('modal-open');
    liveChart = null;
    if (lastFocusedEl && typeof lastFocusedEl.focus === 'function') {
        lastFocusedEl.focus();
    }
    lastFocusedEl = null;
}

document.addEventListener('keydown', (e) => {
    const modal = $('#modal');
    if (modal.classList.contains('hidden')) return;
    if (e.key === 'Escape') {
        closeModal();
        return;
    }
    if (e.key === 'Tab') {
        const focusables = [...modal.querySelectorAll('button:not(:disabled), [href], input:not(:disabled), [tabindex]:not([tabindex="-1"])')];
        if (!focusables.length) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (e.shiftKey && document.activeElement === first) {
            e.preventDefault();
            last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
            e.preventDefault();
            first.focus();
        }
    }
});

window.addEventListener('resize', () => {
    if (liveChart) renderLiveChart();
});

function openHistoryChart(key, title, unit, color, zeroBased) {
    liveChart = { key, title, unit, color, zeroBased };
    const canvas = el('canvas', { id: 'live-canvas', role: 'img', 'aria-label': title });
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
    openModal('SMART: ' + device, el('div', { text: T('Загрузка…'), style: { textAlign: 'center', padding: '24px' } }));
    const ac = new AbortController();
    modalAbort = ac;
    try {
        const r = await fetch('api/smart?device=' + encodeURIComponent(device), { signal: ac.signal });
        const txt = await r.text();
        if (!r.ok) {
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: txt || `HTTP ${r.status}` }));
            return;
        }
        $('#modal-body').replaceChildren(el('pre', { class: 'pre-box', text: txt }));
    } catch (e) {
        if (e.name !== 'AbortError') {
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: T('Ошибка') + ': ' + e.message }));
        }
    }
}

async function openDiagnostic() {
    openModal(T('Диагностика системы и сенсоров'),
        el('div', { class: 'color-warn', style: { padding: '28px', textAlign: 'center' }, text: T('Сканирование…') }));
    const ac = new AbortController();
    modalAbort = ac;
    try {
        const r = await fetch('api/diagnostic', { signal: ac.signal });
        if (!r.ok) {
            const msg = await r.text();
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: msg || `HTTP ${r.status}` }));
            return;
        }
        const d = await r.json();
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
        if (e.name !== 'AbortError') {
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: T('Ошибка') + ': ' + e.message }));
        }
    }
}

const POWER_LABELS = {
    boot: 'Загрузка ОС',
    shutdown_clean: 'Штатное выключение',
    shutdown_unexpected: 'Нештатное завершение',
    crash: 'Критический сбой',
    sleep_enter: 'Уход в сон',
    sleep_exit: 'Пробуждение',
    driver_or_hardware_fault: 'Сбой драйвера/оборудования',
    service_fault: 'Сбой службы',
    app_crash: 'Падение приложения',
    app_hang: 'Зависание приложения',
};

async function openPower(days = 7) {
    openModal(T('Питание и сбои') + ` (${days} дн.)`,
        el('div', { class: 'color-warn', style: { padding: '28px', textAlign: 'center' }, text: T('Загрузка…') }));
    const ac = new AbortController();
    modalAbort = ac;
    try {
        const r = await fetch(`api/power?days=${days}`, { signal: ac.signal });
        if (!r.ok) {
            const msg = await r.text();
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: msg || `HTTP ${r.status}` }));
            return;
        }
        const rep = await r.json();
        const box = el('div', { style: { display: 'flex', flexDirection: 'column', gap: '12px' } });

        box.append(el('div', { class: 'power-controls' },
            ...[7, 30, 90].map((d) => el('button', {
                type: 'button',
                class: 'btn btn-sm ' + (d === days ? 'btn-accent' : ''),
                text: `${d} дн.`,
                onclick: () => openPower(d),
            }))));

        if (rep.current_session) {
            const cs = rep.current_session;
            const kind = cs.type === 'sleep_exit' ? T('выход из сна (пробуждение)') : T('полное включение');
            const ts = new Date(cs.timestamp).toLocaleString('ru-RU');
            const errCount = (cs.nearby_errors || []).length;
            box.append(el('div', { class: 'diag-head' },
                el('span', {}, el('b', { text: T('Текущая сессия:') + ' ' }), `${ts} — ${kind}`),
                el('span', { class: errCount ? 'color-danger' : 'color-ok', text: errCount ? `Ошибок рядом со стартом: ${errCount}` : 'Ошибок рядом со стартом нет' })));
        }

        const st = rep.stats || {};
        const stats = [
            ['Загрузок', st.boots || 0, false],
            ['Штатных выключений', st.clean_shutdowns || 0, false],
            ['Нештатных завершений', st.unexpected_shutdowns || 0, (st.unexpected_shutdowns || 0) > 0],
            ['Сон / пробуждение', `${st.sleep_enters || 0} / ${st.sleep_exits || 0}`, false],
            ['Критических сбоев', st.crashes || 0, (st.crashes || 0) > 0],
            ['Сбоев драйвера/железа', st.driver_or_hardware_faults || 0, (st.driver_or_hardware_faults || 0) > 0],
            ['Сбоев служб', st.service_faults || 0, (st.service_faults || 0) > 0],
            ['Падений приложений', st.app_crashes || 0, (st.app_crashes || 0) > 0],
            ['Зависаний приложений', st.app_hangs || 0, (st.app_hangs || 0) > 0],
        ];
        const grid = el('div', { class: 'power-grid' },
            ...stats.map(([lbl, val, warn]) => el('div', { class: 'power-stat' },
                el('span', { class: 'kv-key', text: lbl }),
                el('strong', { class: warn ? 'color-danger' : 'color-ok', text: String(val) }))));
        box.append(grid);

        if (rep.warnings?.length) {
            const wb = el('div', { class: 'alert-box' }, el('b', { text: T('Предупреждения') + ':' }));
            rep.warnings.forEach((w) => wb.append(el('div', { text: '• ' + w.message })));
            box.append(wb);
        }

        const tl = (rep.timeline || []).slice(-30).reverse();
        if (tl.length) {
            const list = el('div', { class: 'diag-card' }, el('div', { class: 'diag-title', text: `${T('Хронология')} (последние ${tl.length} из ${rep.timeline.length})` }));
            tl.forEach((ev) => {
                const isErr = ['crash', 'shutdown_unexpected', 'driver_or_hardware_fault', 'service_fault', 'app_crash', 'app_hang'].includes(ev.type);
                const item = el('div', { class: 'diag-item ' + (isErr ? 'fail' : 'ok') },
                    el('div', { class: 'diag-item-header' },
                        el('span', { text: `${new Date(ev.timestamp).toLocaleString('ru-RU')} — ${T(POWER_LABELS[ev.type] || ev.type)}` }),
                        el('span', { class: 'tag', text: ev.code || ev.source })));
                if (ev.message) item.append(el('div', { class: 'diag-value', text: ev.message.split('\n')[0].slice(0, 180) }));
                list.append(item);
            });
            box.append(list);
        } else {
            box.append(el('p', { class: 'color-dim', text: 'Событий за выбранный период не найдено.' }));
        }

        $('#modal-body').replaceChildren(box);
    } catch (e) {
        if (e.name !== 'AbortError') {
            $('#modal-body').replaceChildren(el('div', { class: 'color-danger', text: T('Ошибка') + ': ' + e.message }));
        }
    }
}

function openDisplays() {
    const list = state.data?.gpu?.displays || [];
    openModal(T('Мониторы и Дисплеи'),
        el('div', { style: { display: 'flex', flexDirection: 'column', gap: '0.75rem' } },
            ...list.map((dsp) => {
                const c = el('div', { class: 'sub-card' }, el('div', { class: 'sub-card-title' }, el('span', { text: dsp.name })));
                let res = dsp.resolution || '';
                if (dsp.refresh_rate > 0) res += ` @ ${dsp.refresh_rate}Hz`;
                if (res) c.append(kv(T('Разрешение'), res));
                c.append(kv(T('Тип'), dsp.is_virtual ? T('Виртуальный/Софтверный') : T('Физический'),
                    dsp.is_virtual ? 'color-warn' : 'color-ok'));
                if (dsp.gpu_name) c.append(kv('GPU', dsp.gpu_name));
                return c;
            })));
}

function confirmKill(pid, name) {
    const confirmBtn = el('button', {
        type: 'button',
        class: 'btn btn-danger',
        text: T('Завершить'),
        onclick: () => doKill(pid, name, confirmBtn),
    });
    const cancelBtn = el('button', { type: 'button', class: 'btn', text: T('Отмена'), onclick: closeModal });
    openModal(T('Завершить процесс') + '?',
        el('p', { text: `${name} (PID ${pid})` }),
        el('p', { class: 'modal-note', text: 'Внимание: процесс будет завершён принудительно (SIGKILL / TerminateProcess), несохранённые данные будут потеряны.' }),
        el('div', { class: 'modal-actions' }, cancelBtn, confirmBtn));
    cancelBtn.focus();
}

async function doKill(pid, name, btn) {
    if (btn) btn.disabled = true;
    try {
        const headers = {};
        if (state.csrfToken) headers['X-SysInfoGo-CSRF'] = state.csrfToken;
        const r = await fetch('api/process/terminate?pid=' + encodeURIComponent(pid), {
            method: 'POST',
            headers,
        });
        if (r.ok) {
            closeModal();
            showToast(`Процесс ${name} (PID ${pid}) завершён`);
            state.forceRefresh = true;
            tick();
        } else {
            openModal(T('Ошибка'), el('div', { class: 'color-danger', text: (await r.text()) || `HTTP ${r.status}` }));
        }
    } catch (e) {
        openModal(T('Ошибка'), el('div', { class: 'color-danger', text: e.message || String(e) }));
    }
}

// ================================================================== //
//  Rendering                                                          //
// ================================================================== //
function renderHeader(d) {
    const s = d.summary || {};
    const parts = [];
    if (s.os) parts.push(el('div', {}, el('span', { class: 'os-name', text: s.os }), s.arch ? ` (${s.arch})` : ''));
    if (s.uptime) parts.push(el('div', { text: `${T('Время работы')}: ${s.uptime}` }));
    if (d.timestamp) parts.push(el('div', { text: `${T('Обновлено')}: ${d.timestamp}` }));
    if (parts.length) $('#header-meta').replaceChildren(...parts);
}

function renderWarnings(warns) {
    const banner = $('#warnings-banner');
    const list = $('#warnings-list');
    if (!warns || !warns.length) {
        banner.classList.add('hidden');
        return;
    }
    list.replaceChildren(...warns.map((w) => el('li', { text: w.message })));
    banner.classList.remove('hidden');
}

function renderSummary(s) {
    const rows = [
        kv(T('Система'), s.os || T('неизвестно')),
        s.kernel && kv(T('Ядро'), s.kernel),
        s.arch && kv(T('Архитектура'), s.arch),
        s.hostname && kv(T('Хост'), s.hostname),
        s.uptime && kv(T('Время работы'), s.uptime),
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
    if (c.physical_cores > 0 || c.logical_cores > 0) {
        rows.push(kv(T('Ядра'), `${c.physical_cores || '?'} / ${c.logical_cores || '?'}`));
    }
    if (c.current_speed_ghz > 0) rows.push(kv(T('Частота'), c.current_speed_ghz.toFixed(2) + ' GHz'));
    else if (c.max_speed_ghz > 0) rows.push(kv(T('Частота (макс.)'), c.max_speed_ghz.toFixed(2) + ' GHz'));

    if (c.package_temp > 0) {
        rows.push(sparkBox('temp:cpu', T('Температура'),
            `${c.package_temp.toFixed(1)} °C`, tempClass(c.package_temp), '#f97316',
            () => openHistoryChart('temp:cpu', T('Температура') + ' CPU', '°C', '#f97316', false)));
    } else {
        rows.push(kv(T('Температура'), T('нет доступа к датчику'), 'color-dim'));
    }
    if (c.fan_speed_rpm > 0) {
        rows.push(sparkBox('fan:cpu', T('Кулер CPU'),
            `${c.fan_speed_rpm} RPM`, 'color-accent', '#22d3ee',
            () => openHistoryChart('fan:cpu', T('Кулер CPU'), 'RPM', '#22d3ee', true)));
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
    if (m.swap_total_gb > 0) {
        rows.push(progress((m.swap_used_gb / m.swap_total_gb) * 100, 'Swap', `${fmtGB(m.swap_used_gb)} / ${fmtGB(m.swap_total_gb)}`));
    }
    if (m.slots?.length) {
        const ul = el('ul', { class: 'slot-list' });
        m.slots.forEach((sl) => {
            const parts = [sl.form_factor, sl.type, sl.speed_mts ? sl.speed_mts + ' MT/s' : '', sl.model ? `(${sl.model})` : ''].filter(Boolean);
            ul.append(el('li', { text: `${sl.locator || 'Слот'}: ${sl.manufacturer || ''} ${sl.size_gb} GB ${parts.join(' ')}`.trim() }));
        });
        rows.push(el('div', {}, el('strong', { text: `${T('Слоты')} (${m.used_slots || m.slots.length}/${m.total_slots || m.slots.length})` }), ul));
    }
    setCard('memory', rows);
}

function renderMotherboard(mb) {
    if (!mb) return;
    const rows = [
        mb.manufacturer && kv(T('Производитель'), mb.manufacturer),
        mb.model && kv(T('Модель'), mb.model),
        mb.serial && kv(T('Серийный номер'), mb.serial),
        mb.bios_vendor && kv('BIOS', mb.bios_vendor),
        mb.bios_version && kv(T('Версия BIOS'), mb.bios_version),
        mb.bios_date && kv(T('Дата BIOS'), mb.bios_date),
    ].filter(Boolean);
    if (rows.length) setCard('motherboard', rows);
}

function renderGPU(g) {
    const gpus = (g.gpus || []).filter((x) => !x.is_virtual);
    if (!gpus.length && !(g.displays || []).length) return;
    const rows = [];
    gpus.forEach((x, idx) => {
        const c = el('div', { class: 'sub-card' }, el('div', { class: 'sub-card-title' }, el('span', { text: x.name || T('неизвестно') })));
        if (x.vram_mb > 0) c.append(kv('VRAM', (x.vram_mb / 1024).toFixed(2) + ' GB'));
        if (x.driver_version) c.append(kv(T('Драйвер'), x.driver_version));
        if (x.temp_c > 0) {
            const key = gpuKey('temp', x, idx);
            c.append(sparkBox(key, T('Температура'), `${x.temp_c.toFixed(1)} °C`, tempClass(x.temp_c), '#f97316',
                () => openHistoryChart(key, `${x.name} — ${T('Температура')}`, '°C', '#f97316', false)));
        }
        const fan = x.fan_speed_rpm > 0 ? `${x.fan_speed_rpm} RPM` : x.fan_speed_pct > 0 ? `${x.fan_speed_pct.toFixed(0)}%` : '';
        if (fan) {
            const key = gpuKey('fan', x, idx);
            c.append(sparkBox(key, T('Кулер GPU'), fan, 'color-accent', '#22d3ee',
                () => openHistoryChart(key, `${x.name} — ${T('Кулер GPU')}`, x.fan_speed_rpm > 0 ? 'RPM' : '%', '#22d3ee', true)));
        }
        if (x.gpu_load_pct > 0 || (x.temp_c > 0 && x.vendor === 'NVIDIA')) {
            c.append(progress(x.gpu_load_pct, T('Загрузка GPU')));
        }
        if (x.power_watts > 0) c.append(kv(T('Потребление'), x.power_watts.toFixed(1) + ' W'));
        rows.push(c);
    });
    if ((g.displays || []).length) {
        rows.push(el('button', { type: 'button', class: 'btn btn-wide', onclick: openDisplays, text: `${T('Мониторы и Дисплеи')} (${g.displays.length})` }));
    }
    setCard('gpu', rows);
}

function renderBattery(b) {
    if (!b || !b.present) return;
    const rows = [kv(T('Статус'), T(b.status))];
    const cls = b.charge_pct < 20 ? 'bg-danger' : b.charge_pct < 50 ? 'bg-warn' : 'bg-ok';
    rows.push(progress(b.charge_pct, T('Заряд'), '', cls));
    if (b.time_remain) rows.push(kv(T('Осталось'), b.time_remain));
    if (b.health_pct > 0) rows.push(kv(T('Здоровье'), b.health_pct.toFixed(0) + '%'));
    if (b.cycle_count > 0) rows.push(kv(T('Циклов'), String(b.cycle_count)));
    setCard('battery', rows);
}

function renderNetwork(net) {
    if (!net?.interfaces?.length) return;
    const rows = [];
    if (net.dns_servers?.length) rows.push(kv('DNS', net.dns_servers.join(', ')));
    const grid = el('div', { class: 'network-grid' });
    net.interfaces.forEach((i) => {
        const key = 'net:' + i.name;
        const isUp = i.status === 'up';
        const card = el('div', { class: 'sub-card' },
            el('div', { class: 'sub-card-title' },
                el('span', { text: i.name }),
                el('span', { class: 'status-pill ' + (isUp ? 'up' : 'down'), text: isUp ? 'UP' : 'DOWN' })));
        if (i.ipv4?.length) card.append(kv('IPv4', i.ipv4[0]));
        card.append(el('div', { class: 'kv-pair' },
            el('span', { class: 'kv-key', text: T('Скорость') }),
            el('span', { class: 'kv-val' },
                el('span', { class: 'color-accent', text: `↓ ${(i.speed_recv_mbps || 0).toFixed(2)}` }), ' | ',
                el('span', { class: 'color-purple', text: `↑ ${(i.speed_sent_mbps || 0).toFixed(2)} Mbps` }))));
        card.append(kv(T('Трафик'), `RX ${fmtBytes(i.bytes_recv)} / TX ${fmtBytes(i.bytes_sent)}`));
        card.append(sparkBox(key, T('Активность сети'), `${((i.speed_recv_mbps || 0) + (i.speed_sent_mbps || 0)).toFixed(2)} Mbps`, 'color-accent', '#60a5fa',
            () => openHistoryChart(key, `${T('Сеть')}: ${i.name}`, 'Mbps', '#60a5fa', true)));
        grid.append(card);
    });
    rows.push(grid);
    setCard('network', rows);
}

// Processes table: preserves scroll & search filter across live polls.
let showAllProcs = false;
let procQuery = '';

function renderProcesses(p) {
    if (!p?.processes) return;
    $('#card-processes').classList.remove('hidden');
    const body = $('#content-processes');
    const canKill = Boolean(state.canKill && !state.isStatic);

    if (!$('#proc-table')) {
        body.replaceChildren();
        const search = el('input', {
            type: 'search',
            id: 'proc-search',
            class: 'input',
            placeholder: T('Поиск процесса…'),
            'aria-label': T('Поиск процесса…'),
            oninput: (e) => { procQuery = e.target.value.trim().toLowerCase(); renderProcesses(state.data?.processes); },
        });
        const toolbar = el('div', { class: 'proc-toolbar' }, search, el('div', { id: 'proc-count' }));
        const wrap = el('div', { class: 'table-container' });
        const table = el('table', { id: 'proc-table' },
            el('thead', { id: 'proc-thead' }),
            el('tbody', { id: 'proc-tbody' }));
        wrap.append(table);
        const foot = el('div', { class: 'proc-foot' },
            el('button', { type: 'button', class: 'btn', id: 'proc-toggle', onclick: () => { showAllProcs = !showAllProcs; renderProcesses(state.data?.processes); } }));
        body.append(toolbar, wrap, foot);
    }

    const headCols = [
        el('th', { text: 'PID' }),
        el('th', { text: T('Имя') }),
        el('th', { text: T('Пользователь') }),
        el('th', { class: 'text-right', text: 'CPU %' }),
        el('th', { class: 'text-right', text: 'RAM %' }),
    ];
    if (canKill) headCols.push(el('th', { class: 'text-right', text: T('Действие') }));
    $('#proc-thead').replaceChildren(el('tr', {}, ...headCols));

    let filtered = p.processes;
    if (procQuery) {
        filtered = filtered.filter((pr) =>
            String(pr.pid).includes(procQuery) ||
            (pr.name || '').toLowerCase().includes(procQuery) ||
            (pr.user || '').toLowerCase().includes(procQuery));
    }
    const list = showAllProcs ? filtered : filtered.slice(0, 10);

    const tb = $('#proc-tbody');
    tb.replaceChildren(...list.map((pr) => {
        const shortName = pr.name.length > 32 ? pr.name.slice(0, 31) + '…' : pr.name;
        const cells = [
            el('td', { text: String(pr.pid) }),
            el('td', { text: shortName, title: pr.name }),
            el('td', { text: pr.user || '—' }),
            el('td', { class: 'text-right', text: (pr.cpu_pct ?? 0).toFixed(1) }),
            el('td', { class: 'text-right', text: (pr.mem_pct ?? 0).toFixed(1) }),
        ];
        if (canKill) {
            cells.push(el('td', { class: 'text-right' },
                el('button', {
                    type: 'button',
                    class: 'btn btn-sm btn-danger',
                    text: T('Завершить'),
                    'aria-label': `${T('Завершить процесс')} ${pr.name} (PID ${pr.pid})`,
                    onclick: () => confirmKill(pr.pid, pr.name),
                })));
        }
        return el('tr', { class: 'hover-row' }, ...cells);
    }));

    $('#proc-toggle').textContent = showAllProcs ? T('Скрыть') : `${T('Показать все')} (${filtered.length})`;
    $('#proc-count').textContent = `${T('Всего процессов')}: ${p.total_count}`;
}

function renderStorage(st) {
    if (!st?.disks) return;
    const grid = el('div', { class: 'storage-grid' });
    st.disks.forEach((d, idx) => {
        const card = el('div', { class: 'sub-card' });
        card.append(el('div', { class: 'sub-card-title' },
            el('span', { text: d.model || T('неизвестно') }),
            el('span', { class: 'tag', text: d.is_ramdisk ? 'RAM' : (d.media_type || '') })));
        card.append(kv(T('Объём'), (d.size_gb || 0).toFixed(1) + ' GB' + (d.interface ? ' · ' + d.interface : '')));
        if (d.read_mbps > 0 || d.write_mbps > 0) {
            card.append(kv('I/O', `R ${(d.read_mbps || 0).toFixed(1)} / W ${(d.write_mbps || 0).toFixed(1)} MB/s`));
        }
        if (d.health) {
            card.append(kv('SMART', d.health, /pass|ok|verified/i.test(d.health) ? 'color-ok' : /warn/i.test(d.health) ? 'color-warn' : 'color-danger'));
        }
        if (d.temp_c > 0) {
            const key = diskKey('temp', d, idx);
            card.append(sparkBox(key, T('Температура'), `${d.temp_c.toFixed(1)} °C`,
                d.temp_c > 55 ? 'color-danger' : d.temp_c > 45 ? 'color-warn' : 'color-ok', '#f97316',
                () => openHistoryChart(key, `${d.model || d.device_name} — ${T('Температура')}`, '°C', '#f97316', false)));
        }
        (d.partitions || []).forEach((pt) => {
            if (pt.mount_point) {
                card.append(progress(pt.used_pct, pt.mount_point, `${(pt.free_gb || 0).toFixed(1)} GB ${T('свободно')}`));
            }
        });
        const warns = (d.smart || []).filter((s) => s.is_warning);
        if (warns.length) {
            const box = el('div', { class: 'alert-box' }, el('b', { text: T('Внимание') + '! ' }));
            warns.forEach((s) => box.append(el('div', { text: `${s.name}: ${s.raw_value}` })));
            card.append(box);
        }
        if (!state.isStatic && !d.is_ramdisk && d.device_name) {
            card.append(el('div', { class: 'card-actions-row' },
                el('button', {
                    type: 'button',
                    class: 'btn btn-sm btn-wide',
                    text: 'Подробный SMART',
                    onclick: () => openSmart(d.device_name),
                })));
        }
        grid.append(card);
    });
    setCard('storage', grid);
}

function render(d) {
    if (!d) return;
    $('#loading-state').classList.add('hidden');
    renderHeader(d);
    renderWarnings(d.warnings);
    if (d.summary) renderSummary(d.summary);
    if (d.cpu || d.memory) {
        $('#card-cpuram').classList.remove('hidden');
        if (d.cpu) renderCPU(d.cpu);
        if (d.memory) renderMemory(d.memory);
    }
    if (d.gpu) renderGPU(d.gpu);
    if (d.motherboard) renderMotherboard(d.motherboard);
    if (d.battery) renderBattery(d.battery);
    if (d.network) renderNetwork(d.network);
    if (d.processes) renderProcesses(d.processes);
    if (d.storage) renderStorage(d.storage);
    if (liveChart) renderLiveChart();
}

// ================================================================== //
//  Connection state & poll loop                                       //
// ================================================================== //
const state = {
    data: null,
    intervalMs: 2000,
    inFlight: false,
    forceRefresh: false,
    backoff: 0,
    isStatic: false,
    canKill: false,
    csrfToken: '',
};

function setConnStatus(mode, detail) {
    const badge = $('#live-badge');
    const banner = $('#conn-banner');
    badge.classList.remove('hidden', 'badge-warn', 'badge-danger', 'badge-static');
    if (mode === 'live') {
        badge.textContent = 'LIVE';
        banner.classList.add('hidden');
    } else if (mode === 'connecting') {
        badge.textContent = 'ПОДКЛЮЧЕНИЕ…';
        badge.classList.add('badge-warn');
        banner.classList.add('hidden');
    } else if (mode === 'offline') {
        badge.textContent = 'НЕТ СВЯЗИ';
        badge.classList.add('badge-danger');
        $('#conn-banner-text').textContent = detail || 'Потеряна связь с сервером SysInfoGo. Показаны последние полученные данные.';
        banner.classList.remove('hidden');
    } else if (mode === 'static') {
        badge.textContent = 'ОТЧЁТ';
        badge.classList.add('badge-static');
        banner.classList.add('hidden');
    }
}

async function tick() {
    if (state.isStatic || (state.inFlight && !state.forceRefresh) || document.hidden) return;
    state.inFlight = true;
    state.forceRefresh = false;
    try {
        const r = await fetch('api/info');
        if (r.ok) {
            const d = await r.json();
            state.data = d;
            state.canKill = Boolean(d.can_kill);
            state.csrfToken = d.csrf_token || '';
            if (d.interval_ms > 0) state.intervalMs = d.interval_ms;
            recordHistory(d, Date.now());
            render(d);
            state.backoff = 0;
            setConnStatus('live');
        } else {
            state.backoff = Math.min(state.backoff + 1, 5);
            if (r.status === 503 && !state.data) {
                setConnStatus('connecting');
            } else {
                setConnStatus('offline', `Сервер вернул ошибку HTTP ${r.status}. Повторная попытка автоматически…`);
            }
        }
    } catch (e) {
        state.backoff = Math.min(state.backoff + 1, 5);
        setConnStatus('offline', 'Потеряна связь с сервером SysInfoGo. Показаны последние полученные данные.');
    } finally {
        state.inFlight = false;
    }
}

let pollTimer = null;
function scheduleNext() {
    clearTimeout(pollTimer);
    pollTimer = setTimeout(loop, state.intervalMs * (1 + state.backoff));
}

function loop() {
    tick().finally(scheduleNext);
}

document.addEventListener('DOMContentLoaded', async () => {
    $('#modal-close').addEventListener('click', closeModal);
    $('#modal-overlay').addEventListener('click', closeModal);
    $('#btn-diagnostic').addEventListener('click', openDiagnostic);
    $('#btn-power').addEventListener('click', () => openPower(7));
    $('#btn-retry').addEventListener('click', () => { state.backoff = 0; tick(); });

    const injectedLocale = $('#injected-locale')?.textContent.trim();
    if (injectedLocale) {
        try { DICT = JSON.parse(injectedLocale); translateStaticDOM(); } catch (e) { /* optional */ }
    }

    const injected = $('#injected-data')?.textContent.trim();
    if (injected) {
        state.isStatic = true;
        setConnStatus('static');
        try {
            const d = JSON.parse(injected);
            state.data = d;
            render(d);
        } catch (e) {
            $('#loading-state').replaceChildren(el('p', { class: 'color-danger', text: 'Не удалось прочитать встроенные данные отчёта.' }));
        }
        return;
    }

    try {
        const r = await fetch('api/locale');
        if (r.ok) { DICT = await r.json(); translateStaticDOM(); }
    } catch (e) { /* offline dictionary is optional */ }

    $('#export-buttons').classList.remove('hidden');
    setConnStatus('connecting');
    loop();
    document.addEventListener('visibilitychange', () => { if (!document.hidden) tick(); });
});
