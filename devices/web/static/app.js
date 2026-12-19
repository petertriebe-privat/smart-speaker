// The assistant's page: signing in, the conversations, the chat. The other side is the gateway
// (core/internal/webgate/hub.go) and behind it the assistant (core/internal/webchat).
import { api, enrol, login, requestCode } from "./passkey.js";
import { linkTarget, render } from "./markdown.js";
import { Voice } from "./voice.js";

const $ = (id) => document.getElementById(id);
const MAX_FILE = 8 << 20;
const TOUCH = matchMedia("(pointer: coarse)").matches;

let assistant = "Assistent";
let chats = [];      // {id, title, updated, running}
let chat = blank();  // the open one
let file = null;     // {name, mime, data, thumb} to send along
let socket = null;
let online = false;  // gateway and assistant are there

function blank() { return { id: "", title: "", messages: [], running: false, draft: "", tool: "", ref: "" }; }

function h(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

function button(text, action, cls = "quiet") {
  const b = h("button", cls, text);
  b.type = "button";
  b.addEventListener("click", action);
  return b;
}

// --- Signing in -------------------------------------------------------------------------------

function setName(name) {
  if (!name) return;
  assistant = name;
  document.querySelectorAll(".name").forEach((e) => { e.textContent = name; });
  setTitle();
}

function showGate(error = "") {
  $("app").hidden = true;
  $("gate").hidden = false;
  $("gate-login").hidden = false;
  $("gate-code").hidden = true;
  $("gate-error").textContent = window.PublicKeyCredential ? error : "Dieser Browser kann keine Passkeys.";
}

// step runs one step of signing in, with the buttons off meanwhile.
async function step(action) {
  const buttons = $("gate").querySelectorAll("button");
  buttons.forEach((b) => { b.disabled = true; });
  $("gate-error").textContent = "";
  try {
    await action();
  } catch (e) {
    $("gate-error").textContent = e.message;
  } finally {
    buttons.forEach((b) => { b.disabled = false; });
  }
}

$("gate-login").addEventListener("submit", (e) => {
  e.preventDefault();
  step(async () => { await login(); start(); });
});
$("gate-new").addEventListener("click", () => step(async () => {
  await requestCode();
  $("gate-login").hidden = true;
  $("gate-code").hidden = false;
  $("code").value = "";
  $("code").focus();
}));
$("gate-back").addEventListener("click", () => showGate());
$("gate-code").addEventListener("submit", (e) => {
  e.preventDefault();
  step(async () => { await enrol($("code").value); start(); });
});

// --- The connection ---------------------------------------------------------------------------

let retry = 0, retryTimer = 0;

function send(message) {
  if (socket?.readyState !== WebSocket.OPEN) return false;
  socket.send(JSON.stringify(message));
  return true;
}
const ask = (op, more = {}) => send({ t: "chat", op, ...more });

function setOnline(gateway, core) {
  online = gateway && core;
  $("offline").hidden = online;
  $("offline").textContent = gateway ? assistant + " startet gerade oder ist nicht erreichbar." : "Keine Verbindung. Neuer Versuch läuft.";
  updateComposer();
}

function connect() {
  clearTimeout(retryTimer);
  const ws = new WebSocket(location.origin.replace(/^http/, "ws") + "/ws");
  ws.binaryType = "arraybuffer";
  socket = ws;
  $("approvals").replaceChildren(); // what is still open comes again
  ws.addEventListener("message", ({ data }) => {
    if (data instanceof ArrayBuffer) voice.sound(data);
    else receive(JSON.parse(data));
  });
  ws.addEventListener("open", () => { retry = 0; });
  ws.addEventListener("close", async () => {
    if (socket !== ws) return;
    socket = null;
    voice.gone();
    setOnline(false, false);
    // signed out elsewhere, or just no network?
    const me = await api("GET", "me").catch(() => null);
    if (me && !me.signedIn) {
      voice.hide();
      location.reload();
      return;
    }
    retryTimer = setTimeout(connect, Math.min(15000, 500 * 2 ** retry++));
  });
}
addEventListener("online", () => { if (!socket && !$("app").hidden) connect(); });

function receive(m) {
  switch (m.t) {
    case "hello":
      setName(m.assistant);
      setOnline(true, m.core);
      if (m.core) {
        ask("list");
        if (chat.id) ask("open", { chat: chat.id }); // what came meanwhile
      }
      break;
    case "chat": chatEvent(m.event); break;
    case "ask": approval(m.ask); break;
    case "profiles": showProfiles(m.profiles); break;
    case "note": $("voice-note").textContent = m.note.text; $("voice-note").hidden = false; break;
    case "mic":
      if (m.on) stopSample(); // the microphone would hear it
      voice.setMic(m.on);
      break;
    case "card": voice.card(m.card); break;
    case "show":
      if (m.card) showVoice(true);
      voice.card(m.card);
      break;
    case "play": voice.play(m); break;
    case "stop": voice.stop(m); break;
    case "taken": voice.taken(); break;
  }
}

function chatEvent(e) {
  const here = e.chat && e.chat === chat.id;
  const entry = chats.find((c) => c.id === e.chat);
  switch (e.event) {
    case "list":
      chats = e.chats || [];
      break;
    case "opened":
      if (!here) return;
      Object.assign(chat, { title: e.title, messages: e.history || [], running: !!e.running, draft: e.draft || "", tool: "" });
      drawChat();
      break;
    case "started": {
      const now = { id: e.chat, title: e.title, updated: e.message.at, running: true };
      chats = [now, ...chats.filter((c) => c.id !== e.chat)];
      if (e.ref && e.ref === chat.ref) { // ours: the message stands there already
        chat.id = e.chat;
        chat.title = e.title;
        chat.ref = "";
        chat.messages[chat.messages.length - 1] = e.message;
        history.replaceState(null, "", "#" + e.chat);
        drawChat();
      } else if (here) { // written on another device
        Object.assign(chat, { running: true, draft: "", tool: "" });
        chat.messages.push(e.message);
        drawChat();
      }
      break;
    }
    case "delta":
      if (!here) return;
      chat.draft += e.text;
      chat.tool = "";
      drawDraft();
      return;
    case "tool":
      if (!here) return;
      chat.draft = "";
      chat.tool = e.text;
      drawDraft();
      return;
    case "done":
      if (entry) Object.assign(entry, { running: false, updated: e.message.at });
      if (here) {
        Object.assign(chat, { running: false, draft: "", tool: "" });
        chat.messages.push(e.message);
        drawChat();
        $("live").textContent = e.message.failed ? "Die Antwort ist fehlgeschlagen." : assistant + " hat geantwortet.";
      }
      break;
    case "renamed":
      if (entry) entry.title = e.title;
      if (here) chat.title = e.title;
      break;
    case "deleted":
      chats = chats.filter((c) => c.id !== e.chat);
      if (here) openChat("");
      break;
    case "error":
      failed(e, here);
      return;
  }
  drawList();
  setTitle();
  updateComposer();
}

// failed: a request was refused. A message that was not taken goes back into the box.
function failed(e, here) {
  if (e.ref && e.ref === chat.ref) {
    const m = chat.messages.pop();
    Object.assign(chat, { running: false, ref: "" });
    if (!$("text").value) $("text").value = m.text;
    if (!file) setFile(m.upload || null);
    drawChat();
    grow();
  } else if (here && !chat.messages.length) {
    openChat("");
  } else if (e.chat && !here) return;
  const note = h("p", "error", e.text);
  note.setAttribute("role", "alert");
  $("messages").append(note);
  follow(true);
  updateComposer();
}

// --- What waits for a click -------------------------------------------------------------------

// approval shows what the assistant wants to do, in the words of the call itself (core/internal/approval).
function approval(q) {
  const old = document.getElementById("approval-" + q.id);
  if (q.done) { old?.remove(); return; }
  if (old) return;
  const e = h("div", "approval"), title = h("h2", "", q.title), details = h("dl"), row = h("div", "row");
  e.id = "approval-" + q.id;
  title.id = e.id + "-title";
  e.setAttribute("role", "alertdialog");
  e.setAttribute("aria-labelledby", title.id);
  for (const l of q.lines || []) details.append(h("dt", "", l.label), h("dd", "", l.text));
  const reply = (yes) => () => { if (send({ t: "approve", id: q.id, yes })) e.remove(); };
  const buttons = [button("Ausführen", reply(true), "primary"), button("Ablehnen", reply(false))];
  // It appears by itself: a click meant for what was there before must not count.
  buttons[0].disabled = true;
  setTimeout(() => { buttons[0].disabled = false; }, 700);
  row.append(...buttons);
  e.append(title, details, row);
  $("approvals").append(e);
  $("live").textContent = assistant + " wartet auf deine Bestätigung: " + q.title;
}

// --- The conversations ------------------------------------------------------------------------

function day(date) {
  const start = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((start(new Date()) - start(new Date(date))) / 86400000);
  if (days <= 0) return "Heute";
  if (days === 1) return "Gestern";
  if (days < 7) return "Letzte 7 Tage";
  if (days < 31) return "Letzte 30 Tage";
  return new Date(date).toLocaleDateString("de-DE", { month: "long", year: "numeric" });
}

function drawList() {
  const out = document.createDocumentFragment();
  let last = "";
  for (const c of [...chats].sort((a, b) => new Date(b.updated) - new Date(a.updated))) {
    const d = day(c.updated);
    if (d !== last) out.append(h("h3", "", d));
    last = d;
    const b = button(c.title || "Ohne Titel", () => { location.hash = c.id; closeMenu(); }, c.running ? "running" : "");
    b.title = c.title;
    if (c.id === chat.id) b.setAttribute("aria-current", "page");
    out.append(b);
  }
  if (!chats.length) out.append(h("p", "none", "Noch keine Unterhaltungen."));
  $("chats").replaceChildren(out);
}

function setTitle() {
  $("title").textContent = chat.title || "Neue Unterhaltung";
  $("rename").hidden = $("delete").hidden = !chat.id;
  document.title = chat.title ? chat.title + " · " + assistant : assistant;
}

function openChat(id) {
  chat = blank();
  chat.id = id;
  const known = chats.find((c) => c.id === id);
  if (known) Object.assign(chat, { title: known.title, running: !!known.running });
  if (location.hash.slice(1) !== id) history.pushState(null, "", id ? "#" + id : location.pathname);
  drawChat();
  drawList();
  setTitle();
  updateComposer();
  if (id) ask("open", { chat: id });
  if (!TOUCH) $("text").focus();
}
addEventListener("popstate", () => { if (location.hash.slice(1) !== chat.id) openChat(location.hash.slice(1)); });

function closeMenu() {
  $("app").classList.remove("menu");
  $("shade").hidden = true;
}
$("menu").addEventListener("click", () => {
  $("app").classList.add("menu");
  $("shade").hidden = false;
  $("new-chat").focus();
});
$("shade").addEventListener("click", closeMenu);
addEventListener("keydown", (e) => { if (e.key === "Escape") closeMenu(); });
$("new-chat").addEventListener("click", () => { openChat(""); closeMenu(); });

// question: a dialog; the text, true, or null.
function question({ title, text, yes, value }) {
  const d = $("ask"), input = d.querySelector("input"), p = d.querySelector("p");
  $("ask-title").textContent = title;
  p.textContent = text || "";
  p.hidden = !text;
  input.hidden = value === undefined;
  input.value = value || "";
  d.querySelector(".primary").textContent = yes;
  d.returnValue = "";
  d.showModal();
  if (value !== undefined) input.select();
  return new Promise((done) => {
    d.addEventListener("close", () => done(d.returnValue !== "yes" ? null : value === undefined ? true : input.value.trim()), { once: true });
  });
}
$("rename").addEventListener("click", async () => {
  const id = chat.id, title = await question({ title: "Unterhaltung umbenennen", yes: "Umbenennen", value: chat.title });
  if (title) ask("rename", { chat: id, text: title });
});
$("delete").addEventListener("click", async () => {
  const id = chat.id;
  if (await question({ title: "Unterhaltung löschen?", yes: "Löschen",
    text: "Der Verlauf verschwindet auf allen Geräten. Was " + assistant + " sich daraus gemerkt hat, bleibt." })) ask("delete", { chat: id });
});

// --- The messages -----------------------------------------------------------------------------

const TOOLS = [
  [/^web_search|webpage|website/, "Sucht im Web"],
  [/event|find_free_time|birthday/, "Schaut in den Kalender"],
  [/mail|attachment/, "Liest die E-Mails"],
  [/list_files|document|sheet|send_file/, "Arbeitet mit den Dateien"],
  [/home|entities|presence|alexa|room_sensor|locate_person/, "Spricht mit dem Zuhause"],
  [/music/, "Kümmert sich um die Musik"],
  [/weather/, "Schaut nach dem Wetter"],
  [/place|travel|maps/, "Schaut auf die Karte"],
  [/recall|remember|topic|open_conversation|activities/, "Sieht im Gedächtnis nach"],
  [/think_harder|research/, "Denkt gründlich nach"],
  [/image/, "Erstellt ein Bild"],
  [/send_telegram|send_whatsapp/, "Verschickt eine Nachricht"],
  [/task|todo|timer/, "Kümmert sich um Aufgaben"],
];
const toolText = (name) => (TOOLS.find(([re]) => re.test(name)) || [0, "Arbeitet"])[1] + " …";

const scroll = $("scroll");
let sticky = true; // the newest stays in view, unless the user has scrolled up
scroll.addEventListener("scroll", () => { sticky = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 60; });
function follow(force) { if (force || sticky) scroll.scrollTop = scroll.scrollHeight; }

function userMessage(m) {
  const e = h("div", "user");
  if (m.thumb) {
    const img = h("img");
    img.src = m.thumb;
    img.alt = m.file || "Bild";
    e.append(img);
  } else if (m.file) e.append(h("div", "file", m.file));
  if (m.text) e.append(h("div", "", m.text));
  return e;
}

function answer(m, last) {
  const e = h("div", "assistant" + (m.failed ? " failed" : ""));
  const body = h("div", "md");
  e.append(body);
  if (m.failed) body.append(h("p", "", "Das hat nicht geklappt."), h("p", "note", m.text));
  else render(body, m.text);
  if (m.stopped) e.append(h("p", "note", "Gestoppt."));
  const tools = h("div", "tools");
  if (m.text && !m.failed) {
    const b = button("Kopieren", () => copy(m.text, b));
    tools.append(b);
  }
  const question = chat.messages[chat.messages.length - 2];
  // a file is not kept here: then it has to be attached again
  if (last && (m.failed || m.stopped) && question?.role === "user" && question.text && !question.file) {
    tools.append(button("Noch einmal", () => submit(question.text, null)));
  }
  e.append(tools);
  return e;
}

async function copy(text, b) {
  try {
    await navigator.clipboard.writeText(text);
    b.textContent = "Kopiert";
  } catch {
    b.textContent = "Nicht möglich";
  }
  setTimeout(() => { b.textContent = "Kopieren"; }, 1500);
}
$("messages").addEventListener("click", (e) => {
  if (e.target.dataset.copy) copy(e.target.parentElement.querySelector("code").textContent, e.target);
});

function emptyChat() {
  const hour = new Date().getHours();
  const e = h("div", "empty");
  e.append(h("h1", "", (hour < 5 ? "Gute Nacht" : hour < 11 ? "Guten Morgen" : hour < 18 ? "Guten Tag" : "Guten Abend") + ". Was steht an?"));
  const ideas = h("div");
  for (const t of ["Was steht heute im Kalender?", "Fass meine neuen E-Mails zusammen", "Ist zu Hause alles zu und aus?"]) {
    ideas.append(button(t, () => submit(t, null), ""));
  }
  e.append(ideas);
  return e;
}

let draft = null, drawing = 0;

function drawChat() {
  const out = document.createDocumentFragment();
  chat.messages.forEach((m, i) => out.append(m.role === "user" ? userMessage(m) : answer(m, i === chat.messages.length - 1)));
  if (!chat.messages.length && !chat.id) out.append(emptyChat());
  draft = null;
  if (chat.running) {
    draft = h("div", "assistant");
    draft.append(h("div", "md"), h("div", "state"));
    out.append(draft);
  }
  $("messages").replaceChildren(out);
  if (draft) drawDraft();
  follow(true);
}

// drawDraft: the answer as it is written, at most once a frame.
function drawDraft() {
  if (!draft || drawing) return;
  drawing = requestAnimationFrame(() => {
    drawing = 0;
    if (!draft) return;
    render(draft.firstChild, chat.draft);
    draft.lastChild.textContent = chat.tool ? toolText(chat.tool) : chat.draft ? "Schreibt …" : "Denkt nach …";
    follow();
  });
}

// --- Writing ----------------------------------------------------------------------------------

function grow() {
  const t = $("text");
  t.style.height = "auto";
  t.style.height = Math.min(240, t.scrollHeight) + "px";
}

function updateComposer() {
  $("send").hidden = chat.running;
  $("stop").hidden = !chat.running || !chat.id;
  $("send").disabled = !online || !$("text").value.trim() && !file;
}

function submit(text, upload) {
  text = text.trim();
  if (chat.running || !online || !text && !upload) return false;
  const ref = crypto.randomUUID();
  if (!ask("send", { chat: chat.id, text, ref, file: upload || undefined })) return false;
  chat.ref = ref;
  chat.running = true;
  chat.messages.push({ role: "user", text, at: new Date().toISOString(), file: upload?.name, thumb: upload?.thumb, upload });
  drawChat();
  updateComposer();
  return true;
}

$("composer").addEventListener("submit", (e) => {
  e.preventDefault();
  if (!submit($("text").value, file)) return;
  $("text").value = "";
  setFile(null);
  grow();
  updateComposer();
});
$("text").addEventListener("input", () => { grow(); updateComposer(); });
$("text").addEventListener("keydown", (e) => {
  // on a phone Enter is a new line; isComposing: it ends an input method's word
  if (e.key !== "Enter" || e.shiftKey || e.isComposing || TOUCH) return;
  e.preventDefault();
  if (!$("send").disabled) $("composer").requestSubmit();
});
$("stop").addEventListener("click", () => ask("stop", { chat: chat.id }));

// --- Files ------------------------------------------------------------------------------------

function setFile(f) {
  file = f;
  const box = $("attached");
  box.hidden = !f;
  box.replaceChildren();
  if (f) {
    if (f.thumb) {
      const img = h("img");
      img.src = f.thumb;
      img.alt = "";
      box.append(img);
    }
    box.append(h("span", "", f.name), button("Entfernen", () => { setFile(null); updateComposer(); }));
  }
}

const base64 = (blob) => new Promise((done, fail) => {
  const r = new FileReader();
  r.onload = () => done(String(r.result).split(",")[1] || "");
  r.onerror = () => fail(r.error);
  r.readAsDataURL(blob);
});

async function scaled(bitmap, side, quality) {
  const f = Math.min(1, side / Math.max(bitmap.width, bitmap.height));
  const c = h("canvas");
  c.width = Math.max(1, Math.round(bitmap.width * f));
  c.height = Math.max(1, Math.round(bitmap.height * f));
  const g = c.getContext("2d");
  g.fillStyle = "#fff"; // JPEG knows no transparency
  g.fillRect(0, 0, c.width, c.height);
  g.drawImage(bitmap, 0, 0, c.width, c.height);
  return new Promise((done) => { c.toBlob(done, "image/jpeg", quality); });
}

async function attach(f) {
  if (!f) return;
  try {
    if (f.type.startsWith("image/")) {
      // smaller, and without the place it was taken at
      const bitmap = await createImageBitmap(f).catch(() => { throw new Error("Dieses Bildformat kann der Browser nicht öffnen."); });
      const picture = await scaled(bitmap, 2048, 0.88), thumb = await scaled(bitmap, 320, 0.7);
      setFile({ name: (f.name || "Bild").replace(/\.\w+$/, "") + ".jpg", mime: "image/jpeg", data: await base64(picture),
        thumb: "data:image/jpeg;base64," + await base64(thumb) });
    } else {
      if (f.size > MAX_FILE) throw new Error("Die Datei ist zu groß (höchstens " + (MAX_FILE >> 20) + " MB).");
      setFile({ name: f.name, mime: f.type.split(";")[0], data: await base64(f) });
    }
  } catch (e) {
    failed({ text: e.message }, false);
  }
  updateComposer();
  if (!TOUCH) $("text").focus();
}

$("attach").addEventListener("click", () => $("file").click());
$("file").addEventListener("change", () => { attach($("file").files[0]); $("file").value = ""; });
$("text").addEventListener("paste", (e) => {
  const f = e.clipboardData.files[0];
  if (f) { e.preventDefault(); attach(f); }
});
for (const [type, on] of [["dragover", true], ["dragleave", false], ["drop", false]]) {
  $("talk").addEventListener(type, (e) => {
    if (!e.dataTransfer.types.includes("Files")) return;
    e.preventDefault();
    $("talk").classList.toggle("drop", on);
    if (type === "drop") attach(e.dataTransfer.files[0]);
  });
}

// --- Speaking ---------------------------------------------------------------------------------

const voice = new Voice({
  hud: $("hud"),
  send: (line) => send({ t: "voice", line }),
  sendMic: (pcm) => { if (socket?.readyState === WebSocket.OPEN && socket.bufferedAmount < 64000) socket.send(pcm); },
  name: () => assistant,
  note: (text, address) => {
    const p = $("voice-note"), href = address && linkTarget(address);
    p.hidden = !text;
    p.textContent = text;
    if (href) {
      const a = h("a", "", new URL(href).hostname);
      a.href = href;
      a.target = "_blank";
      a.rel = "noopener noreferrer";
      p.append(a);
    }
  },
});

function showVoice(on) {
  if (on === voice.open) return;
  $("voice").hidden = !on;
  $("voice-note").hidden = true;
  $("app").classList.toggle("voice", on);
  $("voice-toggle").setAttribute("aria-pressed", String(on));
  if (on) voice.show();
  else {
    voice.hide();
    stopSample();
  }
}
// The speech model and its voice: the next conversation takes the choice. A change of the model keeps
// the voice. The samples are what Duplex says with each voice.
let profiles = [], sample = null;
// What the pace is for each model: GPT Live waits shorter or longer in a pause, Duplex chimes in.
const PACES = {
  "GPT Live": { low: "Lässt ausreden", medium: "Antwortet normal", high: "Antwortet schnell" },
  "Gemini Duplex": { low: "Hört eher zu", medium: "Redet normal mit", high: "Redet viel mit" },
};
const profileNow = () => profiles.find((p) => p.id === $("voice-name").value);
function showProfiles({ list, chosen, pace }) {
  profiles = list;
  const now = list.find((p) => p.id === chosen) || list[0];
  if (!now) return;
  $("engine").replaceChildren(...[...new Set(list.map((p) => p.engine))].map((e) => new Option(e, e, false, e === now.engine)));
  const own = list.filter((p) => p.engine === now.engine);
  $("voice-name").replaceChildren(...own.map((p) => new Option(p.name, p.id, false, p.id === now.id)));
  $("voice-name").hidden = own.length < 2;
  $("sample").hidden = !now.voice;
  const paces = PACES[now.engine];
  $("pace").hidden = !paces || !pace;
  if (paces) $("pace").replaceChildren(...Object.entries(paces).map(([id, name]) => new Option(name, id, false, id === pace)));
  $("profile").hidden = list.length < 2;
}
function choose(p) {
  const playing = !!sample;
  stopSample();
  showProfiles({ list: profiles, chosen: p.id }); // the pace comes with the answer
  send({ t: "profile", id: p.id });
  if (playing) playSample(); // listening through the voices
}
function stopSample() {
  sample?.pause();
  sample = null;
  $("sample").textContent = "Probe hören";
  $("sample").setAttribute("aria-pressed", "false");
}
function playSample() {
  const p = profileNow();
  if (!p?.voice) return;
  const audio = sample = new Audio(`/voices/${encodeURIComponent(p.voice)}.mp3`);
  $("sample").textContent = "Anhalten";
  $("sample").setAttribute("aria-pressed", "true");
  audio.addEventListener("ended", () => { if (sample === audio) stopSample(); });
  audio.play().catch(() => {
    if (sample !== audio) return; // stopped before it began
    stopSample();
    $("voice-note").textContent = "Für diese Stimme gibt es keine Hörprobe.";
    $("voice-note").hidden = false;
  });
}
$("engine").addEventListener("change", (e) => {
  const own = profiles.filter((p) => p.engine === e.target.value), voice = profileNow()?.voice;
  choose(own.find((p) => p.voice === voice) || own[0]);
});
$("pace").addEventListener("change", (e) => send({ t: "pace", pace: e.target.value }));
$("voice-name").addEventListener("change", () => choose(profileNow()));
$("sample").addEventListener("click", () => sample ? stopSample() : playSample());
$("voice-toggle").addEventListener("click", () => showVoice(!voice.open));
$("voice-close").addEventListener("click", () => { showVoice(false); $("voice-toggle").focus(); });

// --- Devices, signing out ---------------------------------------------------------------------

async function drawDevices() {
  const list = $("devices").querySelector("ul");
  const date = (d) => new Date(d).toLocaleDateString("de-DE", { day: "numeric", month: "long", year: "numeric" });
  try {
    list.replaceChildren(...(await api("GET", "devices")).map((d) => {
      const li = h("li"), text = h("div", "", d.name + (d.current ? " (dieses Gerät)" : ""));
      text.append(h("small", "", "Angelegt am " + date(d.created) + ", zuletzt angemeldet am " + date(d.used)));
      const remove = button("Entfernen", async () => {
        if (remove.dataset.sure) {
          await api("DELETE", "devices/" + d.id).catch((e) => list.append(h("li", "error", e.message)));
          if (d.current) location.reload();
          else drawDevices();
        } else {
          remove.dataset.sure = "1";
          remove.textContent = "Wirklich entfernen";
          remove.classList.add("error");
        }
      });
      li.append(text, remove);
      return li;
    }));
  } catch (e) {
    list.replaceChildren(h("li", "error", e.message));
  }
}
$("show-devices").addEventListener("click", () => { closeMenu(); drawDevices(); $("devices").showModal(); });
$("logout").addEventListener("click", async () => {
  voice.hide();
  await api("POST", "logout").catch(() => {});
  location.href = "/";
});

// --- Start ------------------------------------------------------------------------------------

async function start() {
  let me;
  try {
    me = await api("GET", "me");
  } catch (e) {
    showGate(e.message);
    return;
  }
  setName(me.assistant);
  if (!me.signedIn) {
    showGate();
    return;
  }
  $("gate").hidden = true;
  $("app").hidden = false;
  setOnline(true, true);
  openChat(location.hash.slice(1));
  connect();
}
start();
