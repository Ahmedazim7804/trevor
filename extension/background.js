const api = globalThis.browser ?? globalThis.chrome;
const useHistory = Boolean(api.history?.onVisited);
const BATCH = 500;
const MAX_QUEUE = 100000;
const SKIPPED = new Set(["auto_subframe", "manual_subframe", "embed", "framed_link", "download"]);
let flushing = false;

const isWeb = (url) => /^https?:\/\//.test(url);

async function setStatus(patch) {
  const { status = {} } = await api.storage.local.get("status");
  await api.storage.local.set({ status: { ...status, ...patch } });
}

async function enqueue(visit) {
  await api.storage.local.set({ [`q:${visit.visited_at}:${visit.url}`]: visit });
  flush();
}

async function flush() {
  if (flushing) return;
  flushing = true;
  try {
    const { server, token, status } = await api.storage.local.get(["server", "token", "status"]);
    if (!server || !token || status?.unauthorized) return;
    for (;;) {
      const all = await api.storage.local.get(null);
      let keys = Object.keys(all).filter((k) => k.startsWith("q:")).sort();
      if (keys.length > MAX_QUEUE) {
        await api.storage.local.remove(keys.slice(0, keys.length - MAX_QUEUE));
        keys = keys.slice(keys.length - MAX_QUEUE);
      }
      await setStatus({ queued: keys.length });
      if (!keys.length) return;
      const batch = keys.slice(0, BATCH);
      let res;
      try {
        res = await fetch(`${server}/api/visits`, {
          method: "POST",
          headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
          body: JSON.stringify({
            ext_version: api.runtime.getManifest().version,
            visits: batch.map((k) => all[k]),
          }),
        });
      } catch {
        await setStatus({ error: "Cannot reach the server. Visits are queued and will be retried." });
        return;
      }
      if (res.status === 401) {
        await setStatus({ unauthorized: true, error: "The server rejected the token. Pair again in the options page." });
        return;
      }
      if (!res.ok) {
        await setStatus({ error: `The server answered ${res.status}.` });
        return;
      }
      await api.storage.local.remove(batch);
      await setStatus({ lastOk: Date.now(), error: "", queued: keys.length - batch.length });
    }
  } finally {
    flushing = false;
  }
}

if (useHistory) {
  api.history.onVisited.addListener(async (item) => {
    if (!isWeb(item.url)) return;
    const visits = await api.history.getVisits({ url: item.url });
    if (!visits.length) return;
    const latest = visits.reduce((a, b) => (b.visitTime > a.visitTime ? b : a));
    if (latest.isLocal === false || SKIPPED.has(latest.transition)) return;
    await enqueue({ url: item.url, title: item.title || "", visited_at: Math.floor(latest.visitTime) });
  });
} else {
  const lastKey = (tabId) => `last:${tabId}`;

  async function record(details) {
    if (details.frameId !== 0 || !isWeb(details.url)) return;
    const tab = await api.tabs.get(details.tabId).catch(() => null);
    if (!tab || tab.incognito) return;
    const key = lastKey(details.tabId);
    const stored = (await api.storage.session.get(key))[key];
    if (stored?.url === details.url && (details.transitionType === "reload" || details.transitionType === undefined)) return;
    const visit = { url: details.url, title: "", visited_at: Math.floor(details.timeStamp) };
    await api.storage.session.set({ [key]: visit });
    await enqueue(visit);
  }

  api.webNavigation.onCommitted.addListener(record);
  api.webNavigation.onHistoryStateUpdated.addListener(record);
  api.webNavigation.onCompleted.addListener(async (details) => {
    if (details.frameId !== 0) return;
    const key = lastKey(details.tabId);
    const stored = (await api.storage.session.get(key))[key];
    if (!stored || stored.url !== details.url) return;
    const tab = await api.tabs.get(details.tabId).catch(() => null);
    if (!tab?.title || tab.incognito) return;
    await enqueue({ ...stored, title: tab.title });
  });
}

api.runtime.onStartup.addListener(flush);
api.runtime.onInstalled.addListener(flush);
api.alarms.onAlarm.addListener(flush);
api.alarms.get("flush").then((alarm) => {
  if (!alarm) api.alarms.create("flush", { periodInMinutes: 1 });
});
api.runtime.onMessage.addListener((message) => {
  if (message?.type === "flush") flush();
});
setStatus({ mode: useHistory ? "history API" : "navigation events" });
