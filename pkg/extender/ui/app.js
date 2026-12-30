(function () {
  "use strict";

  const STORAGE_KEY = "gpuReconcileAdminToken";
  const MAX_ERROR_LENGTH = 240;
  const MAX_REASON_LENGTH = 200;
  const MAX_OVERVIEW_VALUE_LENGTH = 200;
  const MAX_FLOW_TIMESTAMP_MS = 8640000000000000;
  const MAX_AGE_HELP_DEFAULT = "Telemetry older than this is stale. Use 0 to disable the age check; setting 0 asks for confirmation.";
  const MAX_AGE_HELP_STRICT = "Telemetry older than this is stale.";
  const REQUEST_TIMEOUT_MS = 15000;
  const AUTO_REFRESH_INTERVAL_MS = 15000;

  const dom = {
    status: document.getElementById("status"),
    connectForm: document.getElementById("connect-form"),
    connectionBadge: document.getElementById("connection-badge"),
    token: document.getElementById("token"),
    connect: document.getElementById("connect"),
    disconnect: document.getElementById("disconnect"),
    overviewCard: document.getElementById("overview-card"),
    refreshStatus: document.getElementById("refresh-status"),
    autoRefresh: document.getElementById("auto-refresh"),
    accessBadge: document.getElementById("access-badge"),
    overviewRefreshed: document.getElementById("overview-refreshed"),
    overviewPersistence: document.getElementById("overview-persistence"),
    overviewInstance: document.getElementById("overview-instance"),
    settingsForm: document.getElementById("settings-form"),
    settingsReadonly: document.getElementById("settings-readonly"),
    settingsReadonlyNote: document.getElementById("settings-readonly-note"),
    configStale: document.getElementById("config-stale"),
    configStaleText: document.getElementById("config-stale-text"),
    reloadStale: document.getElementById("reload-stale"),
    fields: document.getElementById("settings-fields"),
    enabled: document.getElementById("enabled"),
    enabledState: document.getElementById("enabled-state"),
    enabledHelp: document.getElementById("enabled-help"),
    enabledStrictNote: document.getElementById("enabled-strict-note"),
    margin: document.getElementById("margin"),
    marginError: document.getElementById("margin-error"),
    maxAge: document.getElementById("max_age"),
    maxAgeHelp: document.getElementById("max_age-help"),
    maxAgeStrictNote: document.getElementById("max_age-strict-note"),
    maxAgeError: document.getElementById("max_age-error"),
    wInterference: document.getElementById("w_interference"),
    wInterferenceError: document.getElementById("w_interference-error"),
    wGap: document.getElementById("w_gap"),
    wGapError: document.getElementById("w_gap-error"),
    wPacking: document.getElementById("w_packing"),
    wPackingError: document.getElementById("w_packing-error"),
    weightsError: document.getElementById("weights-error"),
    weightsTotal: document.getElementById("weights-total"),
    reason: document.getElementById("audit_reason"),
    save: document.getElementById("save"),
    reload: document.getElementById("reload"),
    dirty: document.getElementById("dirty"),
    revision: document.getElementById("revision"),
    audit: document.getElementById("audit"),
    overviewConfig: document.getElementById("overview-config"),
    overviewHealth: document.getElementById("overview-health"),
    overviewRevision: document.getElementById("overview-revision"),
    overviewReady: document.getElementById("overview-ready"),
    overviewReadyReason: document.getElementById("overview-ready-reason"),
    overviewTelemetryItem: document.getElementById("overview-telemetry-item"),
    overviewTelemetryState: document.getElementById("overview-telemetry-state"),
    overviewTelemetry: document.getElementById("overview-telemetry"),
    overviewInventoryItem: document.getElementById("overview-inventory-item"),
    overviewInventoryState: document.getElementById("overview-inventory-state"),
    overviewInventory: document.getElementById("overview-inventory"),
    overviewTopologyRow: document.getElementById("overview-topology-row"),
    overviewTopology: document.getElementById("overview-topology"),
    overviewFormPolicyRow: document.getElementById("overview-form-policy-row"),
    overviewFormPolicy: document.getElementById("overview-form-policy"),
    overviewTelemetryError: document.getElementById("overview-telemetry-error"),
    overviewInventoryError: document.getElementById("overview-inventory-error"),
    overviewError: document.getElementById("overview-error"),
    flowCard: document.getElementById("flow-card"),
    flowUpdated: document.getElementById("flow-updated"),
    flowState: document.getElementById("flow-state"),
    flowError: document.getElementById("flow-error"),
    flowFreshnessBlock: document.getElementById("flow-freshness-block"),
    flowFreshness: document.getElementById("flow-freshness"),
    flowTopologyBlock: document.getElementById("flow-topology-block"),
    flowTopology: document.getElementById("flow-topology"),
    flowCardsBlock: document.getElementById("flow-cards-block"),
    flowCardsMeta: document.getElementById("flow-cards-meta"),
    flowCards: document.getElementById("flow-cards"),
    flowLeasesBlock: document.getElementById("flow-leases-block"),
    flowLeasesMeta: document.getElementById("flow-leases-meta"),
    flowLeases: document.getElementById("flow-leases"),
    flowReservationsBlock: document.getElementById("flow-reservations-block"),
    flowReservationsMeta: document.getElementById("flow-reservations-meta"),
    flowReservations: document.getElementById("flow-reservations"),
    flowNotificationsBlock: document.getElementById("flow-notifications-block"),
    flowNotificationsMeta: document.getElementById("flow-notifications-meta"),
    flowNotifications: document.getElementById("flow-notifications")
  };

  const fields = {
    margin: { input: dom.margin, error: dom.marginError, label: "Margin (MiB)", integer: true },
    max_age: { input: dom.maxAge, error: dom.maxAgeError, label: "Max sample age (ms)", integer: true },
    w_interference: { input: dom.wInterference, error: dom.wInterferenceError, label: "Interference", integer: false },
    w_gap: { input: dom.wGap, error: dom.wGapError, label: "Gap", integer: false },
    w_packing: { input: dom.wPacking, error: dom.wPackingError, label: "Packing", integer: false }
  };
  const weightFieldNames = ["w_interference", "w_gap", "w_packing"];
  const flowColumns = {
    cards: ["Card", "Node", "Slices", "Declared free", "Measured free", "Gap", "Measured", "State"],
    leases: ["Lease", "Pod", "Source", "Node / card", "Device", "State", "Window", "Slices", "Memory"],
    reservations: ["Request", "Pod", "Claim / lease", "Placement", "Start – end", "Hold", "Lead / wait / gap", "State", "Bound Pod"],
    notifications: ["Event", "Kind", "State", "Attempts", "Created", "Sent", "Error"]
  };

  let activeToken = "";
  let connected = false;
  let busy = "";
  let refreshing = false;
  let serverState = null;
  let dirty = false;
  let touched = new Set();
  let loadController = null;
  let loadSeq = 0;
  let configGeneration = 0;
  let configWriteController = null;
  let overviewGeneration = 0;
  let overviewController = null;
  let flowGeneration = 0;
  let statusController = null;
  let autoRefreshEnabled = true;
  let autoRefreshTimer = null;
  let autoRefreshController = null;
  let canWrite = true;
  let accessKnown = false;
  let accessRole = "";
  let capabilities = { requireFreshness: false, canDisableGate: true, canZeroMaxAge: true };
  let configStale = false;
  let staleServerRevision = 0;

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
    if (maxAge.error) {
      errors.max_age = maxAge.error;
    } else if (!capabilities.canZeroMaxAge && maxAge.value === 0) {
      errors.max_age = "Strict freshness requires max sample age greater than 0.";
    }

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

  function normalizeCapabilities(raw) {
    if (!raw || typeof raw !== "object") {
      return { requireFreshness: false, canDisableGate: true, canZeroMaxAge: true };
    }
    const requireFreshness = raw.require_freshness === true;
    return {
      requireFreshness: requireFreshness,
      canDisableGate: typeof raw.can_disable_gate === "boolean" ? raw.can_disable_gate : !requireFreshness,
      canZeroMaxAge: typeof raw.can_zero_max_age === "boolean" ? raw.can_zero_max_age : !requireFreshness
    };
  }

  function applyCapabilities() {
    const gateLocked = !capabilities.canDisableGate;
    if (dom.enabledStrictNote) dom.enabledStrictNote.hidden = !gateLocked;
    if (dom.maxAgeStrictNote) dom.maxAgeStrictNote.hidden = capabilities.canZeroMaxAge;
    if (dom.maxAgeHelp) {
      dom.maxAgeHelp.textContent = capabilities.canZeroMaxAge ? MAX_AGE_HELP_DEFAULT : MAX_AGE_HELP_STRICT;
    }
    if (dom.maxAge) {
      dom.maxAge.setAttribute("min", capabilities.canZeroMaxAge ? "0" : "1");
    }
    if (connected && serverState) {
      updateFormState(false);
    } else {
      syncControls();
    }
  }

  function resetCapabilities() {
    capabilities = { requireFreshness: false, canDisableGate: true, canZeroMaxAge: true };
    if (dom.enabledStrictNote) dom.enabledStrictNote.hidden = true;
    if (dom.maxAgeStrictNote) dom.maxAgeStrictNote.hidden = true;
    if (dom.maxAgeHelp) dom.maxAgeHelp.textContent = MAX_AGE_HELP_DEFAULT;
    if (dom.maxAge) dom.maxAge.setAttribute("min", "0");
  }

  function setConfigStale(stale, revision) {
    configStale = Boolean(stale);
    staleServerRevision = configStale ? Number(revision) || 0 : 0;
    if (dom.configStale) {
      dom.configStale.hidden = !configStale;
      if (configStale && dom.configStaleText) {
        dom.configStaleText.textContent =
          "Configuration changed on the server (revision " + display(staleServerRevision) +
          "); the form is at revision " + display(serverState ? serverState.revision : "?") +
          ". Reload before applying to avoid overwriting newer changes.";
      }
    }
    syncControls();
  }

  function updateStaleState(overviewRevision) {
    if (!serverState) return;
    const revision = Number(overviewRevision);
    if (!Number.isFinite(revision)) return;
    if (revision > serverState.revision) {
      setConfigStale(true, revision);
    } else if (revision === serverState.revision) {
      setConfigStale(false, revision);
    }
  }

  function syncControls() {
    const locked = Boolean(busy) || refreshing;
    const busyConnect = !connected && (busy === "connect" || busy === "loading");
    const tokenDraft = dom.token.value.trim().length > 0;
    const readOnly = accessKnown && !canWrite;
    const gateLocked = !capabilities.canDisableGate;

    dom.connect.hidden = connected && !tokenDraft;
    dom.connect.disabled = locked || (connected && !tokenDraft);
    dom.connect.textContent = busyConnect ? "Connecting..." : (connected ? "Switch token" : "Connect");
    dom.disconnect.hidden = !activeToken && !connected;
    dom.disconnect.disabled = locked;
    dom.save.disabled = !connected || !canWrite || locked || !dirty || configStale;
    dom.save.textContent = busy === "saving" ? "Applying..." : "Apply changes";
    dom.reload.disabled = !activeToken || locked;
    dom.reload.textContent = busy === "loading" && connected ? "Reloading..." : "Reload";
    if (dom.reloadStale) dom.reloadStale.disabled = !activeToken || locked;
    dom.refreshStatus.disabled = !connected || locked;
    dom.refreshStatus.textContent = refreshing ? "Refreshing..." : "Refresh status";
    if (dom.autoRefresh) dom.autoRefresh.disabled = !connected;
    dom.token.disabled = Boolean(busy);
    dom.enabled.disabled = !connected || !canWrite || Boolean(busy) || gateLocked;
    dom.fields.disabled = !connected || !canWrite || Boolean(busy);
    dom.settingsForm.setAttribute("aria-busy", busy ? "true" : "false");
    dom.connectForm.setAttribute("aria-busy", busy === "connect" || busy === "loading" ? "true" : "false");
    dom.overviewCard.setAttribute(
      "aria-busy",
      refreshing || busy === "connect" || busy === "loading" || busy === "saving" ? "true" : "false"
    );

    dom.settingsReadonly.hidden = !readOnly;
    dom.settingsReadonlyNote.hidden = !readOnly;
    if (accessKnown) {
      dom.accessBadge.hidden = false;
      dom.accessBadge.dataset.state = canWrite ? "online" : "readonly";
      dom.accessBadge.textContent = (canWrite ? "Writable" : "Read-only") + (accessRole ? " · " + accessRole : "");
    } else {
      dom.accessBadge.hidden = true;
      dom.accessBadge.dataset.state = "offline";
      dom.accessBadge.textContent = "";
    }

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
    configStale = false;
    staleServerRevision = 0;
    if (dom.configStale) dom.configStale.hidden = true;
    dom.enabled.checked = state.reconcile_enabled;
    syncSwitch();
    dom.margin.value = String(state.margin_mib);
    dom.maxAge.value = String(state.max_age_ms);
    dom.wInterference.value = String(state.weights.interference);
    dom.wGap.value = String(state.weights.gap);
    dom.wPacking.value = String(state.weights.packing);
    dom.reason.value = "";
    dom.revision.textContent = "Revision " + state.revision;
    updateFormState(false);
  }

  function normalizeAccess(raw) {
    if (!raw || typeof raw !== "object") return null;
    const role = typeof raw.role === "string" ? truncateText(raw.role.trim(), 32) : "";
    return { canWrite: raw.can_write !== false, role: role };
  }

  function renderAccess(access) {
    if (access) {
      accessKnown = true;
      canWrite = access.canWrite;
      accessRole = access.role;
    } else {
      accessKnown = false;
      canWrite = true;
      accessRole = "";
    }
    syncControls();
  }

  function resetAccess() {
    accessKnown = false;
    canWrite = true;
    accessRole = "";
  }

  function normalizeReason(value) {
    if (typeof value !== "string") return "";
    const collapsed = value.replace(/\s+/g, " ").trim();
    let printable = "";
    for (let index = 0; index < collapsed.length; index += 1) {
      const code = collapsed.charCodeAt(index);
      if (code >= 0x20 && code <= 0x7e) {
        printable += collapsed.charAt(index);
      }
    }
    return printable.replace(/\s+/g, " ").trim().slice(0, MAX_REASON_LENGTH).trim();
  }

  function truncateText(value, maxLength) {
    const text = String(value);
    if (text.length <= maxLength) return text;
    return text.slice(0, maxLength) + "…";
  }

  function formatNumber(value, fractionDigits) {
    if (typeof value !== "number" || !Number.isFinite(value)) return "—";
    if (fractionDigits === undefined) {
      return String(Number(value.toPrecision(12)));
    }
    return String(Number(value.toFixed(fractionDigits)));
  }

  function formatDurationMs(value) {
    if (typeof value !== "number" || !Number.isFinite(value)) return "—";
    if (value === 0) return "0 ms";
    const magnitude = Math.abs(value);
    if (magnitude < 1000) return formatNumber(value, 0) + " ms";
    const seconds = value / 1000;
    if (magnitude < 60000) {
      return formatNumber(seconds, magnitude < 10000 ? 2 : 1) + " s";
    }
    const totalSeconds = Math.round(seconds);
    const sign = totalSeconds < 0 ? "-" : "";
    const remaining = Math.abs(totalSeconds);
    const hours = Math.floor(remaining / 3600);
    const minutes = Math.floor((remaining % 3600) / 60);
    const secs = remaining % 60;
    const parts = [];
    if (hours) parts.push(hours + " h");
    if (minutes) parts.push(minutes + " min");
    if (secs && !hours) parts.push(secs + " s");
    if (parts.length === 0) parts.push("0 s");
    return sign + parts.join(" ");
  }

  function formatWeightSummary(weights) {
    const entries = [
      { label: "Interference", value: weights.interference },
      { label: "Gap", value: weights.gap },
      { label: "Packing", value: weights.packing }
    ];
    const numeric = entries.every((entry) => typeof entry.value === "number" && Number.isFinite(entry.value));
    const sum = numeric ? entries.reduce((total, entry) => total + entry.value, 0) : Number.NaN;
    const hasTotal = numeric && Number.isFinite(sum) && sum > 0;
    return entries.map((entry) => {
      const value = formatNumber(entry.value, 4);
      if (hasTotal) {
        return entry.label + " " + value + " (" + formatNumber((entry.value / sum) * 100, 1) + "%)";
      }
      return entry.label + " " + value;
    }).join(" · ");
  }

  function formatOverviewConfig(config) {
    if (!config || typeof config !== "object") return "Unavailable";
    const weights = config.weights && typeof config.weights === "object" ? config.weights : {};
    const margin = typeof config.margin_mib === "number" && Number.isFinite(config.margin_mib)
      ? formatNumber(config.margin_mib, 0) + " MiB"
      : "—";
    let maxAge = formatDurationMs(config.max_age_ms);
    if (config.max_age_ms === 0) maxAge += " (age check off)";
    return (config.reconcile_enabled ? "Gate on" : "Gate off") +
      " · Margin " + margin +
      " · Max sample age " + maxAge +
      " · Weights: " + formatWeightSummary(weights);
  }

  function formatOverviewTelemetry(telemetry) {
    if (!telemetry || typeof telemetry !== "object" || !telemetry.configured) {
      return "Not configured";
    }
    let text = "Source: " + display(telemetry.source);
    if (telemetry.state === "error") {
      return text;
    }
    text += " · " + display(telemetry.fresh_cards) + " fresh / " + display(telemetry.stale_cards) + " stale";
    const age = Number(telemetry.age_ms);
    if (telemetry.age_ms !== null && telemetry.age_ms !== undefined && Number.isFinite(age)) {
      text += " · newest sample age " + formatDurationMs(age);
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

  function formatOverviewInstance(version, startedAt) {
    const parts = [];
    if (typeof version === "string" && version.trim()) {
      parts.push("Version " + truncateText(version.trim(), 40));
    }
    if (typeof startedAt === "string" && startedAt.trim()) {
      const raw = startedAt.trim();
      const date = new Date(raw);
      let timeText = truncateText(raw, 40);
      if (!Number.isNaN(date.getTime())) {
        try {
          timeText = formatClockUTC(date);
        } catch (_error) {
          timeText = truncateText(raw, 40);
        }
      }
      parts.push("Started " + timeText);
    }
    return parts.length ? parts.join(" · ") : "—";
  }

  function formatOverviewPersistence(persistence, processLocal) {
    if (typeof persistence === "string" && persistence.trim()) {
      return "Persistence: " + truncateText(persistence.trim(), MAX_OVERVIEW_VALUE_LENGTH);
    }
    if (processLocal === true) return "Persistence: process-local; resets on restart";
    if (processLocal === false) return "Persistence: file-backed";
    return "Persistence information unavailable.";
  }

  function formatTopologyValue(key, value) {
    if (key === "configured" && typeof value === "boolean") {
      return value ? "Configured" : "Not configured";
    }
    if (value === null || value === undefined) return "";
    if (typeof value === "boolean") return value ? "Yes" : "No";
    if (typeof value === "number") return formatNumber(value, 4);
    if (typeof value === "string") return truncateText(value, 80);
    if (Array.isArray(value)) return value.length + " item(s)";
    try {
      return truncateText(JSON.stringify(value), 120);
    } catch (_error) {
      return "—";
    }
  }

  function formatTopology(topology) {
    if (topology === null || topology === undefined) return "";
    if (typeof topology === "string") return truncateText(topology, MAX_OVERVIEW_VALUE_LENGTH);
    if (typeof topology !== "object") return truncateText(String(topology), MAX_OVERVIEW_VALUE_LENGTH);
    const labels = {
      mode: "Mode",
      endpoints: "Endpoints",
      fragmentation_weight: "Fragmentation weight",
      topology_weight: "Topology weight"
    };
    const parts = [];
    Object.keys(topology).forEach((key) => {
      const formatted = formatTopologyValue(key, topology[key]);
      if (formatted === "") return;
      if (key === "configured" && typeof topology[key] === "boolean") {
        parts.push(formatted);
        return;
      }
      parts.push((labels[key] || key) + ": " + formatted);
    });
    if (parts.length === 0) return "Configured";
    return truncateText(parts.join(" · "), MAX_OVERVIEW_VALUE_LENGTH);
  }

  function formatFormPolicy(value) {
    if (value === null || value === undefined || value === "") return "";
    const text = String(value);
    if (text === "legacy") return "Legacy";
    if (text === "strict") return "Strict";
    return truncateText(text, 40);
  }

  function formatTime(value) {
    const ms = typeof value === "number" ? value : Number.NaN;
    const date = new Date(ms);
    if (!Number.isFinite(ms) || Number.isNaN(date.getTime())) return "—";
    return date.toISOString().replace("T", " ").slice(0, 19);
  }

  function formatClockUTC(date) {
    return date.toISOString().slice(11, 19) + " UTC";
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
    cell.colSpan = 6;
    cell.textContent = message;
    row.append(cell);
    dom.audit.append(row);
  }

  function makeLabeledCell(label, text) {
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

  function makeAuditCell(label, text) {
    return makeLabeledCell(label, text);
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
        makeAuditCell("Reason", display(item.reason)),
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

  function setBadge(element, state, label) {
    element.dataset.state = state;
    element.textContent = label;
  }

  function renderStateBadge(element, rawState, fallbackLabel, okLabel) {
    const value = typeof rawState === "string" ? rawState.toLowerCase() : "";
    if (value === "ok" || value === "healthy" || value === "ready" || value === "online") {
      setBadge(element, "online", okLabel || "OK");
    } else if (value === "error" || value === "failed" || value === "unhealthy" || value === "not_ready") {
      setBadge(element, "error", value === "not_ready" ? "Not ready" : "Error");
    } else if (value === "disabled" || value === "off" || value === "none") {
      setBadge(element, "offline", "Disabled");
    } else if (value === "degraded" || value === "warning" || value === "warn") {
      setBadge(element, "pending", "Degraded");
    } else if (value) {
      setBadge(element, "offline", truncateText(value, 24));
    } else {
      setBadge(element, "offline", fallbackLabel || "Unknown");
    }
  }

  function setOverviewError(element, message) {
    element.textContent = message || "";
    element.hidden = !message;
  }

  function setItemError(item, element, message) {
    element.textContent = message || "";
    element.hidden = !message;
    if (item) item.classList.toggle("has-error", Boolean(message));
  }

  function resetOverview(message) {
    const empty = message || "Not loaded";
    dom.overviewConfig.textContent = empty;
    dom.overviewRevision.textContent = empty;
    dom.overviewInstance.textContent = empty;
    dom.overviewPersistence.textContent = "Persistence information unavailable.";
    setBadge(dom.overviewReady, "offline", "Unknown");
    dom.overviewReadyReason.textContent = "";
    setBadge(dom.overviewHealth, "offline", "Unknown");
    setBadge(dom.overviewTelemetryState, "offline", "Unknown");
    setBadge(dom.overviewInventoryState, "offline", "Unknown");
    dom.overviewTelemetry.textContent = empty;
    dom.overviewInventory.textContent = empty;
    dom.overviewTopologyRow.hidden = true;
    dom.overviewTopology.textContent = "";
    dom.overviewFormPolicyRow.hidden = true;
    dom.overviewFormPolicy.textContent = "";
    dom.overviewRefreshed.textContent = "Not refreshed";
    setItemError(dom.overviewTelemetryItem, dom.overviewTelemetryError, "");
    setItemError(dom.overviewInventoryItem, dom.overviewInventoryError, "");
    setOverviewError(dom.overviewError, "");
    resetFlow();
  }

  function clearElement(element) {
    while (element && element.firstChild) element.removeChild(element.firstChild);
  }

  function resetFlow() {
    if (!dom.flowCard) return;
    dom.flowCard.hidden = true;
    dom.flowUpdated.textContent = "Read-only";
    dom.flowState.textContent = "";
    setOverviewError(dom.flowError, "");
    for (const block of [
      dom.flowFreshnessBlock,
      dom.flowTopologyBlock,
      dom.flowCardsBlock,
      dom.flowLeasesBlock,
      dom.flowReservationsBlock,
      dom.flowNotificationsBlock
    ]) {
      if (block) block.hidden = true;
    }
    clearElement(dom.flowFreshness);
    for (const body of [dom.flowCards, dom.flowLeases, dom.flowReservations, dom.flowNotifications]) {
      clearElement(body);
    }
  }

  function flowTime(value) {
    if (value === null || value === undefined || value === "") return "—";
    const ms = typeof value === "number" ? value : Number(value);
    if (!Number.isFinite(ms) || ms <= 0 || ms > MAX_FLOW_TIMESTAMP_MS) return "—";
    const date = new Date(ms);
    if (Number.isNaN(date.getTime())) return "—";
    try {
      return formatClockUTC(date);
    } catch (_error) {
      return "—";
    }
  }

  function appendFlowRow(body, labels, values) {
    const row = document.createElement("tr");
    for (let index = 0; index < values.length; index += 1) {
      const value = values[index];
      const text = truncateText(
        String(value === undefined || value === null || value === "" ? "—" : value),
        MAX_OVERVIEW_VALUE_LENGTH
      );
      row.appendChild(makeLabeledCell(labels && labels[index] ? labels[index] : "", text));
    }
    body.appendChild(row);
  }

  function flowSectionMeta(shown, total, label) {
    const count = Number.isFinite(Number(total)) ? Number(total) : shown;
    if (count > shown) return "showing " + shown + " of " + count + " " + label;
    return count + " " + label;
  }

  function renderFlow(flow, generation) {
    if (generation !== undefined) {
      if (generation < flowGeneration) return;
      flowGeneration = generation;
    }
    resetFlow();
    if (!flow || typeof flow !== "object") return;
    dom.flowCard.hidden = false;
    const counts = flow.counts && typeof flow.counts === "object" ? flow.counts : {};
    const truncated = flow.truncated && typeof flow.truncated === "object" ? flow.truncated : {};
    const state = flow.state ? String(flow.state) : "unknown";
    dom.flowState.textContent = "State: " + state +
      " · cards " + display(counts.cards || 0) +
      " · leases " + display(counts.leases || 0) + " (active " + display(counts.active_leases || 0) + ")" +
      " · reservations " + display(counts.reservations || 0) +
      " · notifications " + display(counts.notifications || 0) +
      (truncated.cards || truncated.leases || truncated.reservations || truncated.notifications ? " · truncated" : "");
    dom.flowUpdated.textContent = flow.updated_at_millis ? "Sources updated " + flowTime(flow.updated_at_millis) : "No source timestamp";
    setOverviewError(dom.flowError, flow.last_error ? truncateText(String(flow.last_error), MAX_ERROR_LENGTH) : "");
    const freshness = Array.isArray(flow.source_freshness) ? flow.source_freshness : [];
    if (freshness.length > 0) {
      dom.flowFreshnessBlock.hidden = false;
      clearElement(dom.flowFreshness);
      for (const item of freshness) {
        if (!item || typeof item !== "object") continue;
        const source = typeof item.source === "string" && item.source.trim() ? item.source.trim() : "unknown";
        const sourceState = typeof item.state === "string" && item.state.trim() ? item.state.trim() : "unknown";
        const updated = item.updated_at_millis ? flowTime(item.updated_at_millis) : "no timestamp";
        const entry = document.createElement("li");
        entry.textContent = truncateText(source, 40) + ": " + truncateText(sourceState, 20) + " · " + updated;
        dom.flowFreshness.appendChild(entry);
      }
    }
    const topology = flow.topology && typeof flow.topology === "object" ? flow.topology : null;
    if (topology && Array.isArray(topology.endpoints) && topology.endpoints.length > 0) {
      dom.flowTopologyBlock.hidden = false;
      const endpoints = topology.endpoints.map(function (endpoint) {
        const node = endpoint && endpoint.node ? endpoint.node : "?";
        const sw = endpoint && endpoint.switch ? endpoint.switch : "?";
        const rack = endpoint && endpoint.rack ? endpoint.rack : "?";
        const domain = endpoint && endpoint.domain ? endpoint.domain : "?";
        const id = endpoint && endpoint.id ? endpoint.id : "?";
        return id + " (" + node + "/" + sw + "/" + rack + "/" + domain + ")";
      }).join(", ");
      const links = Array.isArray(topology.links) ? topology.links.map(function (link) {
        return (link && link.a ? link.a : "?") + "–" + (link && link.b ? link.b : "?") +
          " (" + (link && link.class ? link.class : "?") + ")";
      }).join(", ") : "";
      dom.flowTopology.textContent = topology.endpoints.length + " endpoint(s), " +
        (Array.isArray(topology.links) ? topology.links.length : 0) + " link(s): " + endpoints +
        (links ? " · links: " + links : "");
    }
    const cards = Array.isArray(flow.cards) ? flow.cards : [];
    if (cards.length > 0) {
      dom.flowCardsBlock.hidden = false;
      dom.flowCardsMeta.textContent = flowSectionMeta(cards.length, counts.cards || cards.length, "card(s)");
      for (const card of cards) {
        appendFlowRow(dom.flowCards, flowColumns.cards, [
          card.id, card.node, (card.used_slices || 0) + "/" + (card.slice_count || 0),
          (card.declared_free_mib || 0) + " MiB", (card.measured_free_mib || 0) + " MiB",
          (card.gap_mib || 0) + " MiB", flowTime(card.measured_at_millis), card.stale ? "stale" : "fresh"
        ]);
      }
    }
    const leases = Array.isArray(flow.leases) ? flow.leases : [];
    if (leases.length > 0) {
      dom.flowLeasesBlock.hidden = false;
      dom.flowLeasesMeta.textContent = flowSectionMeta(leases.length, counts.leases || leases.length, "lease(s)");
      for (const lease of leases) {
        const placement = (lease.node || "?") + " / " + (lease.card_id || "?");
        const device = lease.device_id ? lease.device_id + (lease.partition_id ? " [" + lease.partition_id + "]" : "") : (lease.partition_id || "card-level");
        const source = (lease.source || "scheduler") +
          (lease.claim_id ? " · " + lease.claim_id : "") +
          (lease.claim_uid ? " · uid " + lease.claim_uid.slice(0, 8) : "");
        const windowText = lease.scheduled_start_millis
          ? flowTime(lease.scheduled_start_millis) + " – " + flowTime(lease.scheduled_end_millis) +
            (lease.hard_end_millis ? " · hard " + flowTime(lease.hard_end_millis) : "")
          : flowTime(lease.start_millis) + " – " + (lease.end_millis ? flowTime(lease.end_millis) : "active");
        appendFlowRow(dom.flowLeases, flowColumns.leases, [
          lease.id, lease.pod_id || lease.pod_uid, source, placement, device, lease.state,
          windowText, lease.slices, (lease.memory_mib || 0) + " MiB"
        ]);
      }
    }
    const reservations = Array.isArray(flow.reservations) ? flow.reservations : [];
    if (reservations.length > 0) {
      dom.flowReservationsBlock.hidden = false;
      dom.flowReservationsMeta.textContent = flowSectionMeta(reservations.length, counts.reservations || reservations.length, "reservation(s)");
      for (const item of reservations) {
        const placement = (item.node || "?") + " / " + (item.card_id || "?") +
          (item.device_id ? " / " + item.device_id : "") +
          (item.partition_id ? " [" + item.partition_id + "]" : "");
        const timing = formatDurationMs(Number(item.requested_lead_millis || 0)) + " / " +
          formatDurationMs(Number(item.wait_millis || 0)) + " / " +
          formatDurationMs(Number(item.idle_gap_millis || 0));
        const identity = (item.claim_name || "—") +
          (item.claim_uid ? " · uid " + item.claim_uid.slice(0, 8) : "") +
          (item.lease_id ? " · " + item.lease_id : "");
        const boundPod = item.pod_name
          ? item.pod_name + (item.pod_uid ? " · uid " + item.pod_uid.slice(0, 8) : "")
          : "—";
        appendFlowRow(dom.flowReservations, flowColumns.reservations, [
          item.request_id, item.pod_id, identity, placement,
          flowTime(item.start_millis) + " – " + flowTime(item.end_millis),
          flowTime(item.hold_start_millis), timing, item.state, boundPod
        ]);
      }
    }
    const notifications = Array.isArray(flow.notifications) ? flow.notifications : [];
    if (notifications.length > 0) {
      dom.flowNotificationsBlock.hidden = false;
      dom.flowNotificationsMeta.textContent = flowSectionMeta(notifications.length, counts.notifications || notifications.length, "notification(s)");
      for (const item of notifications) {
        appendFlowRow(dom.flowNotifications, flowColumns.notifications, [
          item.id, item.kind, item.state, item.attempts || 0, flowTime(item.created_at_millis),
          flowTime(item.sent_at_millis), item.last_error || ""
        ]);
      }
    }
  }

  function renderOverview(data, generation) {
    if (generation !== undefined && generation !== overviewGeneration) return;
    if (!data || typeof data !== "object") {
      resetOverview("Unavailable");
      setOverviewError(dom.overviewError, "Unexpected overview response from the server.");
      return;
    }
    renderAccess(normalizeAccess(data.access));
    capabilities = normalizeCapabilities(data.capabilities);
    applyCapabilities();
    const config = data.config && typeof data.config === "object" ? data.config : null;
    dom.overviewConfig.textContent = formatOverviewConfig(config);
    dom.overviewInstance.textContent = formatOverviewInstance(data.version, data.started_at);
    dom.overviewPersistence.textContent = formatOverviewPersistence(data.persistence, data.process_local);
    const revision = config && config.revision !== undefined ? config.revision : data.revision;
    dom.overviewRevision.textContent = revision !== undefined && revision !== null
      ? "Revision " + display(revision)
      : "—";
    updateStaleState(revision);

    const health = data.health && typeof data.health === "object" ? data.health : {};
    renderStateBadge(dom.overviewHealth, health.status, "Unknown", "Healthy");

    const readiness = data.readiness && typeof data.readiness === "object" ? data.readiness : {};
    const ready = Boolean(readiness.ready);
    setBadge(dom.overviewReady, ready ? "online" : "error", ready ? "Ready" : "Not ready");
    dom.overviewReadyReason.textContent = readiness.reason
      ? truncateText(String(readiness.reason), MAX_ERROR_LENGTH)
      : "";

    const telemetry = data.telemetry && typeof data.telemetry === "object" ? data.telemetry : {};
    renderStateBadge(dom.overviewTelemetryState, telemetry.state, "Unknown", "OK");
    dom.overviewTelemetry.textContent = formatOverviewTelemetry(data.telemetry);
    const telemetryError = telemetry.last_error
      ? truncateText(String(telemetry.last_error), MAX_ERROR_LENGTH)
      : "";
    setItemError(dom.overviewTelemetryItem, dom.overviewTelemetryError, telemetryError);

    const inventory = data.inventory && typeof data.inventory === "object" ? data.inventory : {};
    renderStateBadge(dom.overviewInventoryState, inventory.state, "Unknown", "OK");
    dom.overviewInventory.textContent = formatOverviewInventory(data.inventory);
    const inventoryError = inventory.last_error
      ? truncateText(String(inventory.last_error), MAX_ERROR_LENGTH)
      : "";
    setItemError(dom.overviewInventoryItem, dom.overviewInventoryError, inventoryError);

    const topology = data.topology_policy;
    if (topology !== null && topology !== undefined) {
      dom.overviewTopologyRow.hidden = false;
      dom.overviewTopology.textContent = formatTopology(topology);
    } else {
      dom.overviewTopologyRow.hidden = true;
      dom.overviewTopology.textContent = "";
    }

    const formPolicy = formatFormPolicy(data.form_policy);
    if (formPolicy) {
      dom.overviewFormPolicyRow.hidden = false;
      dom.overviewFormPolicy.textContent = formPolicy;
    } else {
      dom.overviewFormPolicyRow.hidden = true;
      dom.overviewFormPolicy.textContent = "";
    }

    setOverviewError(dom.overviewError, "");
    renderFlow(data.flow, generation);
    dom.overviewRefreshed.textContent = "Updated " + formatClockUTC(new Date());
  }

  function beginOverviewRequest(externalSignal) {
    if (overviewController) {
      overviewController.abort();
    }
    overviewController = new AbortController();
    overviewGeneration += 1;
    const controller = overviewController;
    const generation = overviewGeneration;
    let detach = null;
    if (externalSignal) {
      if (externalSignal.aborted) {
        controller.abort();
      } else {
        const onAbort = () => controller.abort();
        externalSignal.addEventListener("abort", onAbort, { once: true });
        detach = () => externalSignal.removeEventListener("abort", onAbort);
      }
    }
    return { controller: controller, generation: generation, detach: detach };
  }

  async function requestOverview(externalSignal) {
    const request = beginOverviewRequest(externalSignal);
    try {
      const data = await api("/admin/overview", { signal: request.controller.signal });
      if (request.generation !== overviewGeneration) return null;
      return { data: data, generation: request.generation };
    } finally {
      if (request.detach) request.detach();
      if (overviewController === request.controller) {
        overviewController = null;
      }
    }
  }

  async function refreshOverview(signal) {
    const result = await requestOverview(signal);
    if (!result) return null;
    renderOverview(result.data, result.generation);
    return result.data;
  }

  function riskyChangeReasons(result) {
    if (!serverState) return [];
    const reasons = [];
    if (capabilities.canDisableGate && serverState.reconcile_enabled && result.values.reconcile_enabled === false) {
      reasons.push("disable the gate (declared-only fits will be admitted without measured free-memory checks)");
    }
    if (capabilities.canZeroMaxAge && Number(serverState.max_age_ms) !== 0 && result.values.max_age_ms === 0) {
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

  function hasUnsavedChanges() {
    return connected && (dirty || normalizeReason(dom.reason.value).length > 0);
  }

  function confirmDiscard(action) {
    if (!hasUnsavedChanges()) return true;
    if (typeof window.confirm !== "function") return false;
    return window.confirm("Discard unsaved changes and " + action + "?");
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
    dom.reason.value = "";
    dom.weightsError.textContent = "";
    dom.weightsError.hidden = true;
    dom.weightsTotal.textContent = formatTotal(null);
    dom.weightsTotal.classList.remove("is-invalid");
    dom.revision.textContent = "Not connected";
    serverState = null;
    touched.clear();
    dirty = false;
    dom.dirty.hidden = true;
    configStale = false;
    staleServerRevision = 0;
    if (dom.configStale) dom.configStale.hidden = true;
  }

  function resetSessionView() {
    resetSettingsView();
    resetAccess();
    resetCapabilities();
    resetOverview("Not loaded");
    clearAudit("Connect to load the audit log.");
    syncControls();
  }

  function dropToken() {
    activeToken = "";
    storeToken("");
  }

  function handleUnauthorized() {
    stopAutoRefresh();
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
    configGeneration += 1;
    return { controller: loadController, seq: loadSeq, generation: configGeneration };
  }

  async function loadConfig(options) {
    const opts = options || {};
    if (busy || refreshing) return;
    const source = opts.source || "initial";
    const fromConnect = Boolean(opts.fromConnect);
    busy = fromConnect ? "connect" : "loading";
    syncControls();
    const hadDirty = dirty;
    const request = beginLoadController();
    const seq = request.seq;
    const generation = request.generation;
    const signal = request.controller.signal;
    setStatus(fromConnect ? "Connecting..." : "Loading configuration...", "info");

    try {
      const raw = await api("/admin/config", { signal: signal });
      if (seq !== loadSeq || generation !== configGeneration) return;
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
      if (seq !== loadSeq || generation !== configGeneration) return;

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
      if (seq !== loadSeq || generation !== configGeneration) return;

      let message;
      if (source === "reload") {
        message = "Reloaded. Revision " + state.revision + ".";
        if (hadDirty) message += " Unsaved edits were discarded.";
      } else {
        message = "Connected. Revision " + state.revision + ".";
      }
      if (accessKnown && !canWrite) {
        message += " Read-only access: configuration editing is disabled.";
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
      if (seq !== loadSeq || generation !== configGeneration) return;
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
      if (seq === loadSeq && generation === configGeneration) {
        busy = "";
        syncControls();
        if (connected) {
          scheduleAutoRefresh();
        } else {
          stopAutoRefresh();
        }
      }
    }
  }

  async function refreshStatus() {
    if (busy || refreshing || !connected || !activeToken) return;
    refreshing = true;
    syncControls();
    setStatus("Refreshing status and audit log...", "info");
    if (statusController) {
      statusController.abort();
    }
    statusController = new AbortController();
    const controller = statusController;
    const signal = controller.signal;
    let overviewError = null;
    let auditError = null;

    try {
      try {
        const result = await requestOverview(signal);
        if (statusController !== controller) return;
        if (result) {
          renderOverview(result.data, result.generation);
        }
      } catch (error) {
        if (isAbortError(error)) return;
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        overviewError = error;
        setOverviewError(dom.overviewError, "Status refresh failed: " + errorText(error));
      }
      if (statusController !== controller) return;

      try {
        const data = await api("/admin/audit", { signal: signal });
        if (statusController !== controller) return;
        renderAudit(data);
      } catch (error) {
        if (isAbortError(error)) return;
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        auditError = error;
      }
      if (statusController !== controller) return;

      const stamp = formatClockUTC(new Date());
      if (overviewError && auditError) {
        setStatus(
          "Status refresh failed: " + errorText(overviewError) +
          " Audit refresh failed: " + errorText(auditError),
          "error"
        );
      } else if (overviewError) {
        setStatus("Status refresh failed: " + errorText(overviewError), "error");
      } else if (auditError) {
        setStatus(
          "Status refreshed at " + stamp + ", but audit refresh failed: " + errorText(auditError),
          "warn"
        );
      } else {
        let message = "Status and audit refreshed at " + stamp + ".";
        if (accessKnown && !canWrite) {
          message += " This token is read-only; configuration editing stays disabled.";
        }
        setStatus(message, "ok");
      }
    } finally {
      if (statusController === controller) {
        statusController = null;
      }
      refreshing = false;
      syncControls();
    }
  }

  function stopAutoRefresh() {
    if (autoRefreshTimer) {
      clearTimeout(autoRefreshTimer);
      autoRefreshTimer = null;
    }
    if (autoRefreshController) {
      autoRefreshController.abort();
      autoRefreshController = null;
    }
  }

  function scheduleAutoRefresh() {
    if (autoRefreshTimer) {
      clearTimeout(autoRefreshTimer);
      autoRefreshTimer = null;
    }
    if (!autoRefreshEnabled || !connected || !activeToken || document.hidden) return;
    autoRefreshTimer = setTimeout(runAutoRefresh, AUTO_REFRESH_INTERVAL_MS);
  }

  async function runAutoRefresh() {
    autoRefreshTimer = null;
    if (!autoRefreshEnabled || !connected || !activeToken || document.hidden) return;
    if (busy || refreshing) {
      scheduleAutoRefresh();
      return;
    }
    if (autoRefreshController) autoRefreshController.abort();
    const controller = new AbortController();
    autoRefreshController = controller;
    try {
      const result = await requestOverview(controller.signal);
      if (autoRefreshController !== controller || !connected || !activeToken || document.hidden) return;
      if (result) {
        renderOverview(result.data, result.generation);
      }
    } catch (error) {
      if (isAbortError(error)) return;
      if (error.status === 401) {
        handleUnauthorized();
        return;
      }
      setOverviewError(dom.overviewError, "Auto-refresh failed: " + errorText(error));
    } finally {
      if (autoRefreshController === controller) autoRefreshController = null;
      if (autoRefreshEnabled && connected && activeToken && !document.hidden) scheduleAutoRefresh();
    }
  }

  async function connect() {
    if (busy || refreshing) return;
    const candidate = dom.token.value.trim();
    if (!candidate) {
      setStatus("Enter the admin token to connect.", "warn");
      dom.token.focus();
      return;
    }
    if (connected && hasUnsavedChanges() && !confirmDiscard("switch token")) {
      setStatus("Token switch cancelled. Your edits are kept.", "info");
      return;
    }
    activeToken = candidate;
    connected = false;
    resetSessionView();
    await loadConfig({ fromConnect: true, persistToken: true, source: "connect" });
  }

  function disconnect() {
    if (busy || refreshing) return;
    if (!confirmDiscard("disconnect")) {
      setStatus("Disconnect cancelled. Your edits are kept.", "info");
      return;
    }
    stopAutoRefresh();
    dropToken();
    connected = false;
    resetSessionView();
    dom.token.value = "";
    setStatus("Disconnected. The token was cleared from this tab.", "info");
    syncControls();
  }

  function reload() {
    if (busy || refreshing || !activeToken) return;
    if (!confirmDiscard("reload configuration from the server")) {
      setStatus("Reload cancelled. Your edits are kept.", "info");
      return;
    }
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
    if (busy || refreshing || !connected || !activeToken) return;
    if (!canWrite) {
      setStatus("Read-only access: configuration editing is disabled.", "warn");
      return;
    }
    if (configStale) {
      setStatus(
        "Configuration changed on the server (revision " + display(staleServerRevision) +
        "). Select Reload before applying to avoid overwriting newer changes.",
        "error"
      );
      return;
    }
    const result = updateFormState(true);
    if (!result.valid) {
      setStatus("Fix the highlighted fields before applying.", "error");
      focusFirstInvalid(result.errors);
      return;
    }
    if (!capabilities.canDisableGate && result.values.reconcile_enabled === false) {
      setStatus("Strict freshness requires the gate to stay enabled on this listener.", "error");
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

    const reason = normalizeReason(dom.reason.value);
    const headers = {
      "Content-Type": "application/json",
      "If-Match": '"' + String(serverState.revision) + '"'
    };
    if (reason) {
      headers["X-Audit-Reason"] = reason;
    }

    if (configWriteController) configWriteController.abort();
    const controller = new AbortController();
    configWriteController = controller;
    configGeneration += 1;
    const generation = configGeneration;
    busy = "saving";
    syncControls();
    setStatus("Applying changes...", "info");
    try {
      const raw = await api("/admin/config", {
        method: "PUT",
        headers: headers,
        body: JSON.stringify(result.patch),
        signal: controller.signal
      });
      if (generation !== configGeneration) return;
      const state = normalizeState(raw);
      connected = true;
      fillState(state);

      let auditError = null;
      try {
        await refreshAudit();
      } catch (error) {
        if (isAbortError(error)) return;
        if (error.status === 401) {
          handleUnauthorized();
          return;
        }
        auditError = error;
      }
      if (generation !== configGeneration) return;
      let overviewError = null;
      try {
        await refreshOverview();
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
      if (generation !== configGeneration) return;
      if (auditError || overviewError) {
        const failures = [];
        if (auditError) failures.push("Audit refresh failed: " + errorText(auditError));
        if (overviewError) failures.push("Status refresh failed: " + errorText(overviewError));
        setStatus("Applied. Revision " + state.revision + ". " + failures.join(" "), "warn");
      } else {
        setStatus("Applied. Revision " + state.revision + ".", "ok");
      }
    } catch (error) {
      if (isAbortError(error)) return;
      if (generation !== configGeneration) return;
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
      if (configWriteController === controller) {
        configWriteController = null;
      }
      if (generation === configGeneration) {
        busy = "";
        syncControls();
      }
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
    if (dom.reloadStale) {
      dom.reloadStale.addEventListener("click", reload);
    }
    dom.refreshStatus.addEventListener("click", refreshStatus);
    if (dom.autoRefresh) {
      dom.autoRefresh.addEventListener("change", () => {
        autoRefreshEnabled = dom.autoRefresh.checked;
        if (autoRefreshEnabled) {
          scheduleAutoRefresh();
        } else {
          stopAutoRefresh();
        }
      });
    }
    document.addEventListener("visibilitychange", () => {
      if (document.hidden) {
        stopAutoRefresh();
      } else {
        scheduleAutoRefresh();
      }
    });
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
    window.addEventListener("beforeunload", (event) => {
      stopAutoRefresh();
      if (!hasUnsavedChanges()) return undefined;
      event.preventDefault();
      event.returnValue = "";
      return "";
    });
  }

  function init() {
    if (dom.autoRefresh) autoRefreshEnabled = dom.autoRefresh.checked;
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
