// meshsim 网页控制台前端逻辑（原生 JS，无外部依赖）。
let SNAP = null;
let selectedStation = null;
let selectedDocSvc = null;

const $ = (id) => document.getElementById(id);
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, c =>
  ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const fmtBytes = (n) => n >= 1048576 ? (n / 1048576).toFixed(2) + " MB"
  : n >= 1024 ? (n / 1024).toFixed(1) + " KB" : n + " B";
const fmtTime = (iso) => iso ? iso.replace("T", " ").slice(5, 16) : "-";
const stationName = (id) => (SNAP.stations.find(s => s.id === id) || {}).name || id;

async function refresh() {
  try {
    SNAP = await (await fetch("/api/snapshot")).json();
    render();
  } catch (e) {
    console.error(e);
  }
}

function render() {
  $("vtime").textContent = fmtTime(SNAP.now);
  renderCards();
  renderLinks();
  renderServices();
  renderRoutes();
  renderChanges();
  renderCompare();
  renderMap();
  renderTraffic();
  renderDocsList();
  renderDocPanel();
}

// ---------- 顶部统计卡 ----------
function renderCards() {
  const g = SNAP.globalStats;
  const crossRate = g.crossAttempts ? (100 * g.crossSuccess / g.crossAttempts).toFixed(2) : "0.00";
  const allRate = g.attempts ? (100 * g.success / g.attempts).toFixed(2) : "0.00";
  const cards = [
    ["服务总数", SNAP.services.length],
    ["实例总数", SNAP.services.reduce((n, s) => n + Object.values(s.stationInstances).flat().length, 0)],
    ["调用程序", SNAP.programs.length],
    ["累计调用", g.attempts],
    ["整体成功率", allRate + "%"],
    ["跨站成功率", crossRate + "%"],
    ["跨站原始流量", fmtBytes(g.crossRawBytes)],
    ["压缩后实际传输", fmtBytes(g.crossCompressed)],
    ["演练中服务", Object.keys(SNAP.drills).length],
  ];
  $("globalCards").innerHTML = cards.map(([k, v]) =>
    `<div class="card"><div class="k">${esc(k)}</div><div class="v">${esc(v)}</div></div>`).join("");
}

// ---------- 链路控制 ----------
function renderLinks() {
  const rows = SNAP.links.map(l => {
    const st = SNAP.linkStats[l.from + "->" + l.to];
    const stat = st ? `${st.attempts} 次 / 成功率 ${st.attempts ? (100 * st.success / st.attempts).toFixed(1) : "0.00"}%` : "-";
    return `<tr>
      <td>${esc(stationName(l.from))} → ${esc(stationName(l.to))}</td>
      <td>
        <div class="link-ctrl">
          <input type="number" value="${l.latencyMs}" data-from="${l.from}" data-to="${l.to}" class="latInput"> ms
          <button class="act gray latBtn" data-from="${l.from}" data-to="${l.to}">设置延迟</button>
        </div>
      </td>
      <td>${l.partition ? '<span class="tag bad">已断开</span>' : '<span class="tag ok">连通</span>'}</td>
      <td>
        <button class="act ${l.partition ? "" : "danger"} partBtn"
          data-from="${l.from}" data-to="${l.to}" data-part="${l.partition ? "false" : "true"}">
          ${l.partition ? "恢复连通" : "断开链路"}</button>
      </td>
      <td class="muted">${esc(stat)}</td>
    </tr>`;
  }).join("");
  $("linkTable").innerHTML =
    `<tr><th>有向链路</th><th>延迟</th><th>状态</th><th>操作</th><th>累计流量</th></tr>` + rows;

  document.querySelectorAll(".latBtn").forEach(btn => btn.onclick = () => {
    const input = document.querySelector(`.latInput[data-from="${btn.dataset.from}"][data-to="${btn.dataset.to}"]`);
    postJSON("/api/link", { from: btn.dataset.from, to: btn.dataset.to, latencyMs: Number(input.value) });
  });
  document.querySelectorAll(".partBtn").forEach(btn => btn.onclick = () =>
    postJSON("/api/link", { from: btn.dataset.from, to: btn.dataset.to, partition: btn.dataset.part === "true" }));
}

