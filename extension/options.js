const api = globalThis.browser ?? globalThis.chrome;
const server = document.getElementById("server");
const token = document.getElementById("token");
const message = document.getElementById("message");

function say(text, tone = "") {
  message.className = tone;
  message.textContent = text;
}

api.storage.local.get(["server", "token"]).then((saved) => {
  server.value = saved.server ?? "";
  token.value = saved.token ?? "";
});

document.getElementById("reveal").addEventListener("click", () => {
  token.type = token.type === "password" ? "text" : "password";
});

document.getElementById("save").addEventListener("click", async () => {
  const address = server.value.trim().replace(/\/+$/, "");
  const secret = token.value.trim();
  say("Checking…");
  try {
    const res = await fetch(`${address}/api/whoami`, { headers: { Authorization: `Bearer ${secret}` } });
    if (!res.ok) {
      say(res.status === 401 ? "Token rejected." : `Server answered ${res.status}.`, "bad");
      return;
    }
    const { device } = await res.json();
    const { status = {} } = await api.storage.local.get("status");
    await api.storage.local.set({ server: address, token: secret, status: { ...status, unauthorized: false, error: "" } });
    api.runtime.sendMessage({ type: "flush" });
    say(`Connected as ${device}`, "ok");
  } catch {
    say("Can't reach that address.", "bad");
  }
});
