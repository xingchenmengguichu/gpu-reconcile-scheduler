const statusLine = document.getElementById("status");
const revisionLine = document.getElementById("revision");
const auditBody = document.getElementById("audit");
const tokenInput = document.getElementById("token");

function token() {
  return sessionStorage.getItem("gpuReconcileAdminToken") || "";
}

function setStatus(text, kind) {
  statusLine.textContent = text;
  statusLine.className = "status " + (kind || "");
}

async function api(path, options) {
  const headers = Object.assign({}, (options && options.headers) || {});
  if (token()) {
    headers.Authorization = "Bearer " + token();
  }
  const response = await fetch(path, Object.assign({}, options, { headers }));
  if (!response.ok) {
    const text = await response.text();
    throw new Error(text.trim() || response.statusText);
  }
  return response.json();
}

function fill(state) {
  document.getElementById("enabled").checked = state.reconcile_enabled;
  document.getElementById("margin").value = state.margin_mib;
  document.getElementById("max_age").value = state.max_age_ms;
  document.getElementById("w_interference").value = state.weights.interference;
  document.getElementById("w_accounting").value = state.weights.accounting;
  document.getElementById("w_fragmentation").value = state.weights.fragmentation;
  revisionLine.textContent = "Revision " + state.revision;
}

function readForm() {
  return {
    reconcile_enabled: document.getElementById("enabled").checked,
    margin_mib: Number(document.getElementById("margin").value),
    max_age_ms: Number(document.getElementById("max_age").value),
    weights: {
      interference: Number(document.getElementById("w_interference").value),
      accounting: Number(document.getElementById("w_accounting").value),
      fragmentation: Number(document.getElementById("w_fragmentation").value)
    }
  };
}

async function load() {
  if (!token()) {
    setStatus("Enter the admin token to load the configuration.", "warn");
    return;
  }
  try {
    const state = await api("/admin/config");
    fill(state);
    await loadAudit();
    setStatus("Connected. Revision " + state.revision + ".", "ok");
  } catch (error) {
    setStatus(error.message, "error");
  }
}

async function loadAudit() {
  try {
    const data = await api("/admin/audit");
    auditBody.textContent = "";
    (data.entries || []).slice().reverse().forEach((entry) => {
      const row = document.createElement("tr");
      const time = document.createElement("td");
      time.textContent = new Date(entry.at_ms).toISOString().replace("T", " ").slice(0, 19);
      const actor = document.createElement("td");
      actor.textContent = entry.actor;
      const revision = document.createElement("td");
      revision.textContent = entry.revision;
      const fields = document.createElement("td");
      fields.textContent = (entry.fields || []).join(", ");
      row.append(time, actor, revision, fields);
      auditBody.append(row);
    });
  } catch (error) {
    setStatus(error.message, "error");
  }
}

async function save() {
  if (!token()) {
    setStatus("Enter the admin token before applying changes.", "warn");
    return;
  }
  try {
    const state = await api("/admin/config", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(readForm())
    });
    fill(state);
    await loadAudit();
    setStatus("Applied. Revision " + state.revision + ".", "ok");
  } catch (error) {
    setStatus(error.message, "error");
  }
}

document.getElementById("connect").addEventListener("click", () => {
  sessionStorage.setItem("gpuReconcileAdminToken", tokenInput.value.trim());
  load();
});
document.getElementById("reload").addEventListener("click", load);
document.getElementById("save").addEventListener("click", save);

if (token()) {
  tokenInput.value = token();
  load();
}