// ---------- 服务/实例/公开 ----------
function renderServices() {
  // 负责人下拉（保留当前选择）。
  const ownerSel = $("ownerFilter");
  const curOwner = ownerSel.value;
  ownerSel.innerHTML = '<option value="">全部负责人</option>' +
    SNAP.owners.map(o => `<option ${o === curOwner ? "selected" : ""}>${esc(o)}</option>`).join("");

  const kw = $("svcFilter").value.trim().toLowerCase();
  const owner = ownerSel.value;
  const onlyConflict = $("onlyConflict").checked;

  const list = SNAP.services.filter(s => {
    if (kw && !s.name.toLowerCase().includes(kw)) return false;
    if (owner) {
      const owners = new Set(Object.values(s.stationPubs).map(p => p.owner));
      if (!owners.has(owner)) return false;
    }
    if (onlyConflict && !Object.values(s.stationPubs).some(p => p.isConflict)) return false;
    return true;
  });

  const head = `<tr>
    <th>服务</th>
    ${SNAP.stations.map(st => `<th>${esc(st.name)}<br><span class="muted">实例 / 公开</span></th>`).join("")}
    <th>基准站</th><th>负责人 / 用途</th><th>压缩</th><th>最近变化</th><th>演练</th></tr>`;

  const rows = list.map(s => {
    const cells = SNAP.stations.map(st => {
      const insts = s.stationInstances[st.id] || [];
      const pub = s.stationPubs[st.id];
      const instHtml = insts.length
        ? insts.map(i => `<span class="pill ${i.healthy ? "" : "tag bad"}">${esc(i.machine)} ${i.healthy ? "✓" : "✗"}</span>`).join("")
        : '<span class="muted">无实例</span>';
      let pubHtml = '<span class="muted">未公开</span>';
      if (pub) {
        const cls = pub.isConflict ? "bad" : pub.isCanonical ? "ok" : "info";
        pubHtml = `<div style="margin-top:4px"><span class="tag ${cls}">
          ${pub.port}/${esc(pub.protocol)}${pub.isCanonical ? " 基准" : pub.isConflict ? " 冲突" : ""}</span></div>`;
        if (pub.isConflict) pubHtml += `<div class="muted" style="color:#ff9aa8">${esc(pub.conflictMsg)}</div>`;
      }
      return `<td><div>${instHtml}</div>${pubHtml}</td>`;
    }).join("");
    const owners = [...new Set(Object.values(s.stationPubs).map(p => p.owner))].join("、");
    const purpose = Object.values(s.stationPubs)[0]?.purpose || "";
    const drill = SNAP.drills[s.name];
    return `<tr>
      <td class="svcname">${esc(s.name)}<br><span class="muted">${s.payloadKb} KB/次</span></td>
      ${cells}
      <td>${s.canonicalStation ? esc(stationName(s.canonicalStation)) : '<span class="muted">-</span>'}</td>
      <td>${esc(owners)}<br><span class="muted">${esc(purpose)}</span></td>
      <td>${s.compressible ? '<span class="tag ok">可压缩</span>' : '<span class="tag info">不压缩</span>'}</td>
      <td class="muted">${s.lastChange ? fmtTime(s.lastChange.time) + " " + esc(s.lastChange.kind) : "-"}</td>
      <td>${drill ? `<span class="tag warn">→${esc(stationName(drill.stationId))}</span>` : renderDrillBtns(s)}</td>
    </tr>`;
  }).join("");
  $("svcTable").innerHTML = head + rows;

  document.querySelectorAll(".drillBtn").forEach(b => b.onclick = () =>
    postJSON("/api/drill", { action: "set", service: b.dataset.svc, station: b.dataset.st, reason: "网页手动演练" }));
}

function renderDrillBtns(s) {
  return SNAP.stations.map(st =>
    `<button class="act drillBtn" data-svc="${esc(s.name)}" data-st="${st.id}">→${esc(st.id)}</button>`).join(" ");
}

