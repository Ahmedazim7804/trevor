const api = globalThis.browser ?? globalThis.chrome;
const $ = (id) => document.getElementById(id);

function ago(ms) {
  const s = Math.floor((Date.now() - ms) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

async function show() {
  const { status = {}, server, token } = await api.storage.local.get(["status", "server", "token"]);
  const queued = status.queued ?? 0;
  let tone = "ok";
  let text = "Synced";
  let fix = "";
  if (!server || !token) {
    tone = "";
    text = "Not connected";
    fix = "Connect";
  } else if (status.unauthorized) {
    tone = "bad";
    text = "Token rejected";
    fix = "Fix";
  } else if (status.error) {
    tone = "warn";
    text = queued ? `Offline · ${queued} waiting` : "Offline";
  } else if (queued) {
    tone = "warn";
    text = `${queued} waiting`;
  }
  $("dot").className = "dot " + tone;
  $("state").textContent = text;
  $("when").textContent = status.lastOk ? ago(status.lastOk) : "";
  $("fix").hidden = !fix;
  $("fix").textContent = fix;
}

$("send").addEventListener("click", () => {
  $("send").classList.add("spin");
  api.runtime.sendMessage({ type: "flush" });
  setTimeout(() => $("send").classList.remove("spin"), 800);
});
$("settings").addEventListener("click", () => api.runtime.openOptionsPage());
$("fix").addEventListener("click", () => api.runtime.openOptionsPage());
api.storage.onChanged.addListener(show);
show();
