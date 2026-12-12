"use strict";

// Keep the window binding fixed for this page, including write confirmations.
const windowID = location.hash.startsWith("#window=") ? location.hash.slice(8) || "invalid" : "";
const workspaceHeaders = windowID ? {"X-OPCUA-Window":windowID} : {};

// All device operations still pass through app.js and the shared Controller.
// Menus use the current selection and the same filtered snapshot as the views.
function createWorkspace({
  $, make, text, val, action, activateTab, notice, readNodes, updateNodeCount,
  stageWrite, displayValue, hasIssue, applyTheme, resetResultPage,
  snapshot, cancelRead, poll, resetNodes,
}) {
  const one = selector => document.querySelector(selector);
  const operations = one(".operations"), modal = $("tool-dialog");
  const body = $("tool-body"), menu = $("commands");
  const json = value => JSON.stringify(value, null, 2);
  const id = r => r.address?.node_id || "";
  const type = r => r.value?.type || r.data_type || r.address?.type || "";
  const access = r => ({READ:"只读",READ_WRITE:"读写",WRITE:"只写",NONE:"无权限"})[r.access] || "未知";
  const code = r => r.quality === "UNKNOWN" || r.status_code == null ? "" :
    "0x" + (Number(r.status_code) >>> 0).toString(16).toUpperCase().padStart(8,"0");
  const profileFields = ["target","policy","mode","timeout","auto-reconnect","auto-full"];
  let results = [], selectedID = "", generation, exact = false, exactNode = false;
  let range = 10, viewToken = 0, lastRelease, lastPackets = [], activeMenu;
  let importTask;
  const openBranches = new Set();
  const pick = () => {
    const item = (snapshot().results || []).find(r => id(r) === selectedID);
    if (!item) throw Error("请先点击点位名称选择点位。");
    return item;
  };
  function select(r) { selectedID = id(r); }
  function report(error) {
    if (modal.open) text("tool-error", error.message);
    else notice(error.message);
  }
  function run(fn) {
    return () => {
      try { Promise.resolve(fn()).catch(report); } catch (error) { report(error); }
    };
  }
  function button(label, fn, cls = "button secondary") {
    const b = make("button", label, cls);
    b.type = "button";
    b.onclick = run(fn);
    return b;
  }
  function show(title, ...children) {
    text("tool-title", title);
    text("tool-error", "");
    body.replaceChildren(...children);
    if (!modal.open) modal.showModal();
    body.scrollTop = 0;
  }
  $("tool-close").onclick = () => modal.close();
  const pre = value => make("pre", typeof value === "string" ? value : json(value));
  function copy(value) {
    if (!navigator.clipboard) return show("请选中并复制",pre(value));
    return navigator.clipboard.writeText(value).catch(() => show("请选中并复制",pre(value)));
  }
  function save(blob, filename) {
    const link = make("a");
    link.href = URL.createObjectURL(blob);
    link.download = filename;
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 30000);
  }
  function csv(name, rows) {
    const quote = v => {
      const s = String(v ?? "");
      const safe = /^-?\d{16,}$/.test(s) || /^[\t\r\n ]*[=+@-]/.test(s) && !/^-?\d+(\.\d+)?$/.test(s) ? "'"+s : s;
      return '"' + safe.replaceAll('"','""') + '"';
    };
    save(new Blob(["\uFEFF",rows.map(row => row.map(quote).join(",")).join("\r\n")],
      {type:"text/csv;charset=utf-8"}), name+".csv");
  }
  async function tool(op, payload = {}, signal) {
    const upload = op === "import";
    const res = await fetch("/api/workspace/" + op, {
      method:"POST", signal,
      headers:{...workspaceHeaders,"Content-Type":upload ? "application/octet-stream" : "application/json"},
      body:upload ? payload : JSON.stringify(payload),
    });
    if (op === "export" && res.ok) return res.blob();
    const data = await res.json();
    if (!res.ok || data.error) throw Error(data.error || "服务请求失败");
    return data.data;
  }
  function pointRequest() {
    return {nodes:readNodes(), type:val("read-kind"), count:Number(val("read-count"))};
  }
  for (const option of $("write-type").options) $("read-kind").append(option.cloneNode(true));
  function sync(next) {
    if (next.generation !== generation) {
      generation = next.generation;
      selectedID = "";
      openBranches.clear();
    }
    updateRoots(next);
    $("search-nodes").disabled = next.state !== "connected";
    $("refresh-start").title = "周期刷新结果列表中的点位";
    $("poll-indicator").title = next.auto_refresh ? "刷新现有结果" : "批量轮询";
  }
  function expand(value = true) {
    operations.hidden = !value;
    one(".workspace-grid").classList.toggle("folded", !value);
    text("fold", value ? "收起参数" : "展开参数");
    $("fold").setAttribute("aria-expanded", String(value));
  }
  $("fold").onclick = () => expand(operations.hidden);
  const drafts = {batch:"", single:""};
  let activeMode = val("read-mode");
  function swapMode() {
    drafts[activeMode] = val("read-nodes");
    activeMode = val("read-mode");
    $("read-nodes").value = drafts[activeMode];
    updateNodeCount();
  }
  $("read-mode").onchange = swapMode;
  function mode(single) {
    expand();
    $("read-mode").value = single ? "single" : "batch";
    swapMode();
    $("read-nodes").focus();
  }
  function matcher(input) {
    let term = input.trim().replace(/^ns＝/,"ns=").replace(/；([isgb])[=＝]/,";$1=");
    if (!term) return () => true;
    if (exact) {
      term = term.replace(/^(\d+)::([isgb])::(.+)::[^:]+$/, "ns=$1;$2=$3");
      return r => [id(r), id(r).replace(/^(?:ns=\d+;)?[isgb]=/,""), r.display_name].includes(term);
    }
    const terms = term.toLowerCase().split(/\s+/);
    return r => {
      const fields = [id(r),r.display_name,(r.path || []).join("/"),r.quality,
        type(r),displayValue(r.value),r.error].map(v => String(v ?? "").toLowerCase());
      return terms.every(t => fields.some(v => v.includes(t)));
    };
  }
  function quality(r, filter) {
    switch (filter) {
      case "all": return true;
      case "issues": return hasIssue(r);
      case "不存在": return [0x80330000,0x80340000].includes(r.status_code);
      case "可写（控制点位）": return ["READ_WRITE","WRITE"].includes(r.access);
      case "含中文": return /[\u3400-\u9fff]/.test(id(r));
      case "请求失败": return r.execution === "REQUEST_FAILED";
      case "解析/类型错误": return ["TYPE_MISMATCH","PARSE_FAILED"].includes(r.execution);
      case "未读取": return r.execution === "NOT_READ";
      default: return (r.quality || "UNKNOWN").toUpperCase() === filter;
    }
  }
  function setFilter(name) {
    $("quality-filter").value = name;
    activateTab("results");
    resetResultPage();
  }
  const qualityButtons = ["all","GOOD","BAD","UNCERTAIN","UNKNOWN"].map(name => {
    const b = button("", () => setFilter(name), "quality-filter");
    b.dataset.name = name;
    $("quality-strip").append(b);
    return b;
  });
  function summarize(items, counts) {
    results = items;
    for (const b of qualityButtons) {
      const name = b.dataset.name;
      b.textContent = (name === "all" ? "全部" : name) + " " + counts[name];
      b.setAttribute("aria-pressed", String(val("quality-filter") === name));
    }
  }
  function details(r) {
    select(r);
    const suggestion=make("small","正在校验属性标识…");
    tool("verify-identifier",{...indexRequest([r]),name:val("read-mode")==="single" ? readNodes()[0] || "" : ""})
      .then(data=>suggestion.textContent=data).catch(err=>suggestion.textContent=err.message);
    show("点位诊断", make("strong", r.display_name || id(r)), suggestion, pre(r),
      button("复制诊断", () => copy(json(r))),
      button("写入选中点位", () => { modal.close(); stageWrite(pick()); }),
      button("填入单点读取", () => {
        modal.close();
        mode(true);
        $("read-nodes").value = id(r);
        $("read-kind").value = type(r) || "Auto";
        if (!val("read-kind")) $("read-kind").value = "Auto";
        $("read-count").value = r.address?.count || 1;
        updateNodeCount();
      }));
  }
  function view(name) {
    $("view").value = name;
    activateTab("results");
    resetResultPage();
  }
  $("view").onchange = resetResultPage;
  function plot(samples, container) {
    if (!samples.length) return container.append(make("small","暂无数值样本"));
    const values = samples.map(s => s.Value);
    const low = values.reduce((a,b) => Math.min(a,b)), high = values.reduce((a,b) => Math.max(a,b));
    const canvas = make("canvas");
    canvas.width = 520;
    canvas.height = 110;
    const ctx = canvas.getContext("2d");
    ctx.strokeStyle = getComputedStyle(document.documentElement).getPropertyValue("--primary").trim();
    ctx.lineWidth = 3;
    const start = Date.parse(samples[0].Time);
    const span = Math.max(1,Date.parse(samples[samples.length-1].Time)-start);
    samples.forEach((s,i) => {
      const x = 4 + 512 * (Date.parse(s.Time)-start) / span;
      const y = high === low ? 55 : 102 - 94 * (s.Value-low)/(high-low);
      if (i) ctx.lineTo(x,y); else ctx.moveTo(x,y);
      if (samples.length === 1) ctx.lineTo(x+4,y);
    });
    ctx.stroke();
    container.append(canvas,make("small","最低 "+low+"　最高 "+high+"　"+samples.length+" 个样本"),
      button("放大趋势与样本", () => {
        const full=make("div"), large=canvas.cloneNode();
        large.getContext("2d").drawImage(canvas,0,0);
        const data=samples.map(s=>s.Time+"\t"+s.Value).join("\n");
        full.append(large);
        show("历史样本",full,button("复制样本",()=>copy(data)),pre(data));
      },"row-action"));
  }
  function renderView(rows) {
    const target = $("alternate"), kind = val("view"), token = ++viewToken;
    const table = kind === "表格" || !rows.length;
    target.hidden = table;
    one(".table-wrap").hidden = !table;
    target.replaceChildren();
    if (table) return;
    target.className = kind === "树状" ? "tree" : "cards";
    const groups = new Map(), charts = [];
    for (const r of rows) {
      let parent = target;
      if (kind === "树状") {
        const parts = id(r).split(/[./]/).slice(0,-1);
        const path = r.path?.length ? r.path : (parts.length ? parts : ["未分组"]);
        let key = "";
        for (const folder of path.slice(0,32)) {
          key += "/"+folder;
          if (!groups.has(key)) {
            const branch = make("details");
            branch.open = !openBranches.has(key);
            branch.dataset.folder = key;
            branch.append(make("summary",folder));
            branch.ontoggle = () => {
              if (!branch.isConnected) return;
              if (branch.open) openBranches.delete(branch.dataset.folder);
              else openBranches.add(branch.dataset.folder);
            };
            groups.set(key,branch);
            parent.append(branch);
          }
          parent = groups.get(key);
        }
      }
      const card = make("article");
      card.append(button(r.display_name || id(r), () => details(r),"point-link"),
        make("small",id(r)), make("strong",displayValue(r.value)),
        make("small",[r.quality,code(r),access(r),r.error].filter(Boolean).join(" · ")));
      parent.append(card);
      if (kind === "趋势") charts.push([id(r),card]);
    }
    if (charts.length) {
      tool("trend",{ids:charts.map(c=>c[0]), minutes:range}).then(data => {
        if (token === viewToken) charts.forEach(([key,card])=>plot(data?.[key] || [],card));
      }).catch(e => { if (token === viewToken) target.prepend(make("p",e.message)); });
    }
  }
  function folders(open) {
    if (val("view") !== "树状") view("树状");
    one("#alternate").querySelectorAll("details").forEach(el => el.open = open);
  }
  function columns(r) {
    return [id(r),r.display_name,type(r),access(r),displayValue(r.value),r.quality,code(r),
      r.time,r.source_time,r.server_time,r.execution,r.error,r.task_id,r.scope,r.scope_complete];
  }
  const header = ["NodeID","名称","类型","读写","值","质量","状态码","读取时间","源时间","服务器时间","执行状态","错误","任务ID","范围","完整"];
  function exportRows() {
    return [["Endpoint",...header], ...results.map(r => [snapshot().target,...columns(r)])];
  }
  function indexRequest(rows) {
    const indexes = new Map((snapshot().results || []).map((r,i) => [r,i]));
    return {revision:snapshot().revision,indexes:rows.map(r => indexes.get(r))};
  }
  $("sheet").onchange = run(async () => {
    const file = $("sheet").files[0];
    if (!file) return;
    $("sheet").value = "";
    if (importTask) throw Error("正在导入属性表");
    if (file.size > 16*1024*1024) throw Error("请选择 16 MiB 以内的 xlsx 文件");
    if (!confirm("读取并验证 “"+file.name+"” 中的属性？这将停止当前轮询并更新结果。")) return;
    importTask = new AbortController();
    try {
      const n = await tool("import",file,importTask.signal);
      activateTab("results");
      show("导入完成",pre("已验证 "+n+" 个属性"));
    } finally { importTask = null; await poll(); }
  });
  function profiles() {
    return JSON.parse(localStorage.getItem("opcua-web-profiles") || "[]");
  }
  function saveProfile() {
    if (!val("target").trim() || /[@?#]/.test(val("target"))) throw Error("请输入不含凭据、查询或片段的地址。");
    const name = prompt("配置名称（不保存用户名、密码和密钥）",val("target"))?.trim();
    if (!name) return;
    const list = profiles();
    if (list.some(p=>p.name === name) && !confirm("覆盖同名配置？")) return;
    const fields = profileFields.map(k => $(k).type === "checkbox" ? $(k).checked : val(k));
    localStorage.setItem("opcua-web-profiles", JSON.stringify([{name,fields},...list.filter(p=>p.name!==name)]));
  }
  function clearSecrets() {
    for (const k of ["username","password","certificate","private-key","server-certificate"]) $(k).value = "";
  }
  function chooseProfile(remove) {
    const list = profiles();
    show(remove?"删除连接配置":"加载连接配置", ...list.map(p => button(p.name, () => {
      if (remove) {
        if (!confirm("删除 "+p.name+"？")) return;
        localStorage.setItem("opcua-web-profiles", JSON.stringify(list.filter(x=>x.name!==p.name)));
      } else {
        clearSecrets();
        profileFields.forEach((k,i) => {
          if ($(k).type === "checkbox") $(k).checked = p.fields[i];
          else $(k).value = p.fields[i];
        });
      }
      modal.close();
    })), ...(list.length ? [] : [pre("暂无已保存的连接配置")]));
  }
  function security() {
    one(".tool-menu").open = true;
    one(".advanced").open = true;
    $("timeout").focus();
  }
  function endpoints(list) {
    one(".tool-menu").open = false;
    show("发现端点", ...list.map(e => button([e.url,e.policy,e.mode].join(" · "), () => {
      clearSecrets();
      $("target").value=e.url;
      $("policy").value=e.policy;
      $("mode").value=e.mode;
      modal.close();
    })), ...(list.length ? [] : [pre("未发现端点")]));
  }
  const recentRoots = new Set(["i=85","ns=2"]);
  function resetBrowse() {
    resetNodes();
    recentRoots.add(val("browse-node"));
    updateRoots(snapshot());
  }
  function updateRoots(next) {
    const ids = new Set([...Array.from(recentRoots).slice(-12),...(next.server?.Namespaces || []).map((_,i)=>"ns="+i)]);
    $("roots").replaceChildren(...Array.from(ids, k=>new Option(k,k)));
  }
  $("search-nodes").onclick = run(async () => {
    resetBrowse();
    await action("search-nodes",{node:val("browse-node"),term:val("node-search"),exact:exactNode});
  });
  function useServer(target,policy,mode) {
    clearSecrets();
    $("target").value = target;
    if (policy && mode) { $("policy").value=policy; $("mode").value=mode; }
    modal.close();
    $("target").focus();
  }
  async function servers() {
    const list = await tool("connections") || [];
    const known = new Set([val("target"),snapshot().demo_target,...profiles().map(p=>p.fields[0]),...list.map(c=>c.Target)]);
    const search = make("input"), found = make("div",null,"choices");
    search.placeholder = "按地址或端口搜索";
    search.oninput = () => {
      const matches = [...known].filter(t=>t && t.toLowerCase().includes(search.value.trim().toLowerCase()));
      found.replaceChildren(...matches.map(t=>button(t,()=>useServer(t))));
      if (!matches.length) found.append(pre("没有匹配的地址"));
    };
    search.oninput();
    show("搜索已知服务器",make("small","来自当前地址、本机演示、连接配置和连接记录。选中后可发现端点。"),search,found);
  }
  async function records() {
    const list = await tool("connections") || [];
    show("连接记录", ...list.map(c => button(c.Time+" · "+c.Target+" · "+(c.OK?"成功":"失败"),
      () => show("连接详情",pre(c),
        button("填入连接栏",()=>useServer(c.Target,c.Policy,c.Mode)),
        button("查看会话日志与报文",async () => show("会话记录",pre(await tool("session",{session:c.Session}))))))),
      ...(list.length ? [] : [pre("暂无连接记录")]));
  }
  async function failed() {
    const list = await tool("failed") || [];
    show("失败批次证据", ...list.map(f => button(f.Name,async () =>
      show(f.Name,pre(await tool("failed",{name:f.Name}))))), ...(list.length ? [] : [pre("暂无失败批次")]));
  }
  async function packets() {
    lastPackets = await tool("packets") || [];
    return lastPackets;
  }
  async function communication() {
    const data=await packets(), filter=make("select"), search=make("input");
    for (const name of ["全部","异常","READ","WRITE","BROWSE"]) filter.append(new Option(name,name));
    filter.setAttribute("aria-label","报文类型");
    search.placeholder="按 NodeID 搜索";
    const stats=make("small"), list=make("div",null,"choices");
    let rows=[];
    function apply() {
      const term=search.value.trim().toLowerCase(), kind=filter.value;
      rows=data.filter(p=>(kind==="全部" || (kind==="异常" ? !!p.error || !["SUCCESS","SENT"].includes(p.status) :
        (p.operation || "").toUpperCase().includes(kind))) && (!term || (p.targets || []).some(t=>t.node_id?.toLowerCase().includes(term))));
      const times=rows.filter(p=>p.rtt>0).map(p=>p.rtt/1e6);
      stats.textContent=rows.length+" 条记录"+(times.length ? " · 平均 "+(times.reduce((a,b)=>a+b,0)/times.length).toFixed(2)+" ms · 最慢 "+Math.max(...times).toFixed(2)+" ms" : "");
      list.replaceChildren(...rows.map(p=>{
        const detail=make("details");
        detail.append(make("summary",[p.time,p.operation,p.direction,p.status].join(" · ")));
        detail.ontoggle=()=>{if(detail.open && detail.children.length===1) detail.append(pre(p));};
        return detail;
      }));
    }
    filter.onchange=search.oninput=apply;
    apply();
    show("通讯报文",filter,search,stats,button("导出筛选结果",()=>packetCSV(rows)),button("复制 JSON",()=>copy(json(rows))),list);
  }
  async function packetCSV(data) {
    const rows = (data || await packets()).map(p => [p.time,p.request_id,p.direction,p.operation,p.status,p.rtt,p.error,json(p.targets)]);
    csv("OPCUA-通信报文",[["时间","请求ID","方向","操作","状态","耗时 ns","错误","目标"],...rows]);
  }
  async function diagnose() {
    const now = new Date();
    const x=snapshot(), evidence={snapshot_id:String(now.getTime()),captured_at:now.toISOString(),source:"OPC UA Web",evidence:[]};
    const add=(kind,data)=>evidence.evidence.push({id:"E"+(evidence.evidence.length+1),kind,data});
    add("session",{state:x.state,target:x.target,error:x.last_error});
    const chosen=(x.results || []).find(r=>id(r)===selectedID);
    add("read_results",chosen ? [chosen] : results.slice(0,20));
    if (x.write_result) add("write_result",x.write_result);
    const events=await packets();
    if (events.length) add("service_events",events.slice(-8));
    const preview=pre(evidence);
    const reduce=button("仅保留连接和点位证据",()=>{
      evidence.evidence=evidence.evidence.slice(0,2);
      preview.textContent=json(evidence);
      reduce.disabled=true;
    });
    const key=make("input"), model=make("input"), question=make("textarea");
    key.type="password"; key.placeholder="DeepSeek API Key（不保存）"; key.autocomplete="off";
    model.value="deepseek-flash"; model.setAttribute("aria-label","模型");
    question.value="请分析连接状态、节点读写结果和下一步人工检查。";
    const submit=button("确认发送给 DeepSeek",async () => {
      if (!key.value || !question.value.trim()) throw Error("请填写 Key 和问题");
      if (!confirm("向 DeepSeek 发送上方证据和问题？可能包含设备数据。")) return;
      submit.disabled=true;
      const request = tool("ai",{approved:true,key:key.value,model:model.value,question:question.value,evidence});
      key.value="";
      try { const answer=await request; if (submit.isConnected && modal.open) show("AI 诊断结果",pre(answer)); }
      finally { submit.disabled=false; }
    },"button primary");
    show("AI 辅助诊断",make("p","请先核对证据。仅在确认后发送，可关闭取消。"),preview,reduce,model,key,question,submit);
  }
  async function windows(op, id="") {
    const res=await fetch("/api/windows/"+op,{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({id})});
    const data=await res.json();
    if (!res.ok || data.error) throw Error(data.error || "窗口操作失败");
    return data.data;
  }
  async function newWindow() {
    const tab=window.open("about:blank","_blank");
    if (!tab) throw Error("浏览器阻止了新窗口，请允许此站点弹出窗口。");
    tab.opener=null;
    try {
      const key=await windows("new");
      tab.location.replace("/#window="+key);
    } catch (err) {
      tab.close();
      throw err;
    }
  }
  async function manageWindows() {
    const list=await windows("list");
    show("独立连接窗口",make("p","关闭浏览器标签后，采集仍会继续。结束窗口将停止该窗口的采集并断开连接。"),
      ...list.map(w=>{
        const panel=make("div",null,"choices");
        panel.append(make("strong",[w.ID.slice(0,6),w.Target || "未连接",w.State].join(" · ")),
          button("打开",()=>window.open("/#window="+w.ID,"_blank","noopener")),
          button("结束窗口",async()=>{
            if(!confirm("停止此窗口的采集并断开连接？")) return;
            await windows("close",w.ID);
            if(w.ID===windowID) location.replace("/");
            else await manageWindows();
          }));
        return panel;
      }),...(list.length ? [] : [pre("当前没有独立窗口")]));
  }
  if (windowID) {
    document.title = "独立窗口 "+windowID.slice(0,6)+" · OPC UA";
    one(".workspace-name").textContent="独立窗口 "+windowID.slice(0,6);
  }
  function recordDirectory() {
    const path=snapshot().record_dir || "";
    const actions=[pre(path || "暂无目录"),button("复制路径",()=>copy(path)),button("查看历史日志",history),button("查看连接记录",records)];
    if (window.showDirectoryPicker) actions.push(button("选择本机记录目录查看文件",async()=>{
      const dir=await window.showDirectoryPicker({mode:"read"});
      const names=[];
      for await (const name of dir.keys()) names.push(name);
      show(dir.name,pre(names.sort().join("\n") || "空目录"));
    }));
    show("服务端记录目录",...actions);
  }
  function about() {
    show("关于 OPC UA AI Studio",pre("Web · "+(snapshot().version || "开发版")+"\n只监听本机地址。使用文件菜单新建独立连接窗口。"));
  }
  async function updates(check) {
    if (check || !lastRelease) lastRelease=await tool("update");
    const link=make("a","前往正式发布页");
    link.href=lastRelease.Page; link.target="_blank"; link.rel="noopener noreferrer";
    show("软件更新",pre("当前版本 "+snapshot().version+"　最新版本 "+lastRelease.Version+"\n"+lastRelease.Notes),link);
  }
  function click(name) {
    if ($(name).disabled) throw Error("当前状态无法执行此操作，请检查连接或轮询状态。");
    $(name).click();
  }
  function closeMenu() {
    if (activeMenu) {
      activeMenu.panel.hidden = true;
      activeMenu.trigger.setAttribute("aria-expanded","false");
      activeMenu=null;
    }
  }
  function group(label, items) {
    const panel=make("div",null,"command-panel");
    panel.hidden=true;
    const trigger=button(label,() => {
      const closing = activeMenu?.trigger === trigger;
      closeMenu();
      if (closing) return;
      one(".tool-menu").open=false;
      panel.hidden=false;
      trigger.setAttribute("aria-expanded","true");
      activeMenu={trigger,panel};
      const rect=trigger.getBoundingClientRect();
      panel.style.left = Math.max(6,Math.min(rect.left,document.documentElement.clientWidth-panel.offsetWidth-6))+"px";
      panel.style.top = Math.max(4,Math.min(rect.bottom+2,window.innerHeight-panel.offsetHeight-6))+"px";
    },"menu-trigger");
    trigger.setAttribute("aria-expanded","false");
    for (const [name,fn] of items) {
      panel.append(button(name, () => { closeMenu(); return fn(); }, "menu-option"));
    }
    menu.append(trigger,panel);
  }
  document.addEventListener("click", e => { if (!menu.contains(e.target)) closeMenu(); });
  document.addEventListener("keydown", e => {
    if (e.key === "Escape" && activeMenu) { activeMenu.trigger.focus(); closeMenu(); }
  });
  window.addEventListener("resize",closeMenu);
  menu.addEventListener("scroll",closeMenu);
  const history = async () => show("历史日志",pre(await tool("logs") || []));
  group("文件",[
    ["新建窗口",newWindow],["管理独立窗口",manageWindows],
    ["导入 viSCADA 属性表验证…",()=>$("sheet").click()],
    ["导出 CSV",()=>csv("OPCUA",exportRows())],
    ["导出 viSCADA 属性表",async()=>save(await tool("export",indexRequest(results)),"viSCADA.xlsx")],
    ["复制结果",()=>copy(exportRows().map(row=>row.join("\t")).join("\n"))],
    ["复制属性标识",async()=>copy(await tool("identifier",indexRequest([pick()])))],
    ["复制点位诊断",()=>copy(json(pick()))],["查看单点完整诊断",()=>details(pick())],
    ["打开记录目录",recordDirectory],
    ["失败批次证据",failed],["历史日志",history],
    ["退出当前页",()=>{if(confirm("关闭本页？后端服务和采集任务会继续运行。")){window.close();show("退出工作台",pre("请关闭本标签页。"));}}]
  ]);
  group("连接",[
    ["连接",()=>click("connect")],["断开",()=>click("disconnect")],
    ["搜索已知服务器",servers],["发现端点",()=>click("discover")],
    ["连接设置…",security],["加载连接配置",()=>chooseProfile(false)],["保存连接配置",saveProfile],
    ["删除连接配置",()=>chooseProfile(true)],["连接记录",records],
    ["设为基准点位",async()=>{const r=pick();const reply=await action("reference",{nodes:[id(r)]});if(reply) show("基准点位",pre(reply.state.reference));}],
    ["断线自动重连",()=>{ $("auto-reconnect").click(); security(); }],
    ["连接后自动全量读取",()=>{ $("auto-full").click(); security(); }],
    ["服务器信息",async()=>{const x=await action("server-info",{});if(x)show("服务器信息",pre(x.state.server));}],
    ["连接数测试（本机演示）",async()=>{if(confirm("对本机演示服务临时打开最多 10 个会话，并在测试后关闭？"))show("连接数测试",pre("建立会话 "+await tool("demo-sessions",{approved:true,limit:10})));}],
    ["启动本机演示",()=>click("demo-start")],["停止本机演示",()=>click("demo-stop")]
  ]);
  group("读取",[
    ["单点模式",()=>mode(true)],["单点读取",()=>{mode(true);click("read");}],
    ["写入选中点位",()=>stageWrite(pick())],["批量模式",()=>mode(false)],
    ["批量读取",()=>{mode(false);click("read");}],
    ["开始轮询",()=>action("poll",{...pointRequest(),interval_ms:Number(val("interval"))})],
    ["停止轮询",()=>click("refresh-stop")],
    ["全量读取…",()=>{const root=prompt("全量读取起点（NodeID 或 ns=2）",val("browse-node"));if(root){$("browse-node").value=root;click("read-all");}}],
    ["停止读取",()=>{cancelRead();importTask?.abort();}],
    ["自动刷新结果",()=>click(snapshot().auto_refresh?"refresh-stop":"refresh-start")]
  ]);
  group("筛选",[
    ["点位模糊搜索",()=>{exact=false;$("filter").placeholder="搜索点位、路径或值";resetResultPage();}],
    ["点位精确搜索",()=>{exact=true;$("filter").placeholder="精确匹配 NodeID 或名称";resetResultPage();}],
    ["节点模糊搜索",()=>{exactNode=false;activateTab("browser");$("node-search").placeholder="模糊搜索";}],
    ["节点精确搜索",()=>{exactNode=true;activateTab("browser");$("node-search").placeholder="精确搜索";}],
    ...Array.from($("quality-filter").options,o=>[o.textContent,()=>setFilter(o.value)])
  ]);
  group("视图",[
    ...Array.from($("view").options,o=>[o.value+"视图",()=>view(o.value)]),
    ["显示或收起采集参数",()=>expand(operations.hidden)],
    ["展开全部文件夹",()=>folders(true)],["折叠全部文件夹",()=>folders(false)],
    ...[10,60,480,1440].map(n=>["趋势 · "+(n===10?"10 分钟":n/60+" 小时"),()=>{range=n;view("趋势");}])
  ]);
  group("工具",[
    ["节点浏览",()=>activateTab("browser")],["通讯与日志",async()=>{activateTab("logs");await communication();}],
    ["AI 辅助诊断",diagnose],["复制通讯 JSON",async()=>copy(json(await packets()))],
    ["导出通讯 CSV",packetCSV],["历史日志",history],["连接记录",records],
    ["复制运行日志",()=>copy((snapshot().logs || []).join("\n"))]
  ]);
  group("主题",Array.from($("theme-select").options,o=>[o.textContent,()=>applyTheme(o.value)]));
  group("帮助",[
    ["操作手册",()=>show("操作手册",pre("1. 填写服务器地址，在连接设置中配置安全与认证。\n2. 选择单点或批量，每行输入一个 NodeID 或 viSCADA 属性标识。\n3. 点击点位名称查看诊断。选用只填入写入表单，确认后才会下发。\n4. 通过筛选和视图菜单查看数据，导出沿用当前筛选。"))],
    ["质量与统计说明",()=>show("质量与统计",pre("GOOD 正常，BAD 异常，UNCERTAIN 不确定，UNKNOWN 未知。质量取自服务器，执行错误另列。统计基于全部结果，趋势基于已记录的数值样本。"))],
    ["检查更新",()=>updates(true)],["查看已发现的新版本",()=>updates(false)],["关于 OPC UA AI Studio",about]
  ]);
  return {resetBrowse,sync,matcher,quality,summarize,renderView,details,select,access,code,expand,endpoints,pointRequest};
}