// ---------- 路由表 ----------
function renderRoutes() {
  const head = `<tr><th>调用站</th><th>调用程序</th><th>目标服务</th><th>当前发往</th>
    <th>实例 / 机器</th><th>类型</th><th>路由理由</th></tr>`;
  const rows = SNAP.routes.map(r => {
    const d = r.decision;
    const target = d.err
      ? `<span class="tag bad">调用失败</span>`
      : esc(stationName(d.toStation));
    const inst = d.instance ? `${esc(d.instance.id)}<br><span class="muted">${esc(d.instance.machine)}</span>` : '<span class="muted">-</span>';
    const type = d.crossSite ? '<span class="tag warn">跨站</span>' : '<span class="tag local">本地</span>';
    const reasonMap = {
      LOCAL_FIRST: "本地优先", CANONICAL_PUBLICATION: "基准公开站",
      NEAREST_HEALTHY_PUBLICATION: "最近可达公开站", DRILL_OVERRIDE: "演练强制指向",
    };
    const reason = d.err
      ? `<span style="color:#ff9aa8">${esc(d.err)} ${esc(d.errDetail || "")}</span>`
      : esc(reasonMap[d.reason] || d.reason);
    return `<tr>
      <td>${esc(stationName(r.stationId))}</td>
      <td>${esc(r.programName)}<br><span class="muted mono">${esc(r.programId)}</span></td>
      <td class="svcname">${esc(r.service)}</td>
      <td>${target}</td><td>${inst}</td><td>${type}</td><td>${reason}</td>
    </tr>`;
  }).join("");
  $("routeTable").innerHTML = head + rows;
}

// ---------- 变化历史 ----------
function renderChanges() {
  const head = `<tr><th>时间</th><th>服务</th><th>站</th><th>类型</th><th>详情</th></tr>`;
  const rows = SNAP.changes.map(c => `<tr>
    <td class="mono">${fmtTime(c.time)}</td><td class="svcname">${esc(c.service)}</td>
    <td>${esc(stationName(c.stationId))}</td><td><span class="tag info">${esc(c.kind)}</span></td>
    <td class="muted">${esc(c.detail)}</td></tr>`).join("");
  $("changeTable").innerHTML = head + rows;
}

// ---------- 三站并排对比（需求 5）----------
function renderCompare() {
  const head = `<tr><th>服务</th>
    ${SNAP.stations.map(st => `<th>${esc(st.name)}</th>`).join("")}
    <th>最近一次变化</th></tr>`;
  const rows = SNAP.services.map(s => {
    const cells = SNAP.stations.map(st => {
      const insts = s.stationInstances[st.id] || [];
      const pub = s.stationPubs[st.id];
      const machines = [...new Set(insts.map(i => i.machine))];
      const healthy = insts.filter(i => i.healthy).length;
      let pubLine = "未公开";
      if (pub) {
        const cls = pub.isConflict ? "bad" : pub.isCanonical ? "ok" : "info";
        pubLine = `<span class="tag ${cls}">${pub.port}/${esc(pub.protocol)}</span>`;
        if (pub.isConflict) pubLine += ` <span style="color:#ff9aa8">${esc(pub.conflictMsg)}</span>`;
      }
      return `<td>
        <div><b>${insts.length}</b> 个实例（健康 ${healthy}） · ${pubLine}</div>
        <div class="muted" style="margin-top:3px">${machines.length ? machines.map(m => `<span class="pill">${esc(m)}</span>`).join("") : "—"}</div>
      </td>`;
    }).join("");
    const lc = s.lastChange;
    return `<tr><td class="svcname">${esc(s.name)}</td>${cells}
      <td class="muted">${lc ? fmtTime(lc.time) + " " + esc(lc.kind) : "-"}</td></tr>`;
  }).join("");
  $("compareTable").innerHTML = head + rows;
}

