(function () {
  "use strict";

  const STORAGE_KEY = "gpuReconcileAdminToken";
  const MAX_ERROR_LENGTH = 240;
  const REQUEST_TIMEOUT_MS = 15000;

  const dom = {
    status: document.getElementById("status"),
    connectForm: document.getElementById("connect-form"),
    connectionBadge: document.getElementById("connection-badge"),
    token: document.getElementById("token"),
    connect: document.getElementById("connect"),
    disconnect: document.getElementById("disconnect"),
    settingsForm: document.getElementById("settings-form"),
    fields: document.getElementById("settings-fields"),
    enabled: document.getElementById("enabled"),
    enabledState: document.getElementById("enabled-state"),
    margin: document.getElementById("margin"),
    marginError: document.getElementById("margin-error"),
    maxAge: document.getElementById("max_age"),
    maxAgeError: document.getElementById("max_age-error"),
    wInterference: document.getElementById("w_interference"),
    wInterferenceError: document.getElementById("w_interference-error"),
    wGap: document.getElementById("w_gap"),
    wGapError: document.getElementById("w_gap-error"),
    wPacking: document.getElementById("w_packing"),
    wPackingError: document.getElementById("w_packing-error"),
    weightsError: document.getElementById("weights-error"),
    weightsTotal: document.getElementById("weights-total"),
    save: document.getElementById("save"),
    reload: document.getElementById("reload"),
    dirty: document.getElementById("dirty"),
    revision: document.getElementById("revision"),
    audit: document.getElementById("audit"),
    overviewConfig: document.getElementById("overview-config"),
    overviewRevision: document.getElementById("overview-revision"),
    overviewReady: document.getElementById("overview-ready"),
    overviewReadyReason: document.getElementById("overview-ready-reason"),
    overviewTelemetry: document.getElementById("overview-telemetry"),
    overviewInventory: document.getElementById("overview-inventory"),
    overviewTopologyRow: document.getElementById("overview-topology-row"),
    overviewTopology: document.getElementById("overview-topology"),
    overviewTelemetryError: document.getElementById("overview-telemetry-error"),
    overviewInventoryError: document.getElementById("overview-inventory-error"),
    overviewError: document.getElementById("overview-error")
  };

  const fields = {
    margin: { input: dom.margin, error: dom.marginError, label: "Margin (MiB)", integer: true },
    max_age: { input: dom.maxAge, error: dom.maxAgeError, label: "Max sample age (ms)", integer: true },
    w_interference: { input: dom.wInterference, error: dom.wInterferenceError, label: "Interference", integer: false },
    w_gap: { input: dom.wGap, error: dom.wGapError, label: "Gap", integer: false },
    w_packing: { input: dom.wPacking, error: dom.wPackingError, label: "Packing", integer: false }
  };
  const weightFieldNames = ["w_interference", "w_gap", "w_packing"];

  let activeToken = "";
  let connected = false;
  let busy = "";
  let serverState = null;
  let dirty = false;
  let touched = new Set();
  let loadController = null;
  let loadSeq = 0;

  function readStoredToken() {
    try {
      return sessionStorage.getItem(STORAGE_KEY) || "";
    } catch (_error) {
      return "";
    }
  }

  function storeToken(value) {
    try {
      if (value) {
        sessionStorage.setItem(STORAGE_KEY, value);
      } else {
        sessionStorage.removeItem(STORAGE_KEY);
      }
    } catch (_error) {
      // Session storage can be unavailable; the token still works in memory.
    }
  }

  function setStatus(message, kind) {
    dom.status.textContent = message || "";
    dom.status.className = "status" + (kind ? " " + kind : "");
    if (message && (kind === "error" || kind === "warn")) {
      dom.status.tabIndex = -1;
      try {
        dom.status.focus({ preventScroll: true });
      } catch (_error) {
        dom.status.focus();
      }
    }
  }

  async function api(path, options) {
    const opts = Object.assign({ cache: "no-store", credentials: "same-origin" }, options || {});
    const callerSignal = opts.signal;
    const headers = new Headers(opts.headers || {});
    if (activeToken) {
      headers.set("Authorization", "Bearer " + activeToken);
    }
    opts.headers = headers;

    const controller = new AbortController();
    let timedOut = false;
    const onCallerAbort = () => controller.abort();
    if (callerSignal) {
      if (callerSignal.aborted) {
        controller.abort();
      } else {
        callerSignal.addEventListener("abort", onCallerAbort, { once: true });
      }
    }
    const timer = setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, REQUEST_TIMEOUT_MS);
    opts.signal = controller.signal;

    try {
      const response = await fetch(path, opts);
      if (!response.ok) {
        let detail = "";
        try {
          detail = (await response.text()).replace(/\s+/g, " ").trim();
        } catch (_error) {
          detail = "";
        }
        if (detail.length > MAX_ERROR_LENGTH) {
          detail = detail.slice(0, MAX_ERROR_LENGTH) + "...";
        }
        const error = new Error(detail || response.statusText || ("HTTP " + response.status));
        error.status = response.status;
        throw error;
      }
      return await response.json();
    } catch (error) {
      if (timedOut) {
        const timeoutError = new Error("Request timed out. Check the admin listener and try again.");
        timeoutError.timeout = true;
        throw timeoutError;
      }
      throw error;
    } finally {
      clearTimeout(timer);
      if (callerSignal) {
        callerSignal.removeEventListener("abort", onCallerAbort);
      }
    }
  }

  function isAbortError(error) {
    return Boolean(error) && (error.name === "AbortError" || error.code === 20);
  }

  function errorText(error) {
    if (!error) return "Unknown error.";
    if (error.status === 401) return "Unauthorized: the admin token was rejected.";
    if (error.name === "TypeError") {
      return "Cannot reach the admin listener. Check that it is running and reachable.";
    }
    const message = typeof error.message === "string" ? error.message.replace(/\s+/g, " ").trim() : "";
    return message || "Request failed.";
  }

  function syncSwitch() {
    const on = dom.enabled.checked;
    dom.enabled.setAttribute("aria-checked", on ? "true" : "false");
    dom.enabledState.textContent = on ? "On" : "Off";
  }

  function parseNumberField(name) {
    const field = fields[name];
    const raw = field.input.value.trim();
    if (raw === "") {
      return { value: null, error: field.label + " is required." };
    }
    let value = Number(raw);
    if (!Number.isFinite(value)) {
      return { value: null, error: field.label + " must be a finite number." };
    }
    if (field.integer && !Number.isInteger(value)) {
      return { value: null, error: field.label + " must be a whole number." };
    }
    if (value < 0) {
      return { value: null, error: field.label + " must be 0 or greater." };
    }
    if (value === 0) value = 0;
    return { value: value, error: "" };
  }

  function readForm() {
    const margin = parseNumberField("margin");
    const maxAge = parseNumberField("max_age");
    const weightResults = {};
    const errors = {};

    weightFieldNames.forEach((name) => {
      const result = parseNumberField(name);
      weightResults[name] = result;
      if (result.error) errors[name] = result.error;
    });
    if (margin.error) errors.margin = margin.error;
    if (maxAge.error) errors.max_age = maxAge.error;

    const weightValues = {
      interference: weightResults.w_interference.value,
      gap: weightResults.w_gap.value,
      packing: weightResults.w_packing.value
    };
    let total = null;
    if (!errors.w_interference && !errors.w_gap && !errors.w_packing) {
      const sum = weightValues.interference + weightValues.gap + weightValues.packing;
      if (!Number.isFinite(sum)) {
        errors.weights = "Weight total must be finite.";
      } else {
        total = sum;
        if (sum <= 0) {
          errors.weights = "At least one weight must be greater than 0.";
        }
      }
    }

    const values = {
      reconcile_enabled: dom.enabled.checked,
      margin_mib: margin.value,
      max_age_ms: maxAge.value,
      weights: weightValues
    };
    const valid = Object.keys(errors).length === 0;
    let isDirty = false;
    if (serverState) {
      if (!valid) {
        isDirty = true;
      } else {
        isDirty =
          values.reconcile_enabled !== serverState.reconcile_enabled ||
          values.margin_mib !== serverState.margin_mib ||
          values.max_age_ms !== serverState.max_age_ms ||
          weightValues.interference !== serverState.weights.interference ||
          weightValues.gap !== serverState.weights.gap ||
          weightValues.packing !== serverState.weights.packing;
      }
    }

    const patch = {};
    if (valid && serverState) {
      if (values.reconcile_enabled !== serverState.reconcile_enabled) {
        patch.reconcile_enabled = values.reconcile_enabled;
      }
      if (values.margin_mib !== serverState.margin_mib) {
        patch.margin_mib = values.margin_mib;
      }
      if (values.max_age_ms !== serverState.max_age_ms) {
        patch.max_age_ms = values.max_age_ms;
      }
      if (
        weightValues.interference !== serverState.weights.interference ||
        weightValues.gap !== serverState.weights.gap ||
        weightValues.packing !== serverState.weights.packing
      ) {
        patch.weights = {
          interference: weightValues.interference,
          gap: weightValues.gap,
          packing: weightValues.packing
        };
      }
    }

    return { values: values, errors: errors, valid: valid, dirty: isDirty, total: total, patch: patch };
  }

  function formatTotal(total) {
    if (total === null || !Number.isFinite(total)) return "Total: —";
    return "Total: " + String(Number(total.toPrecision(12)));
  }

  function renderValidation(result, showAll) {
    Object.keys(fields).forEach((name) => {
      const field = fields[name];
      const visible = showAll || touched.has(name);
      const message = visible ? (result.errors[name] || "") : "";
      field.error.textContent = message;
      field.error.hidden = !message;
      if (message) {
        field.input.setAttribute("aria-invalid", "true");
      } else {
        field.input.removeAttribute("aria-invalid");
      }
    });

    const weightsTouched = weightFieldNames.some((name) => touched.has(name));
    const groupVisible = showAll || weightsTouched;
    const groupMessage = groupVisible ? (result.errors.weights || "") : "";
    dom.weightsError.textContent = groupMessage;
    dom.weightsError.hidden = !groupMessage;
    if (groupMessage) {
      weightFieldNames.forEach((name) => fields[name].input.setAttribute("aria-invalid", "true"));
    }

    const totalHasProblem = result.total === null || Boolean(result.errors.weights);
    dom.weightsTotal.textContent = formatTotal(result.total);
    dom.weightsTotal.classList.toggle("is-invalid", connected && totalHasProblem);
  }

  function syncControls() {
    const busyConnect = !connected && (busy === "connect" || busy === "loading");
    const tokenDraft = dom.token.value.trim().length > 0;
    dom.connect.hidden = connected && !tokenDraft;
    dom.connect.disabled = Boolean(busy) || (connected && !tokenDraft);
    dom.connect.textContent = busyConnect ? "Connecting..." : (connected ? "Switch token" : "Connect");
    dom.disconnect.hidden = !activeToken && !connected;
    dom.disconnect.disabled = Boolean(busy);
    dom.save.disabled = !connected || Boolean(busy) || !dirty;
    dom.save.textContent = busy === "saving" ? "Applying..." : "Apply changes";
    dom.reload.disabled = !activeToken || Boolean(busy);
    dom.reload.textContent = busy === "loading" && connected ? "Reloading..." : "Reload";
    dom.token.disabled = Boolean(busy);
    dom.fields.disabled = !connected || Boolean(busy);
    dom.settingsForm.setAttribute("aria-busy", busy ? "true" : "false");
    dom.connectForm.setAttribute("aria-busy", busy === "connect" || busy === "loading" ? "true" : "false");

    const connecting = !connected && Boolean(busy === "connect" || busy === "loading");
    let state = "offline";
    let label = "Not connected";
    if (connecting) {
      state = "pending";
      label = "Connecting...";
    } else if (connected) {
      state = "online";
      label = "Connected";
    }
    dom.connectionBadge.dataset.state = state;
    dom.connectionBadge.textContent = label;
    dom.token.placeholder = connected ? "Token active for this tab" : "EXTENDER_ADMIN_TOKEN";
  }

  function updateFormState(showAll) {
    const result = readForm();
    dirty = result.dirty;
    renderValidation(result, Boolean(showAll));
    dom.dirty.hidden = !(connected && dirty);
    syncControls();
    return result;
  }

  function normalizeState(raw) {
    if (!raw || typeof raw !== "object") {
      throw new Error("Unexpected configuration response from the server.");
    }
    const weights = raw.weights && typeof raw.weights === "object" ? raw.weights : {};
    const state = {
      reconcile_enabled: Boolean(raw.reconcile_enabled),
      margin_mib: Number(raw.margin_mib),
      max_age_ms: Number(raw.max_age_ms),
      weights: {
        interference: Number(weights.interference),
        gap: Number(weights.gap),
        packing: Number(weights.packing)
      },
      revision: Number(raw.revision)
    };
    const numbers = [
      state.margin_mib,
      state.max_age_ms,
      state.revision,
      state.weights.interference,
      state.weights.gap,
      state.weights.packing
    ];
    if (!numbers.every((value) => Number.isFinite(value))) {
      throw new Error("Unexpected configuration response from the server.");
    }
    return state;
  }

  function fillState(state) {
    serverState = state;
    touched.clear();
    dom.enabled.checked = state.reconcile_enabled;
    syncSwitch();
    dom.margin.value = String(state.margin_mib);
    dom.maxAge.value = String(state.max_age_ms);
    dom.wInterference.value = String(state.weights.interference);
    dom.wGap.value = String(state.weights.gap);
    dom.wPacking.value = String(state.weights.packing);
    dom.revision.textContent = "Revision " + state.revision;
    updateFormState(false);
  }

  function formatTime(value) {
    const ms = typeof value === "number" ? value : Number.NaN;
    const date = new Date(ms);
    if (!Number.isFinite(ms) || Number.isNaN(date.getTime())) return "—";
    return date.toISOString().replace("T", " ").slice(0, 19);
  }

  function display(value) {
    if (value === null || value === undefined || value === "") return "—";
    return String(value);
  }

  function formatValue(value) {
    if (value && typeof value === "object") {
      const weights = ["interference", "gap", "packing"]
        .filter((name) => typeof value[name] === "number")
        .map((name) => name + "=" + String(value[name]));
      if (weights.length) return weights.join(", ");
      return "—";
    }
    return display(value);
  }

  function formatChanges(changes) {
    if (!Array.isArray(changes) || changes.length === 0) return "—";
    return changes.map((change) => {
      if (!change || typeof change !== "object") return display(change);
      return display(change.field) + ": " + formatValue(change.old) + " → " + formatValue(change.new);
    }).join("; ");
  }

  function clearAudit(message) {
    dom.audit.replaceChildren();
    const row = document.createElement("tr");
    const cell = document.createElement("td");
    cell.className = "empty-cell";
    cell.colSpan = 5;
    cell.textContent = message;
    row.append(cell);
    dom.audit.append(row);
  }

  function makeAuditCell(label, text) {
    const cell = document.createElement("td");
    const labelSpan = document.createElement("span");
    labelSpan.className = "cell-label";
    labelSpan.textContent = label;
    const valueSpan = document.createElement("span");
    valueSpan.className = "cell-value";
    valueSpan.textContent = text;
    cell.append(labelSpan, valueSpan);
    return cell;
  }

  function renderAudit(data) {
    const entries = data && Array.isArray(data.entries) ? data.entries : [];
    if (entries.length === 0) {
      clearAudit("No accepted updates yet.");
      return;
    }
    dom.audit.replaceChildren();
    entries.slice().reverse().forEach((entry) => {
      const item = entry && typeof entry === "object" ? entry : {};
      const fieldsValue = Array.isArray(item.fields) && item.fields.length
        ? item.fields.map((field) => display(field)).join(", ")
        : "—";
      const row = document.createElement("tr");
      row.append(
        makeAuditCell("Time (UTC)", formatTime(item.at_ms)),
        makeAuditCell("Actor", display(item.actor)),
        makeAuditCell("Revision", display(item.revision)),
        makeAuditCell("Fields", fieldsValue),
        makeAuditCell("Changes", formatChanges(item.changes))
      );
      dom.audit.append(row);
    });
  }

  async function refreshAudit(signal) {
    const options = {};
    if (signal) options.signal = signal;
    const data = await api("/admin/audit", options);
    renderAudit(data);
  }

  function formatOverviewConfig(config) {
    if (!config || typeof config !== "object") return "Unavailable";
    const weights = config.weights && typeof config.weights === "object" ? config.weights : {};
    return (config.reconcile_enabled ? "Gate on" : "Gate off") +
      " · Margin " + display(config.margin_mib) + " MiB" +
      " · Max age " + display(config.max_age_ms) + " ms" +
      " · Weights " + display(weights.interference) + " / " + display(weights.gap) + " / " + display(weights.packing);
  }

  function formatOverviewTelemetry(telemetry) {
    if (!telemetry || typeof telemetry !== "object" || !telemetry.configured) {
      return "Not configured";
    }
    let text = "Source: " + display(telemetry.source) +
      " · " + display(telemetry.fresh_cards) + " fresh / " + display(telemetry.stale_cards) + " stale";
    if (telemetry.age_ms !== null && telemetry.age_ms !== undefined) {
      text += " · newest sample age " + display(telemetry.age_ms) + " ms";
    }
    return text;
  }

  function formatOverviewInventory(inventory) {
    if (!inventory || typeof inventory !== "object" || !inventory.configured) {
      return "Not configured";
    }
    if (inventory.state === "error") {
      return "Configured · unavailable";
    }
    return "Configured · " + display(inventory.pods) + " pod(s)";
  }

  function setOverviewError(element, message) {
    element.textContent = message || "";
    element.hidden = !message;
  }

  function resetOverview(message) {
    const empty = message || "Not loaded";
    dom.overviewConfig.textContent = empty;
    dom.overviewRevision.textContent = empty;
    dom.overviewReady.textContent = "Unknown";
    dom.overviewReady.dataset.state = "offline";
    dom.overviewReadyReason.textContent = "";
    dom.overviewTelemetry.textContent = empty;
    dom.overviewInventory.textContent = empty;
    dom.overviewTopologyRow.hidden = true;
    dom.overviewTopology.textContent = "";
    setOverviewError(dom.overviewTelemetryError, "");
    setOverviewError(dom.overviewInventoryError, "");
    setOverviewError(dom.overviewError, "");
  }

  function renderOverview(data) {
    if (!data || typeof data !== "object") {
      resetOverview("Unavailable");
      setOverviewError(dom.overviewError, "Unexpected overview response from the server.");
      return;
    }
    const config = data.config && typeof data.config === "object" ? data.config : null;
    dom.overviewConfig.textContent = formatOverviewConfig(config);
    const revision = config && config.revision !== undefined ? config.revision : data.revision;
    dom.overviewRevision.textContent = revision !== undefined && revision !== null
      ? "Revision " + display(revision)
      : "—";
    const readiness = data.readiness && typeof data.readiness === "object" ? data.readiness : {};
    const ready = Boolean(readiness.ready);
    dom.overviewReady.textContent = ready ? "Ready" : "Not ready";
    dom.overviewReady.dataset.state = ready ? "online" : "offline";
    dom.overviewReadyReason.textContent = readiness.reason ? String(readiness.reason) : "";
    dom.overviewTelemetry.textContent = formatOverviewTelemetry(data.telemetry);
    dom.overviewInventory.textContent = formatOverviewInventory(data.inventory);
    const telemetryError = data.telemetry && typeof data.telemetry === "object" && data.telemetry.last_error
      ? String(data.telemetry.last_error)
      : "";
    setOverviewError(dom.overviewTelemetryError, telemetryError);
    const inventoryError = data.inventory && typeof data.inventory === "object" && data.inventory.last_error
      ? String(data.inventory.last_error)
      : "";
    setOverviewError(dom.overviewInventoryError, inventoryError);
    const topology = data.topology_policy;
    if (topology !== null && topology !== undefined) {
      dom.overviewTopologyRow.hidden = false;
      try {
        dom.overviewTopology.textContent = typeof topology === "string" ? topology : JSON.stringify(topology);
      } catch (_error) {
        dom.overviewTopology.textContent = "Configured";
      }
    } else {
      dom.overviewTopologyRow.hidden = true;
      dom.overviewTopology.textContent = "";
    }
    setOverviewError(dom.overviewError, "");
  }

  async function refreshOverview(signal) {
    const options = {};
    if (signal) options.signal = signal;
    const data = await api("/admin/overview", options);
    renderOverview(data);
    return data;
  }

  function riskyChangeReasons(result) {
    if (!serverState) return [];
    const reasons = [];
    if (serverState.reconcile_enabled && result.values.reconcile_enabled === false) {
      reasons.push("disable the gate (declared-only fits will be admitted without measured free-memory checks)");
    }
    if (Number(serverState.max_age_ms) !== 0 && result.values.max_age_ms === 0) {
      reasons.push("set max sample age to 0 (telemetry age checks will be disabled)");
    }
    return reasons;
  }

  function confirmRiskyChanges(result) {
    const reasons = riskyChangeReasons(result);
    if (reasons.length === 0) return true;
    const message = "Confirm risky change: " + reasons.join("; ") + ". Apply anyway?";
    if (typeof window.confirm !== "function") return false;
    return window.confirm(message);
  }

  function resetSettingsView() {
    dom.enabled.checked = false;
    syncSwitch();
    Object.keys(fields).forEach((name) => {
      const field = fields[name];
      field.input.value = "";
      field.input.removeAttribute("aria-invalid");
      field.error.textContent = "";
      field.error.hidden = true;
    });
    dom.weightsError.textContent = "";
    dom.weightsError.hidden = true;
    dom.weightsTotal.textContent = formatTotal(null);
    dom.weightsTotal.classList.remove("is-invalid");
    dom.revision.textContent = "Not connected";
    serverState = null;
    touched.clear();
    dirty = false;
    dom.dirty.hidden = true;
  }

  function resetSessionView() {
    resetSettingsView();
    resetOverview();
    clearAudit("Connect to load the audit log.");
  }

  function dropToken() {
    activeToken = "";
    storeToken("");
  }

  function handleUnauthorized() {
    dropToken();
    connected = false;
    resetSessionView();
    setStatus("Unauthorized: the admin token was rejected. Enter a valid token to reconnect.", "error");
    syncControls();
  }

  function beginLoadController() {
    if (loadController) {
      loadController.abort();
    }
    loadController = new AbortController();
    loadSeq += 1;
    return { controller: loadController, seq: loadSeq };
  }

  async function loadConfig(options) {
    const opts = options || {};
    if (busy) return;
    const source = opts.source || "initial";
    const fromConnect = Boolean(opts.fromConnect);
    busy = fromConnect ? "connect" : "loading";
    syncControls();
    const hadDirty = dirty;
    const request = beginLoadController();
    const seq = request.seq;
    const signal = request.controller.signal;
    setStatus(fromConnect ? "Connecting..." : "Loading configuration...", "info");

    try {
      const raw = await api("/admin/config", { signal: signal });
      if (seq !== loadSeq) return;
      const state = normalizeState(raw);
      if (opts.persistToken) {
        storeToken(activeToken);
        dom.token.value = "";
      }
      connected = true;
      fillState(state);

      let auditError = null;
      try {
        await refreshAudit(signal);
      } catch (error) {
        if (isAbortError(error)) return;
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        auditError = error;
      }
      if (seq !== loadSeq) return;

      let overviewError = null;
      try {
        await refreshOverview(signal);
      } catch (error) {
        if (isAbortError(error)) return;
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        overviewError = error;
        resetOverview("Unavailable");
        setOverviewError(dom.overviewError, "Status refresh failed: " + errorText(error));
      }
      if (seq !== loadSeq) return;

      let message;
      if (source === "reload") {
        message = "Reloaded. Revision " + state.revision + ".";
        if (hadDirty) message += " Unsaved edits were discarded.";
      } else {
        message = "Connected. Revision " + state.revision + ".";
      }
      if (auditError || overviewError) {
        const failures = [];
        if (auditError) failures.push("Audit refresh failed: " + errorText(auditError));
        if (overviewError) failures.push("Status refresh failed: " + errorText(overviewError));
        setStatus(message + " " + failures.join(" "), "warn");
      } else {
        setStatus(message, "ok");
      }
    } catch (error) {
      if (isAbortError(error)) return;
      if (seq !== loadSeq) return;
      if (error.status === 401) {
        handleUnauthorized();
        return;
      }
      if (fromConnect) {
        dropToken();
        connected = false;
        resetSessionView();
      }
      const prefix = fromConnect
        ? "Connection failed: "
        : connected
          ? "Could not reload configuration: "
          : "Could not load configuration: ";
      setStatus(prefix + errorText(error), "error");
    } finally {
      if (loadController === request.controller) {
        loadController = null;
      }
      if (seq === loadSeq) {
        busy = "";
        syncControls();
      }
    }
  }

  async function connect() {
    if (busy) return;
    const candidate = dom.token.value.trim();
    if (!candidate) {
      setStatus("Enter the admin token to connect.", "warn");
      dom.token.focus();
      return;
    }
    activeToken = candidate;
    connected = false;
    resetSessionView();
    await loadConfig({ fromConnect: true, persistToken: true, source: "connect" });
  }

  function disconnect() {
    if (busy) return;
    dropToken();
    connected = false;
    resetSessionView();
    dom.token.value = "";
    setStatus("Disconnected. The token was cleared from this tab.", "info");
    syncControls();
  }

  function reload() {
    if (busy || !activeToken) return;
    loadConfig({ source: "reload" });
  }

  function focusFirstInvalid(errors) {
    const order = ["margin", "max_age", "w_interference", "w_gap", "w_packing"];
    for (const name of order) {
      if (errors[name] || (errors.weights && weightFieldNames.indexOf(name) !== -1)) {
        fields[name].input.focus();
        return;
      }
    }
  }

  async function save(event) {
    if (event) event.preventDefault();
    if (busy || !connected || !activeToken) return;
    const result = updateFormState(true);
    if (!result.valid) {
      setStatus("Fix the highlighted fields before applying.", "error");
      focusFirstInvalid(result.errors);
      return;
    }
    if (!result.dirty || Object.keys(result.patch).length === 0) {
      fillState(serverState);
      setStatus("No changes to apply.", "info");
      return;
    }
    if (!confirmRiskyChanges(result)) {
      setStatus("Apply cancelled. Your edits are kept.", "info");
      return;
    }

    busy = "saving";
    syncControls();
    setStatus("Applying changes...", "info");
    try {
      const raw = await api("/admin/config", {
        method: "PUT",
        headers: {
          "Content-Type": "application/json",
          "If-Match": '"' + String(serverState.revision) + '"',
          "X-Audit-Reason": "operator console"
        },
        body: JSON.stringify(result.patch)
      });
      const state = normalizeState(raw);
      connected = true;
      fillState(state);

      let auditError = null;
      try {
        await refreshAudit();
      } catch (error) {
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        auditError = error;
      }
      let overviewError = null;
      try {
        await refreshOverview();
      } catch (error) {
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        overviewError = error;
        resetOverview("Unavailable");
        setOverviewError(dom.overviewError, "Status refresh failed: " + errorText(error));
      }
      if (auditError || overviewError) {
        const failures = [];
        if (auditError) failures.push("Audit refresh failed: " + errorText(auditError));
        if (overviewError) failures.push("Status refresh failed: " + errorText(overviewError));
        setStatus("Applied. Revision " + state.revision + ". " + failures.join(" "), "warn");
      } else {
        setStatus("Applied. Revision " + state.revision + ".", "ok");
      }
    } catch (error) {
      if (error.status === 401) {
        handleUnauthorized();
        return;
      }
      if (error.status === 409) {
        setStatus(
          "Conflict: configuration changed on the server (" + errorText(error) +
          "). Your edits are kept; select Reload to load the current revision and discard them.",
          "error"
        );
        return;
      }
      setStatus("Apply failed: " + errorText(error), "error");
    } finally {
      busy = "";
      syncControls();
    }
  }

  function bindEvents() {
    dom.connectForm.addEventListener("submit", (event) => {
      event.preventDefault();
      connect();
    });
    dom.disconnect.addEventListener("click", disconnect);
    dom.token.addEventListener("input", syncControls);
    dom.reload.addEventListener("click", reload);
    dom.settingsForm.addEventListener("submit", (event) => {
      event.preventDefault();
      save(event);
    });
    dom.enabled.addEventListener("change", () => {
      syncSwitch();
      updateFormState(false);
    });
    Object.keys(fields).forEach((name) => {
      const input = fields[name].input;
      input.addEventListener("input", () => {
        updateFormState(false);
      });
      input.addEventListener("blur", () => {
        touched.add(name);
        updateFormState(false);
      });
    });
  }

  function init() {
    bindEvents();
    syncSwitch();
    const stored = readStoredToken();
    if (stored) {
      activeToken = stored;
      loadConfig({ source: "initial" });
    } else {
      resetSessionView();
      syncControls();
    }
  }

  init();
})();
