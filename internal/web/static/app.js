"use strict";
(() => {
  const $ = (id) => document.getElementById(id);
  const text = (id, value) => {
    const element = $(id);
    if (!element) {
      console.error(`[OPC UA AI Studio] 缺少页面元素 #${id}`);
      return false;
    }
    element.textContent = value == null ? "" : String(value);
    return true;
  };
  const val = (id) => $(id).value;
  let state = {},
    resultPage = 0,
    nodePage = 0,
    pending = 0,
    pollInFlight = false,
    lastRevision,
    requestSequence = 0,
    appliedSequence = 0;
  const pageSize = 50;
  const stateNames = {
    connected: "已连接",
    disconnected: "未连接",
    connecting: "连接中",
    reconnecting: "重连中",
    disconnecting: "断开中",
  };
  function notice(message, source = "action") {
    const element = $("notice");
    if (!element) {
      console.error("[OPC UA AI Studio] 缺少页面元素 #notice");
      return;
    }
    element.textContent = message == null ? "" : String(message);
    element.hidden = !message;
    if (message) element.dataset.source = source;
    else delete element.dataset.source;
  }
  function errorText(error) {
    return error instanceof Error ? error.message : String(error);
  }
  async function api(path, body, quiet = false) {
    const sequence = ++requestSequence;
    if (!quiet) {
      pending++;
      document.body.setAttribute("aria-busy", "true");
    }
    try {
      const response = await fetch(
        "/api/" + path,
        body === undefined
          ? { cache: "no-store" }
          : {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify(body),
            },
      );
      let data;
      try {
        data = await response.json();
      } catch {
        throw new Error(
          "服务返回了无法解析的响应（HTTP " + response.status + "）",
        );
      }
      if (
        data &&
        data.state &&
        typeof data.state === "object" &&
        sequence >= appliedSequence
      ) {
        appliedSequence = sequence;
        applyState(data.state);
      }
      if (!response.ok || data.error)
        throw new Error(
          data.error || "请求失败（HTTP " + response.status + "）",
        );
      if (!quiet) {
        notice("");
      } else {
        const currentNotice = $("notice");
        if (currentNotice?.dataset.source === "poll") notice("");
      }
      return data;
    } catch (error) {
      if (!quiet) notice(errorText(error));
      throw error;
    } finally {
      if (!quiet && --pending === 0) document.body.removeAttribute("aria-busy");
    }
  }
  async function action(path, body) {
    try {
      return await api(path, body);
    } catch {
      return null;
    }
  }
  function applyState(next) {
    state = next;
    const connected = state.state === "connected";
    const busy = ["connecting", "reconnecting", "disconnecting"].includes(state.state);
    $("connect").disabled = connected || busy;
    $("disconnect").disabled = !connected && state.state !== "reconnecting";
    $("discover").disabled = busy;
    $("read").disabled = !connected;
    $("read-all").disabled = !connected;
    $("browse").disabled = !connected;
    $("refresh-start").disabled = !connected || !!state.polling;
    $("refresh-stop").disabled = !state.polling;
    $("write").disabled = !connected;
    const label = stateNames[state.state] || state.state || "未连接";
    text("top-status", label);
    text("connection-state", label);
    $("top-dot")?.classList.toggle("connected", connected);
    $("connection-state")?.classList.toggle("connected", connected);
    text("demo-target", state.demo_target || "");
    $("demo-start").hidden = !!state.demo_target;
    $("demo-stop").hidden = !state.demo_target;
    const results = state.results || [];
    text("poll-indicator", state.polling ? "运行中" : "已关闭");
    text(
      "record-path",
      state.record_error
        ? "记录异常：" + state.record_error
        : state.record_dir
          ? "记录目录：" + state.record_dir
          : "",
    );
    // An older page may lack the count element. Restore it on the next snapshot.
    if (!$("result-badge")) {
      const title = document.querySelector("#panel-results .toolbar h3");
      if (title) {
        const badge = make("span", "", "mini-status");
        badge.id = "result-badge";
        title.append(badge);
      }
    }
    text("result-badge", results.length);
    text(
      "scan-status",
      state.scan_status || "读取或扫描后，结果将显示在这里。",
    );
    text(
      "browse-status",
      state.browse_status ||
        "从 Objects 节点开始浏览。选择节点可加入读取列表。",
    );
    const wr = state.write_result;
    text(
      "write-result",
      wr
        ? "写入结果：" +
            (wr.state || "—") +
            (wr.error ? " · " + wr.error : "") +
            (state.readback ? " · 回读：" + state.readback : "")
        : state.readback
          ? "回读：" + state.readback
          : "",
    );
    if (state.last_error) notice(state.last_error);
    // Snapshots can be large: rebuild only when the service revision changes.
    if (next.revision === undefined || next.revision !== lastRevision) {
      lastRevision = next.revision;
      renderResults();
      renderNodes();
      renderLogs();
    }
  }
  function displayValue(v) {
    if (!v) return "—";
    if (Array.isArray(v.elements))
      return (
        "[" +
        v.elements
          .map((element) => {
            const value = displayValue(element);
            return ["String", "DateTime", "ByteString"].includes(
              element.type,
            ) && !Array.isArray(element.elements)
              ? JSON.stringify(value)
              : value;
          })
          .join(", ") +
        "]"
      );
    if (v.type === "Null") return "null";
    if (v.type === "ByteString") {
      if (v.raw == null) return "";
      try {
        return Array.from(atob(v.raw), (c) =>
          c.charCodeAt(0).toString(16).padStart(2, "0"),
        ).join("");
      } catch {
        return "无效的字节串数据";
      }
    }
    for (const key of ["integer", "boolean", "real", "text", "value"])
      if (Object.prototype.hasOwnProperty.call(v, key)) return String(v[key]);
    return "—";
  }
  function formatTime(time) {
    if (!time || String(time).startsWith("0001-")) return "—";
    const d = new Date(time);
    return Number.isNaN(d.getTime())
      ? String(time)
      : d.toLocaleString("zh-CN", { hour12: false });
  }
  function make(tag, content, className) {
    const el = document.createElement(tag);
    if (content != null) el.textContent = String(content);
    if (className) el.className = className;
    return el;
  }
  const toolsMenu = document.querySelector(".tool-menu");
  document.addEventListener("click", (event) => {
    if (toolsMenu.open && !toolsMenu.contains(event.target)) toolsMenu.open = false;
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && toolsMenu.open && !event.defaultPrevented) {
      toolsMenu.open = false;
      toolsMenu.querySelector("summary").focus();
    }
  });
  function activateTab(name) {
    document.querySelectorAll("[role=tab]").forEach((tab) => {
      const active = tab.dataset.tab === name;
      tab.setAttribute("aria-selected", String(active));
      tab.tabIndex = active ? 0 : -1;
      $("panel-" + tab.dataset.tab).hidden = !active;
    });
    const menu = document.querySelector(".tool-menu");
    if (menu) menu.open = false;
  }
  document.querySelectorAll("[role=tab]").forEach((tab, index, tabs) => {
    tab.addEventListener("click", () => activateTab(tab.dataset.tab));
    tab.addEventListener("keydown", (event) => {
      if (!["ArrowRight", "ArrowLeft", "Home", "End"].includes(event.key))
        return;
      event.preventDefault();
      let next =
        event.key === "Home"
          ? 0
          : event.key === "End"
            ? tabs.length - 1
            : (index + (event.key === "ArrowRight" ? 1 : tabs.length - 1)) %
              tabs.length;
      tabs[next].focus();
      activateTab(tabs[next].dataset.tab);
    });
  });
  function renderResults() {
    const terms = val("filter").trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
    const issuesOnly = val("quality-filter") === "issues";
    const filtered = issuesOnly || terms.length > 0;
    const items = (state.results || []).filter((r) => {
      if (issuesOnly && String(r.quality).toUpperCase() === "GOOD" && !r.error)
        return false;
      if (!terms.length) return true;
      const fields = [r.address?.node_id, r.display_name, (r.path || []).join("/"),
        r.quality, r.data_type, displayValue(r.value), r.error]
        .map((field) => String(field ?? "").toLocaleLowerCase());
      return terms.every((term) => fields.some((field) => field.includes(term)));
    });
    const pages = Math.max(1, Math.ceil(items.length / pageSize));
    resultPage = Math.min(resultPage, pages - 1);
    const tbody = $("results-body");
    tbody.replaceChildren();
    for (const r of items.slice(
      resultPage * pageSize,
      (resultPage + 1) * pageSize,
    )) {
      const row = make("tr"),
        address = make("td"),
        id = r.address?.node_id || "";
      address.append(make("strong", r.display_name || id || "—"));
      if (r.display_name && id) address.append(make("small", id));
      const value = make("td", displayValue(r.value));
      if (r.error) value.append(make("small", r.error));
      const quality = make("span", r.quality || "UNKNOWN", "quality");
      const q = String(r.quality || "").toUpperCase();
      if (q !== "GOOD") quality.classList.add(q === "BAD" ? "bad" : "unknown");
      const qualityCell = make("td");
      qualityCell.append(quality);
      const control = make("td"),
        select = make("button", "选用", "row-action");
      select.type = "button";
      select.setAttribute("aria-label", "选用 " + id);
      select.addEventListener("click", () => {
        $("write-node").value = id;
        const type = r.value?.type || r.data_type;
        if ([...$("write-type").options].some((o) => o.value === type))
          $("write-type").value = type;
        updateWriteHint();
        const writeSettings = document.querySelector(".write-settings");
        if (writeSettings) writeSettings.open = true;
        $("write-node").focus();
      });
      control.append(select);
      row.append(
        address,
        value,
        make("td", r.value?.type || r.data_type || "—"),
        qualityCell,
        make(
          "td",
          formatTime(
            r.source_time && !String(r.source_time).startsWith("0001-")
              ? r.source_time
              : r.time,
          ),
        ),
        control,
      );
      tbody.append(row);
    }
    const empty = $("results-empty");
    if (empty) {
      empty.hidden = items.length > 0;
      const heading = empty.querySelector("strong");
      if (heading) {
        heading.textContent = filtered ? "没有匹配的点位" : "还没有读取数据";
      }
      const description = empty.querySelector("p");
      if (description) {
        description.textContent = filtered
          ? "请调整搜索词或点位质量筛选。"
          : "在上方输入 NodeID，或从节点浏览加入点位。";
      }
    }
    text(
      "result-range",
      items.length
        ? `${resultPage * pageSize + 1}–${Math.min((resultPage + 1) * pageSize, items.length)} / ${items.length} 个点位`
        : "0 个点位",
    );
    text("page-label", `${resultPage + 1} / ${pages}`);
    $("prev-page").disabled = resultPage === 0;
    $("next-page").disabled = resultPage >= pages - 1;
  }
  function appendNode(id) {
    if (!id) return;
    const existing = val("read-nodes");
    $("read-nodes").value = existing
      ? existing + (existing.endsWith("\n") ? "" : "\n") + id
      : id;
  }
  function renderNodes() {
    const items = state.nodes || [],
      pages = Math.max(1, Math.ceil(items.length / pageSize));
    nodePage = Math.min(nodePage, pages - 1);
    const list = $("nodes-list");
    list.replaceChildren();
    for (const n of items.slice(
      nodePage * pageSize,
      (nodePage + 1) * pageSize,
    )) {
      const row = make("div", null, "node-row"),
        info = make("div", null, "node-info");
      info.append(
        make("strong", n.display_name || n.browse_name || n.node_id || "—"),
        make("small", n.node_id || ""),
      );
      const browse = make("button", "浏览", "row-action"),
        add = make("button", "＋ 读取", "row-action");
      browse.type = add.type = "button";
      browse.setAttribute("aria-label", "浏览 " + n.node_id);
      add.setAttribute("aria-label", "加入读取 " + n.node_id);
      browse.addEventListener("click", () => {
        $("browse-node").value = n.node_id;
        browseNode();
      });
      add.addEventListener("click", () => {
        appendNode(n.node_id);
        text("browse-status", "已加入读取列表：" + n.node_id);
      });
      row.append(info, make("span", n.class || "", "node-class"), browse, add);
      list.append(row);
    }
    $("nodes-empty").hidden = items.length > 0;
    text(
      "node-range",
      items.length
        ? `${nodePage * pageSize + 1}–${Math.min((nodePage + 1) * pageSize, items.length)} / ${items.length} 个节点`
        : "0 个节点",
    );
    text("node-page", `${nodePage + 1} / ${pages}`);
    $("node-prev").disabled = nodePage === 0;
    $("node-next").disabled = nodePage >= pages - 1;
  }
  function renderLogs() {
    const logs = state.logs || [];
    const container = $("logs");
    container.replaceChildren();
    for (const item of logs.slice(-500).reverse())
      container.append(
        make(
          "div",
          typeof item === "string" ? item : JSON.stringify(item),
          "log-line",
        ),
      );
    $("logs-empty").hidden = logs.length > 0;
  }
  async function browseNode() {
    nodePage = 0;
    await action("browse", { node: val("browse-node") });
  }
  $("browse").addEventListener("click", browseNode);
  $("discover").addEventListener("click", async () => {
    const data = await action("endpoints", { target: val("target") });
    if (data) {
      const box = $("endpoint-results");
      if (!box) return notice("当前页面缺少端点列表，请刷新页面。");
      box.hidden = false;
      box.textContent = data.endpoints?.length
        ? JSON.stringify(data.endpoints, null, 2)
        : "未发现端点。";
    }
  });
  $("connect").addEventListener("click", async () => {
    const result = await action("connect", {
      target: val("target"),
      username: val("username"),
      password: val("password"),
      policy: val("policy"),
      mode: val("mode"),
      certificate: val("certificate"),
      private_key: val("private-key"),
      server_certificate: val("server-certificate"),
      auto_reconnect: $("auto-reconnect").checked,
    });
    if (result) $("password").value = "";
  });
  $("disconnect").addEventListener("click", () => action("disconnect", {}));
  $("demo-start").addEventListener("click", async () => {
    const data = await action("demo/start", {});
    if (data?.state?.demo_target) $("target").value = data.state.demo_target;
  });
  $("demo-stop").addEventListener("click", () => action("demo/stop", {}));
  $("read").addEventListener("click", async () => {
    const nodes = val("read-nodes")
      .split(/\r?\n/)
      .filter((line) => line.trim() !== "");
    if (!nodes.length) return notice("请输入至少一个 NodeID。");
    const data = await action("read", { nodes });
    if (data) activateTab("results");
  });
  $("read-all").addEventListener("click", async () => {
    const data = await action("read-all", { node: val("browse-node") });
    if (data) activateTab("results");
  });
  $("refresh-start").addEventListener("click", () => {
    const interval = Number(val("interval"));
    if (!Number.isInteger(interval) || interval < 100 || interval > 86400000)
      return notice("刷新间隔须为 100 到 86400000 毫秒。");
    action("refresh/start", { interval_ms: interval });
  });
  $("refresh-stop").addEventListener("click", () => action("refresh/stop", {}));
  function updateWriteHint() {
    text(
      "write-hint",
      val("write-type") === "ByteString"
        ? "字节串使用十六进制（如 0a1b）；数组使用 JSON 字符串数组。"
        : "数组使用 JSON，例如 [1,2,3]。",
    );
  }
  $("write-type").addEventListener("change", updateWriteHint);
  $("write-cancel").addEventListener("click", () =>
    $("write-dialog").close("cancel"),
  );
  $("write-confirm").addEventListener("click", () =>
    $("write-dialog").close("confirm"),
  );
  $("target").addEventListener("keydown", (event) => {
    if (event.key === "Enter") $("connect").click();
  });
  $("demo-start").addEventListener("click", () => {
    const menu = document.querySelector(".tool-menu");
    if (menu) menu.open = false;
  });
  $("theme-select").addEventListener("change", () => applyTheme($("theme-select").value));
  const storedTheme = (() => {
    try { return localStorage.getItem("opcua-ai-studio-theme") || "mist"; }
    catch { return "mist"; }
  })();
  function applyTheme(theme) {
    const allowed = ["system", "mist", "sage", "sand", "lavender", "graphite"];
    const selected = allowed.includes(theme) ? theme : "mist";
    document.documentElement.dataset.theme = selected;
    $("theme-select").value = selected;
    try { localStorage.setItem("opcua-ai-studio-theme", selected); } catch {}
  }
  applyTheme(storedTheme);
  $("write").addEventListener("click", () => {
    if (!val("write-node").trim()) return notice("请输入目标 NodeID。");
    if (state.state !== "connected" || state.generation == null)
      return notice("请先连接服务器，再确认写入。");
    const count = Number(val("write-count"));
    if (!Number.isInteger(count) || count < 1 || count > 65535)
      return notice("写入数量须为 1 到 65535 的整数。");
    const payload = {
      node: val("write-node"),
      type: val("write-type"),
      count,
      value: val("write-value"),
      generation: String(state.generation),
      approved: true,
    };
    const summary = $("write-summary");
    summary.replaceChildren();
    for (const [key, value] of [
      ["服务器", state.target],
      ["NodeID", payload.node],
      ["类型 / 数量", payload.type + " / " + payload.count],
      [
        payload.type === "ByteString" ? "写入值（十六进制）" : "写入值",
        payload.value,
      ],
      ["连接代次", payload.generation],
    ])
      summary.append(make("dt", key), make("dd", value));
    const dialog = $("write-dialog");
    dialog.returnValue = "";
    dialog.showModal();
    dialog.addEventListener(
      "close",
      async function confirmWrite() {
        if (dialog.returnValue !== "confirm") return;
        if (
          String(state.generation) !== payload.generation ||
          state.state !== "connected"
        )
          return notice("连接已变化，请重新检查并确认写入。");
        await action("write", payload);
      },
      { once: true },
    );
  });
  function resetResultPage() {
    resultPage = 0;
    renderResults();
  }
  $("filter").addEventListener("input", resetResultPage);
  $("quality-filter").addEventListener("change", resetResultPage);
  $("prev-page").addEventListener("click", () => {
    resultPage--;
    renderResults();
  });
  $("next-page").addEventListener("click", () => {
    resultPage++;
    renderResults();
  });
  $("node-prev").addEventListener("click", () => {
    nodePage--;
    renderNodes();
  });
  $("node-next").addEventListener("click", () => {
    nodePage++;
    renderNodes();
  });
  async function poll() {
    if (document.hidden || pollInFlight || pending) return;
    pollInFlight = true;
    try {
      const data = await api("state", undefined, true);
      if (!data?.state || typeof data.state !== "object") {
        throw new Error("服务状态响应缺少有效的 state 字段");
      }
    } catch (error) {
      console.warn("[OPC UA AI Studio] 状态同步失败，稍后自动重试", error);
      notice("状态同步暂时失败，正在自动重试：" + errorText(error), "poll");
    } finally {
      pollInFlight = false;
    }
  }
  updateWriteHint();
  activateTab("results");
  poll();
  setInterval(poll, 2000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) poll();
  });
})();