// ---------- 三站地图（需求 6）----------
function renderMap() {
  const svg = $("mapSvg");
  let html = "";
  // 链路。
  SNAP.links.forEach(l => {
    const a = SNAP.stations.find(s => s.id === l.from);
    const b = SNAP.stations.find(s => s.id === l.to);
    if (!a || !b) return;
    const mx = (a.x + b.x) / 2, my = (a.y + b.y) / 2;
    html += `<line class="link-line ${l.partition ? "down" : ""}" x1="${a.x}" y1="${a.y}" x2="${b.x}" y2="${b.y}"/>`;
    html += `<text class="link-label" x="${mx}" y="${my - 1.2}">${l.partition ? "断网" : l.latencyMs + "ms"}</text>`;
  });
  // 站点。
  SNAP.stations.forEach(st => {
    html += `<g class="station-node ${selectedStation === st.id ? "sel" : ""}" data-st="${st.id}">
      <circle cx="${st.x}" cy="${st.y}" r="5.2"></circle>
      <text x="${st.x}" y="${st.y + 1.4}">${esc(st.name)}</text></g>`;
  });
  svg.innerHTML = html;
  svg.querySelectorAll(".station-node").forEach(n => n.onclick = () => {
    selectedStation = n.dataset.st;
    renderMap();
    renderMapDetail();
  });
  renderMapDetail();
}

function renderMapDetail() {
  const box = $("mapDetail");
  if (!selectedStation) {
    box.innerHTML = '<p class="hint">点击地图上的站点，查看它公开了哪些服务、本站程序又在调用哪些别的站的服务。</p>';
    return;
  }
  const st = SNAP.stations.find(s => s.id === selectedStation);
  // 本站公开的服务。
  const published = SNAP.services.filter(s => s.stationPubs[selectedStation]);
  // 本站程序的依赖中，实际被路由到外站的服务（来自路由表）。
  const outbound = SNAP.routes
    .filter(r => r.stationId === selectedStation && r.decision.crossSite && !r.decision.err)
    .reduce((m, r) => {
      const key = r.service + "@" + r.decision.toStation;
      if (!m.has(key)) m.set(key, { svc: r.service, to: r.decision.toStation, prog: new Set() });
      m.get(key).prog.add(r.programName);
      return m;
    }, new Map());

  box.innerHTML = `
    <h3 style="margin-top:0">${esc(st.name)}（${esc(st.region)}）</h3>
    <h4>本站对外公开的服务（${published.length}）</h4>
    <ul>${published.map(s => {
      const p = s.stationPubs[selectedStation];
      const tag = p.isConflict ? '<span class="tag bad">冲突</span>'
        : p.isCanonical ? '<span class="tag ok">基准</span>' : '<span class="tag info">公开</span>';
      return `<li><b>${esc(s.name)}</b> ${tag} <span class="muted">${p.port}/${esc(p.protocol)} · 负责人 ${esc(p.owner)}</span></li>`;
    }).join("") || "<li class='muted'>无</li>"}</ul>
    <h4>本站程序正在调用的外站服务（${outbound.size}）</h4>
    <ul>${[...outbound.values()].map(o =>
      `<li><b>${esc(o.svc)}</b> → ${esc(stationName(o.to))}
        <span class="muted">（${[...o.prog].map(esc).join("、")}）</span></li>`).join("") || "<li class='muted'>当前无跨站调用</li>"}</ul>`;
}

// ---------- 流量与压缩（需求 4）----------
function renderTraffic() {
  const head = `<tr><th>服务</th><th>跨站调用</th><th>跨站成功</th><th>压缩前流量</th>
    <th>实际传输</th><th>节省</th><th>压缩率</th><th>本地调用</th></tr>`;
  const rows = SNAP.services.filter(s => s.stats && s.stats.crossAttempts > 0).map(s => {
    const st = s.stats;
    const saved = st.crossRawBytes - st.crossCompressed;
    const ratio = st.crossRawBytes ? (100 * st.crossCompressed / st.crossRawBytes).toFixed(1) : "-";
    return `<tr>
      <td class="svcname">${esc(s.name)} ${s.compressible ? '<span class="tag ok">可压缩</span>' : ""}</td>
      <td>${st.crossAttempts}</td><td>${st.crossSuccess}</td>
      <td>${fmtBytes(st.crossRawBytes)}</td>
      <td>${fmtBytes(st.crossCompressed)}</td>
      <td style="color:#6ee7a8">${fmtBytes(saved)}</td>
      <td>${s.compressible ? ratio + "%" : "100%（不压缩）"}</td>
      <td class="muted">${st.localAttempts}（成功 ${st.localSuccess}）</td>
    </tr>`;
  }).join("");
  $("trafficTable").innerHTML = head + (rows || `<tr><td colspan="8" class="muted">暂无跨站调用</td></tr>`);

  const ch = `<tr><th>时间</th><th>调用方</th><th>服务</th><th>走向</th><th>结果</th>
    <th>RTT</th><th>原始/传输字节</th></tr>` +
    SNAP.recentCalls.map(r => `<tr>
      <td class="mono">${fmtTime(r.time)}</td>
      <td>${esc(r.callerProg)}</td>
      <td class="svcname">${esc(r.service)}</td>
      <td>${esc(stationName(r.fromStation))} → ${r.success ? esc(stationName(r.toStation)) : "-"}
        ${r.crossSite ? '<span class="tag warn">跨站</span>' : '<span class="tag local">本地</span>'}</td>
      <td>${r.success ? '<span class="tag ok">成功</span>' : `<span class="tag bad">${esc(r.err)}</span>`}</td>
      <td>${r.rttMs} ms</td>
      <td class="mono">${fmtBytes(r.rawBytes)} / ${fmtBytes(r.compressedBytes)}
        ${r.compressed ? '<span class="tag ok">gzip</span>' : ""}</td>
    </tr>`).join("");
  $("callsTable").innerHTML = ch;
}

