const tg = window.Telegram.WebApp;
tg.ready();
tg.expand();

async function apiFetch(path, options = {}) {
  const initData = tg.initData;
  try {
    const res = await fetch(path, {
      ...options,
      headers: {
        "Authorization": "tma " + initData,
        "Content-Type": "application/json",
        ...(options.headers || {}),
      },
    });
    return res;
  } catch (e) {
    showError("Network error. Please try again.");
    return {
      ok: false,
      status: 0,
      json: async () => ({ error: "Network error. Please try again." }),
    };
  }
}

async function safeJson(res) {
  try {
    return await res.json();
  } catch (e) {
    return {};
  }
}

function localDateStr(d = new Date()) {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function escapeHtml(s) {
  return String(s ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function showError(msg) {
  const el = document.getElementById("error");
  if (el) { el.textContent = msg; el.style.display = "block"; }
}

function hideError() {
  const el = document.getElementById("error");
  if (el) el.style.display = "none";
}
