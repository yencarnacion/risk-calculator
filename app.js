(function () {
  "use strict";

  const STORE_KEY = "risk-calculator-state-v1";
  const BUILT_IN_DEFAULT_SETTINGS = {
    dailyStop: 3000,
    riskPercents: { "A+": 0.8, A: 0.3, B: 0.15, C: 0.05 }
  };
  const DEFAULT_SETTINGS = normalizeClientSettings(window.RISK_CALCULATOR_DEFAULT_SETTINGS || {}, BUILT_IN_DEFAULT_SETTINGS);
  const API_BASE = new URL("api/", document.baseURI);

  const state = loadState();
  let selectedGrade = state.selectedGrade || "A+";
  let selectedDirection = state.selectedDirection || "long";
  let settings = state.settings || DEFAULT_SETTINGS;

  const els = {
    ticker: document.getElementById("ticker"),
    price: document.getElementById("price"),
    stop: document.getElementById("stop"),
    warning: document.getElementById("warning"),
    shares: document.getElementById("shares"),
    riskAmount: document.getElementById("riskAmount"),
    stopDistance: document.getElementById("stopDistance"),
    positionValue: document.getElementById("positionValue"),
    saveTrade: document.getElementById("saveTrade"),
    clearForm: document.getElementById("clearForm"),
    logList: document.getElementById("logList"),
    logCount: document.getElementById("logCount"),
    syncStatus: document.getElementById("syncStatus"),
    clock: document.getElementById("clock"),
    settingsButton: document.getElementById("settingsButton"),
    settingsDialog: document.getElementById("settingsDialog"),
    settingsForm: document.getElementById("settingsForm"),
    dailyStop: document.getElementById("dailyStop")
  };

  boot();

  function boot() {
    if ("serviceWorker" in navigator) {
      navigator.serviceWorker.register("sw.js").then((registration) => {
        registration.update().catch(() => {});
      }).catch(() => {});
    }
    restoreDraft();
    bindEvents();
    applySegments();
    renderSettings();
    renderCalc();
    renderLog();
    updateClock();
    setInterval(updateClock, 1000);
    loadServerSettings();
    syncNow();
    setInterval(syncNow, 15000);
    setTimeout(() => els.price.focus(), 250);
  }

  function bindEvents() {
    document.querySelectorAll("[data-grade]").forEach((button) => {
      button.addEventListener("click", () => {
        selectedGrade = button.dataset.grade;
        state.selectedGrade = selectedGrade;
        persist();
        applySegments();
        renderCalc();
      });
    });
    document.querySelectorAll("[data-direction]").forEach((button) => {
      button.addEventListener("click", () => {
        selectedDirection = button.dataset.direction;
        state.selectedDirection = selectedDirection;
        persist();
        applySegments();
        renderCalc();
      });
    });
    [els.ticker, els.price, els.stop].forEach((input) => {
      input.addEventListener("input", () => {
        saveDraft();
        renderCalc();
      });
    });
    els.ticker.addEventListener("input", () => {
      els.ticker.value = cleanTicker(els.ticker.value);
    });
    els.ticker.addEventListener("keydown", advanceOnEnter(els.price));
    els.price.addEventListener("keydown", advanceOnEnter(els.stop));
    els.stop.addEventListener("keydown", (event) => {
      if (event.key === "Enter") {
        event.preventDefault();
        saveTrade();
      }
    });
    els.saveTrade.addEventListener("click", saveTrade);
    els.clearForm.addEventListener("click", clearForm);
    els.settingsButton.addEventListener("click", openSettings);
    els.settingsForm.addEventListener("submit", saveSettings);
    window.addEventListener("online", syncNow);
  }

  function advanceOnEnter(next) {
    return function (event) {
      if (event.key === "Enter") {
        event.preventDefault();
        next.focus();
        next.select();
      }
    };
  }

  async function loadServerSettings() {
    try {
      const res = await fetch(apiURL("settings"), { cache: "no-store" });
      if (!res.ok) throw new Error("settings unavailable");
      settings = normalizeClientSettings(await res.json(), DEFAULT_SETTINGS);
      state.settings = settings;
      persist();
      renderSettings();
      renderCalc();
      setSyncStatus("online");
    } catch (err) {
      setSyncStatus("offline");
    }
  }

  function openSettings() {
    renderSettings();
    if (typeof els.settingsDialog.showModal === "function") {
      els.settingsDialog.showModal();
      els.dailyStop.focus();
      els.dailyStop.select();
    }
  }

  async function saveSettings(event) {
    event.preventDefault();
    const next = {
      dailyStop: num(els.dailyStop.value) || DEFAULT_SETTINGS.dailyStop,
      riskPercents: { ...settings.riskPercents }
    };
    document.querySelectorAll("[data-risk-grade]").forEach((input) => {
      next.riskPercents[input.dataset.riskGrade] = clamp(num(input.value) / 100, 0.01, 1);
    });
    settings = next;
    state.settings = settings;
    state.pendingSettings = settings;
    persist();
    renderCalc();
    els.settingsDialog.close();
    await syncNow();
  }

  function renderSettings() {
    els.dailyStop.value = Math.round(settings.dailyStop || DEFAULT_SETTINGS.dailyStop);
    document.querySelectorAll("[data-risk-grade]").forEach((input) => {
      const pct = settings.riskPercents?.[input.dataset.riskGrade] ?? DEFAULT_SETTINGS.riskPercents[input.dataset.riskGrade];
      input.value = Math.round(pct * 100);
    });
  }

  function applySegments() {
    document.querySelectorAll("[data-grade]").forEach((button) => {
      button.classList.toggle("is-selected", button.dataset.grade === selectedGrade);
    });
    document.querySelectorAll("[data-direction]").forEach((button) => {
      button.classList.toggle("is-selected", button.dataset.direction === selectedDirection);
    });
  }

  function renderCalc() {
    const calc = calculate();
    els.shares.textContent = calc.shares.toLocaleString();
    els.riskAmount.textContent = money(calc.riskAmount, 0);
    els.stopDistance.textContent = money(calc.stopDistance, 4);
    els.positionValue.textContent = money(calc.positionValue, 0);
    if (calc.warning) {
      els.warning.hidden = false;
      els.warning.textContent = calc.warning;
    } else {
      els.warning.hidden = true;
      els.warning.textContent = "";
    }
  }

  function calculate() {
    const price = num(els.price.value);
    const stop = num(els.stop.value);
    const riskPercent = settings.riskPercents?.[selectedGrade] ?? DEFAULT_SETTINGS.riskPercents[selectedGrade];
    const dailyStop = num(settings.dailyStop) || DEFAULT_SETTINGS.dailyStop;
    const riskAmount = dailyStop * riskPercent;
    const stopDistance = price > 0 && stop > 0 ? Math.abs(price - stop) : 0;
    const shares = stopDistance > 0 ? Math.floor(riskAmount / stopDistance) : 0;
    const positionValue = shares * price;
    let warning = "";
    if (price > 0 && stop > 0 && selectedDirection === "long" && stop >= price) {
      warning = "Long trades usually need the stop below price.";
    }
    if (price > 0 && stop > 0 && selectedDirection === "short" && stop <= price) {
      warning = "Short trades usually need the stop above price.";
    }
    return { price, stop, riskPercent, dailyStop, riskAmount, stopDistance, shares, positionValue, warning };
  }

  function saveTrade() {
    const calc = calculate();
    if (calc.price <= 0 || calc.stop <= 0 || calc.stopDistance <= 0 || calc.shares <= 0) {
      pulseWarning("Enter price and stop so share size can be calculated.");
      return;
    }
    const now = new Date();
    const trade = {
      clientId: cryptoId(),
      tradeDate: localDate(now),
      gradedAt: now.toISOString(),
      entryTime: now.toISOString(),
      ticker: cleanTicker(els.ticker.value),
      grade: selectedGrade,
      direction: selectedDirection,
      price: round(calc.price, 4),
      stop: round(calc.stop, 4),
      stopDistance: round(calc.stopDistance, 4),
      riskPercent: round(calc.riskPercent, 4),
      dailyStop: round(calc.dailyStop, 2),
      riskAmount: round(calc.riskAmount, 2),
      shares: calc.shares,
      positionValue: round(calc.positionValue, 2),
      status: "open",
      notes: ""
    };
    state.trades.unshift(trade);
    markDirty(trade.clientId);
    persist();
    clearForm({ keepTicker: true });
    renderLog();
    syncNow();
  }

  function clearForm(opts) {
    const keepTicker = opts && opts.keepTicker;
    if (!keepTicker) els.ticker.value = "";
    els.price.value = "";
    els.stop.value = "";
    saveDraft();
    renderCalc();
    els.price.focus();
  }

  function pulseWarning(message) {
    els.warning.hidden = false;
    els.warning.textContent = message;
    els.warning.animate([{ transform: "translateX(0)" }, { transform: "translateX(4px)" }, { transform: "translateX(0)" }], { duration: 180 });
  }

  function renderLog() {
    const today = localDate(new Date());
    const trades = state.trades.filter((trade) => trade.tradeDate === today);
    els.logCount.textContent = `${trades.length} ${trades.length === 1 ? "trade" : "trades"}`;
    if (trades.length === 0) {
      els.logList.innerHTML = '<p class="empty">No trades logged today.</p>';
      return;
    }
    els.logList.innerHTML = "";
    trades.forEach((trade) => {
      const row = document.createElement("article");
      row.className = "trade-row";
      const title = trade.ticker || "NO TICKER";
      const exitText = trade.exitTime ? `Exit ${money(trade.exitPrice, 4)} ${timeText(trade.exitTime)}` : "Open";
      row.innerHTML = `
        <div>
          <div class="trade-title">
            <strong>${escapeHTML(title)}</strong>
            <span class="badge">${trade.grade}</span>
            <span class="badge">${trade.direction}</span>
            <span class="badge">${trade.shares.toLocaleString()} sh</span>
          </div>
          <div class="trade-meta">${timeText(trade.entryTime)} entry ${money(trade.price, 4)} stop ${money(trade.stop, 4)} risk ${money(trade.riskAmount, 0)} - ${exitText}</div>
        </div>
        <div class="exit-tools">
          <input type="number" inputmode="decimal" step="0.0001" placeholder="exit" aria-label="Exit price">
          <button type="button">Exit</button>
        </div>
      `;
      const input = row.querySelector("input");
      const button = row.querySelector("button");
      input.value = trade.exitPrice || "";
      button.addEventListener("click", () => closeTrade(trade.clientId, input.value));
      input.addEventListener("keydown", (event) => {
        if (event.key === "Enter") {
          event.preventDefault();
          closeTrade(trade.clientId, input.value);
        }
      });
      els.logList.appendChild(row);
    });
  }

  function closeTrade(clientId, exitValue) {
    const trade = state.trades.find((item) => item.clientId === clientId);
    if (!trade) return;
    const exitPrice = num(exitValue);
    if (exitPrice <= 0) return;
    trade.exitPrice = round(exitPrice, 4);
    trade.exitTime = new Date().toISOString();
    trade.status = "closed";
    markDirty(clientId);
    persist();
    renderLog();
    syncNow();
  }

  async function syncNow() {
    if (state.pendingSettings) {
      try {
        const res = await fetch(apiURL("settings"), {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(state.pendingSettings)
        });
        if (!res.ok) throw new Error("settings sync failed");
        settings = await res.json();
        state.settings = settings;
        delete state.pendingSettings;
      } catch (err) {
        setSyncStatus("offline");
        persist();
        return;
      }
    }
    const dirty = state.trades.filter((trade) => state.dirtyIds.includes(trade.clientId));
    if (dirty.length === 0) {
      setSyncStatus(navigator.onLine ? "online" : "offline");
      persist();
      return;
    }
    try {
      const res = await fetch(apiURL("trades/sync"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ trades: dirty })
      });
      if (!res.ok) throw new Error("trade sync failed");
      const data = await res.json();
      const synced = new Set((data.trades || dirty).map((trade) => trade.clientId));
      state.dirtyIds = state.dirtyIds.filter((id) => !synced.has(id));
      const byID = new Map(state.trades.map((trade) => [trade.clientId, trade]));
      (data.trades || []).forEach((serverTrade) => {
        const local = byID.get(serverTrade.clientId);
        if (local) {
          local.serverReceivedAt = serverTrade.serverReceivedAt || local.serverReceivedAt;
          local.syncedAt = serverTrade.syncedAt || local.syncedAt;
        }
      });
      setSyncStatus("online");
    } catch (err) {
      setSyncStatus("offline");
    }
    persist();
  }

  function setSyncStatus(mode) {
    const pending = state.dirtyIds.length + (state.pendingSettings ? 1 : 0);
    els.syncStatus.className = `sync-dot ${mode}`;
    if (mode === "online") {
      els.syncStatus.textContent = pending ? `syncing ${pending}` : "synced";
    } else {
      els.syncStatus.textContent = pending ? `offline ${pending}` : "offline-ready";
    }
  }

  function updateClock() {
    els.clock.textContent = new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  }

  function loadState() {
    try {
      const parsed = JSON.parse(localStorage.getItem(STORE_KEY) || "{}");
      return {
        trades: Array.isArray(parsed.trades) ? parsed.trades : [],
        dirtyIds: Array.isArray(parsed.dirtyIds) ? parsed.dirtyIds : [],
        settings: normalizeClientSettings(parsed.settings || {}, DEFAULT_SETTINGS),
        pendingSettings: parsed.pendingSettings,
        selectedGrade: parsed.selectedGrade,
        selectedDirection: parsed.selectedDirection,
        draft: parsed.draft || {}
      };
    } catch (err) {
      return { trades: [], dirtyIds: [], settings: DEFAULT_SETTINGS, draft: {} };
    }
  }

  function normalizeClientSettings(value, fallback) {
    const defaults = fallback || { dailyStop: 0, riskPercents: {} };
    const defaultRiskPercents = defaults.riskPercents || {};
    const riskPercents = value.riskPercents || {};
    return {
      dailyStop: num(value.dailyStop) || defaults.dailyStop,
      riskPercents: {
        "A+": num(riskPercents["A+"]) || num(defaultRiskPercents["A+"]),
        A: num(riskPercents.A) || num(defaultRiskPercents.A),
        B: num(riskPercents.B) || num(defaultRiskPercents.B),
        C: num(riskPercents.C) || num(defaultRiskPercents.C)
      }
    };
  }

  function persist() {
    localStorage.setItem(STORE_KEY, JSON.stringify(state));
    setSyncStatus(state.dirtyIds.length || state.pendingSettings ? "offline" : navigator.onLine ? "online" : "offline");
  }

  function apiURL(path) {
    return new URL(path, API_BASE).toString();
  }

  function markDirty(clientId) {
    if (!state.dirtyIds.includes(clientId)) {
      state.dirtyIds.push(clientId);
    }
  }

  function saveDraft() {
    state.draft = {
      ticker: els.ticker.value,
      price: els.price.value,
      stop: els.stop.value
    };
    persist();
  }

  function restoreDraft() {
    els.ticker.value = state.draft?.ticker || "";
    els.price.value = state.draft?.price || "";
    els.stop.value = state.draft?.stop || "";
  }

  function cleanTicker(value) {
    return String(value || "").toUpperCase().replace(/[^A-Z0-9.-]/g, "").slice(0, 12);
  }

  function cryptoId() {
    if (window.crypto && crypto.randomUUID) return crypto.randomUUID();
    return `trade-${Date.now()}-${Math.random().toString(16).slice(2)}`;
  }

  function localDate(date) {
    const y = date.getFullYear();
    const m = String(date.getMonth() + 1).padStart(2, "0");
    const d = String(date.getDate()).padStart(2, "0");
    return `${y}-${m}-${d}`;
  }

  function timeText(iso) {
    if (!iso) return "";
    return new Date(iso).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  }

  function num(value) {
    const parsed = Number.parseFloat(String(value || "").replace(/[$,]/g, ""));
    return Number.isFinite(parsed) ? parsed : 0;
  }

  function clamp(value, min, max) {
    return Math.max(min, Math.min(max, value));
  }

  function round(value, places) {
    const p = 10 ** places;
    return Math.round((value + Number.EPSILON) * p) / p;
  }

  function money(value, places) {
    const rounded = round(value || 0, places);
    return rounded.toLocaleString(undefined, {
      style: "currency",
      currency: "USD",
      minimumFractionDigits: places > 0 ? Math.min(2, places) : 0,
      maximumFractionDigits: places
    });
  }

  function escapeHTML(value) {
    return String(value).replace(/[&<>"']/g, (char) => ({
      "&": "&amp;",
      "<": "&lt;",
      ">": "&gt;",
      '"': "&quot;",
      "'": "&#039;"
    })[char]);
  }
})();