// ---------- 文档与在线试调（需求 7）----------
function renderDocsList() {
  const kw = ($("docFilter").value || "").toLowerCase();
  const services = SNAP.services.filter(s => Object.keys(s.stationPubs).length > 0 &&
    (!kw || s.name.toLowerCase().includes(kw)));
  $("docList").innerHTML = services.map(s => {
    const conflict = Object.values(s.stationPubs).some(p => p.isConflict);
    return `<li class="${selectedDocSvc === s.name ? "sel" : ""}" data-svc="${esc(s.name)}">
      <b>${esc(s.name)}</b> ${conflict ? '<span class="tag bad">冲突</span>' : ""}
      <div class="muted">${esc(Object.values(s.stationPubs)[0]?.purpose || "")}</div></li>`;
  }).join("");
  document.querySelectorAll("#docList li").forEach(li => li.onclick = () => {
    selectedDocSvc = li.dataset.svc;
    renderDocsList();
    renderDocPanel();
  });
}

function renderDocPanel() {
  const panel = $("docPanel");
  if (!selectedDocSvc) return;
  const s = SNAP.services.find(x => x.name === selectedDocSvc);
  if (!s) return;
  const pubs = Object.values(s.stationPubs).sort((a, b) =>
    (b.isCanonical ? 1 : 0) - (a.isCanonical ? 1 : 0));
  const canonical = pubs.find(p => p.isCanonical) || pubs[0];

  panel.innerHTML = `
    <h3 style="margin-top:0">${esc(s.name)}
      ${s.compressible ? '<span class="tag ok">跨站响应可压缩</span>' : ""}
      <span class="tag info">${s.payloadKb} KB/次</span></h3>
    <div class="row"><b>负责人：</b>${esc(canonical.owner)}</div>
    <div class="row"><b>用途：</b>${esc(canonical.purpose)}</div>
    <div class="row"><b>基准公开：</b>${esc(stationName(canonical.stationId))}
      <span class="pill mono">${canonical.port}/${esc(canonical.protocol)}</span></div>
    <div class="row"><b>调用示例：</b><pre class="preview">${esc(canonical.example)}</pre></div>
    <div class="row"><b>参数说明：</b><pre class="preview">${esc(canonical.params)}</pre></div>
    <div class="row"><b>各站公开：</b>
      <table class="grid" style="margin-top:6px">
        <tr><th>站</th><th>端口/协议</th><th>状态</th><th>负责人</th></tr>
        ${pubs.map(p => `<tr><td>${esc(stationName(p.stationId))}</td>
          <td class="mono">${p.port}/${esc(p.protocol)}</td>
          <td>${p.isConflict ? `<span class="tag bad">冲突：${esc(p.conflictMsg)}</span>`
            : p.isCanonical ? '<span class="tag ok">基准</span>' : '<span class="tag info">一致</span>'}</td>
          <td>${esc(p.owner)}</td></tr>`).join("")}
      </table>
    </div>
    <h4>对着真实服务试调一次</h4>
    <div class="formline">
      <label>调用站</label>
      <select id="tryStation">${SNAP.stations.map(st => `<option value="${st.id}">${esc(st.name)}</option>`).join("")}</select>
      <label>调用程序</label>
      <select id="tryProg"></select>
    </div>
    <div class="formline">
      <label>参数 q</label><input id="pQ" value="m31" style="width:110px">
      <label>ra</label><input id="pRa" value="10.68" style="width:90px">
      <label>dec</label><input id="pDec" value="41.27" style="width:90px">
      <label>range</label><input id="pRange" value="60" style="width:70px">
      <button class="act" id="tryBtn">发起试调</button>
    </div>
    <div id="tryResult"></div>`;

  const progSel = $("tryProg");
  const fillProgs = () => {
    const st = $("tryStation").value;
    progSel.innerHTML = SNAP.programs.filter(p => p.stationId === st)
      .map(p => `<option value="${p.id}">${esc(p.name)}</option>`).join("");
  };
  fillProgs();
  $("tryStation").onchange = fillProgs;
  $("tryBtn").onclick = doTry;
}

async function doTry() {
  const body = {
    fromStation: $("tryStation").value,
    programId: $("tryProg").value,
    service: selectedDocSvc,
    params: { q: $("pQ").value, ra: $("pRa").value, dec: $("pDec").value, range: $("pRange").value },
  };
  const res = await postJSON("/api/try", body, true);
  const box = $("tryResult");
  if (!res.record.success) {
    box.innerHTML = `<div style="color:#ff9aa8;margin-top:10px">❌ 调用失败：${esc(res.record.err)}
      （${esc(res.record.errDetail || "")}）</div>`;
    return;
  }
  const r = res.record;
  box.innerHTML = `
    <div style="margin-top:10px">
      <span class="tag ok">成功</span>
      发往 <b>${esc(stationName(r.toStation))}</b> 的 ${esc(r.machine)}，
      RTT ${r.rttMs} ms，${r.crossSite ? '<span class="tag warn">跨站</span>' : '<span class="tag local">本地</span>'}
      ${r.compressed ? '<span class="tag ok">已 gzip 压缩</span>' : ""}
    </div>
    <div class="mono muted" style="margin:6px 0">
      原始 ${fmtBytes(res.rawLen)}，实际传输 ${fmtBytes(res.compressedLen || res.rawLen)}，
      响应哈希 ${r.responseHash}</div>
    <pre class="preview">${esc(res.rawPreview)}${res.rawLen > 2048 ? "\n…（仅预览前 2KB，完整 " + res.rawLen + " 字节）" : ""}</pre>`;
}

// ---------- 通用 ----------
async function postJSON(url, body, raw = false) {
  const resp = await fetch(url, {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  });
  if (!resp.ok) {
    alert(await resp.text());
    return null;
  }
  return raw ? resp.json() : (refresh(), resp.json());
}

// Tab 切换。
document.querySelectorAll("nav.tabs button").forEach(b => b.onclick = () => {
  document.querySelectorAll("nav.tabs button").forEach(x => x.classList.remove("on"));
  document.querySelectorAll(".tab").forEach(x => x.classList.remove("on"));
  b.classList.add("on");
  $("tab-" + b.dataset.tab).classList.add("on");
});

// 过滤事件。
["svcFilter", "ownerFilter", "onlyConflict", "docFilter"].forEach(id =>
  $(id).addEventListener("input", render));
$("ownerFilter").addEventListener("change", render);
$("onlyConflict").addEventListener("change", render);

// 倍速与演练恢复。
[["rate0", 0], ["rate60", 60], ["rate300", 300], ["rate1800", 1800]].forEach(([id, rate]) =>
  $(id).onclick = () => {
    postJSON("/api/rate", { rate });
    document.querySelectorAll(".hinfo button[id^=rate]").forEach(b => b.classList.remove("on"));
    $(id).classList.add("on");
  });
$("clearDrills").onclick = () => postJSON("/api/drill", { action: "clearAll" });

refresh();
setInterval(refresh, 2000);
