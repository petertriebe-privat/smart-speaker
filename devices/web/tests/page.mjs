import { chromium } from "playwright-core";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { spawn, spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import assert from "node:assert";

// The page against the real gateway and a stand-in for the assistant (core/cmd/webdemo), in Chromium
// with a virtual passkey device and a played microphone. See README.md, "Tests".
const core = fileURLToPath(new URL("../../../core", import.meta.url));
const dir = mkdtempSync(tmpdir() + "/assistant-page-");
process.chdir(dir); // screenshots and state go there
const URL_ = "http://localhost:18149/", code = "code.txt", link = "127.0.0.1:18147";
const exe = process.platform === "win32" ? ".exe" : "";
const built = spawnSync("go", ["build", "-o", dir + "/", "./cmd/webgate", "./cmd/webdemo"], { cwd: core, stdio: "inherit" });
if (built.status) process.exit(1);
const run = (name, ...args) => spawn(dir + "/" + name + exe, args, { stdio: "ignore" });
const gate = run("webgate", "-listen", "127.0.0.1:18149", "-core", link, "-origin", URL_.slice(0, -1), "-state", dir,
  "-web", core + "/../devices/web/static", "-hud", core + "/../devices/android/shared/src/main/assets");
for (let i = 0; i < 50 && !await fetch(URL_).catch(() => 0); i++) await new Promise((r) => setTimeout(r, 100));
const demo = run("webdemo", link, dir);
await new Promise((r) => setTimeout(r, 500));
process.on("exit", () => { demo.kill(); gate.kill(); });

const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || "chromium", headless: true, args: ["--use-fake-device-for-media-stream",
  "--use-fake-ui-for-media-stream", "--autoplay-policy=user-gesture-required"] });
const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, locale: "de-DE" });
const page = await ctx.newPage();
const problems = [], outside = [];
const watch = (p) => {
  p.on("console", (m) => { if (["error", "warning"].includes(m.type())) problems.push(m.text()); });
  p.on("pageerror", (e) => problems.push("pageerror " + e.message));
  p.on("request", (r) => { if (!/^(http|ws):\/\/localhost:18149|^(data|blob):/.test(r.url())) outside.push(r.url()); });
};
watch(page);
const cdp = await ctx.newCDPSession(page);
await cdp.send("WebAuthn.enable");
await cdp.send("WebAuthn.addVirtualAuthenticator", { options: { protocol: "ctap2", transport: "internal", hasResidentKey: true,
  hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } });
const shot = (n) => page.screenshot({ path: n + ".png" });
let failed = 0;
async function test(name, f) {
  try { await f(); console.log("ok   " + name); } catch (e) { failed++; console.log("FAIL " + name + "\n" + e.message.slice(0, 900)); await shot("fail-" + failed); }
}
const t = (sel, o) => page.locator(sel, o);
const until = (f, arg) => page.waitForFunction(f, arg, { timeout: 8000 });
const idle = () => until(() => !document.querySelector(".assistant .state") && document.querySelector("#stop").hidden);

await page.goto(URL_);
await test("gate", async () => { await t("#gate-login button.primary").waitFor(); await page.waitForTimeout(300); await shot("1-gate"); });
await test("enrol", async () => {
  rmSync(code, { force: true });
  await t("#gate-new").click();
  await t("#code").waitFor();
  await shot("2-code");
  await t("#code").fill("12345678"); await t("#gate-code .primary").click();
  await until(() => document.querySelector("#gate-error").textContent);
  await t("#code").fill(readFileSync(code, "utf8")); await t("#gate-code .primary").click();
  await t("#app").waitFor();
  await t(".empty h1").waitFor(); await page.waitForTimeout(400);
  await shot("3-empty");
});
await test("sign out and in with the passkey", async () => {
  await t("#logout").click(); await t("#gate-login .primary").waitFor();
  await t("#gate-login .primary").click(); await t(".empty h1").waitFor();
});
await test("answer with markdown, nothing injected", async () => {
  await t("#text").fill("Zeig mir alles"); await page.keyboard.press("Enter");
  await t(".state").waitFor(); await idle();
  await shot("4-markdown");
  const r = await page.evaluate(() => ({ hacked: window.hacked, imgs: document.querySelectorAll(".md img").length,
    scripts: document.querySelectorAll(".md script").length, links: [...document.querySelectorAll(".md a")].map((a) => a.href + " " + a.rel),
    has: ["h1,h2,h3", "strong", "em", "table", "pre code", "blockquote", "li li", "ol"].filter((s) => !document.querySelector(".md " + s)),
    code: document.querySelector(".md pre code").textContent }));
  assert.equal(r.hacked, undefined); assert.equal(r.imgs, 0); assert.equal(r.scripts, 0);
  assert.deepEqual(r.has, []); assert.ok(r.links.every((l) => l.startsWith("https://"))); assert.ok(r.code.includes("<b>hallo</b>"));
});
await test("tool shown, then the answer", async () => {
  await t("#new-chat").click(); await t(".empty button").first().click();
  await until(() => /Kalender/.test(document.querySelector(".state")?.textContent || ""));
  await shot("5-tool"); await idle();
  assert.match(await t(".assistant .md").innerText(), /^Heute steht nichts an\.$/);
});
await test("a door waits for the click", async () => {
  const card = t(".approval"), yes = card.locator(".primary");
  const order = async () => { await t("#text").fill("Öffne die Haustür"); await page.keyboard.press("Enter"); await card.waitFor(); };
  await t("#new-chat").click(); await order();
  assert.ok(await yes.isDisabled(), "a click meant for something else would count");
  assert.match(await card.innerText(), /AUFSCHLIESSEN[^]*Haustür <b>/);
  await page.reload(); await card.waitFor(); await shot("5-approval"); // it comes again
  assert.doesNotMatch(await t("#messages").innerText(), /ist offen|dann nicht/);
  await card.locator("button", { hasText: "Ablehnen" }).click(); await idle();
  assert.match(await t(".assistant .md").last().innerText(), /dann nicht/);
  await order(); await yes.click(); await idle();
  assert.match(await t(".assistant .md").last().innerText(), /ist offen/);
  await order(); await t("#stop").click(); await card.waitFor({ state: "detached" }); await idle();
  await t("#new-chat").click(); await t(".empty button").first().click(); await idle();
});
await test("stop, reload keeps it", async () => {
  await t("#text").fill("Eine lange Antwort"); await page.keyboard.press("Enter");
  await until(() => (document.querySelector(".assistant:last-child .md")?.textContent || "").length > 400);
  await page.reload(); // while it writes
  await until(() => (document.querySelector(".assistant:last-child .md")?.textContent || "").length > 600);
  await t("#stop").click(); await t(".note", { hasText: "Gestoppt" }).waitFor();
  await page.reload(); await t(".note", { hasText: "Gestoppt" }).waitFor();
  assert.equal(await t(".user").count(), 2);
});
await test("failure and again", async () => {
  await t("#text").fill("Fehler bitte"); await page.keyboard.press("Enter");
  await t(".failed").waitFor(); await shot("6-failed");
  await t(".tools button", { hasText: "Noch einmal" }).click();
  await until(() => document.querySelectorAll(".failed").length === 2);
});
await test("picture and file", async () => {
  await t("#new-chat").click();
  writeFileSync("pic.png", await page.screenshot());
  await t("#file").setInputFiles("pic.png"); await t("#attached img").waitFor();
  await t("#text").fill("Was ist das?"); await t("#send").click(); await t(".user img").waitFor(); await idle();
  assert.match(await t(".assistant .md").innerText(), /pic\.jpg, \d+ Bytes/);
  writeFileSync("big.csv", Buffer.alloc(7 << 20, "a;b\n"));
  await t("#file").setInputFiles("big.csv"); await t("#attached span").waitFor(); await t("#send").click();
  await until(() => /7340032 Bytes/.test(document.querySelector("#messages").textContent)); await idle();
  writeFileSync("huge.csv", Buffer.alloc(9 << 20, "a"));
  await t("#file").setInputFiles("huge.csv"); await t("#messages p.error", { hasText: "zu groß" }).waitFor();
  await page.setInputFiles("#file", []);
  await shot("7-files");
});
await test("rename, second page follows, delete", async () => {
  const other = await ctx.newPage(); watch(other);
  await other.goto(URL_); await other.locator("#chats button").first().waitFor();
  await t("#rename").click(); await t("#ask input").fill("Bilder & <b>mehr</b>"); await page.keyboard.press("Enter");
  await other.locator("#chats button", { hasText: "Bilder & <b>mehr</b>" }).waitFor();
  const n = await t("#chats button").count();
  await t("#delete").click(); await shot("8-delete"); await t("#ask .primary").click();
  await until((n) => document.querySelectorAll("#chats button").length === n - 1, n);
  await other.locator("#chats button", { hasText: "Bilder" }).waitFor({ state: "detached" });
  await other.close();
});
await test("voice profile: chosen, kept by the assistant", async () => {
  await t("#voice-toggle").click();
  const engine = t("#engine"), select = t("#voice-name"); await engine.waitFor();
  assert.deepEqual(await engine.locator("option").allTextContents(), ["GPT Live", "Gemini Duplex", "Gemini Live"]);
  assert(await select.isHidden() && await t("#sample").isVisible());
  await t("#pace").selectOption("high");
  await engine.selectOption("Gemini Duplex"); await select.waitFor();
  assert.deepEqual(await select.locator("option").allTextContents(), ["<b>Butler</b>", "Concierge"]);
  await select.selectOption("duplex-2");
  await engine.selectOption("Gemini Live");
  assert.equal(await select.inputValue(), "live1-2"); // the same voice
  await until(() => document.querySelector("#pace").hidden);
  const asked = page.waitForResponse((r) => r.url().endsWith("/voices/de-de-concierge-5.mp3"));
  await t("#sample").click(); assert((await asked).ok());
  await page.waitForTimeout(500); assert.equal(await t("#sample").textContent(), "Anhalten");
  const next = page.waitForResponse((r) => r.url().endsWith("/voices/de-de-concierge-7.mp3"));
  await engine.selectOption("Gemini Duplex"); await select.selectOption("duplex"); await next; // goes on with the next voice
  await t("#sample").click(); assert.equal(await t("#sample").textContent(), "Probe hören");
  await page.waitForTimeout(300);
  await page.reload(); await t(".empty h1, #messages").first().waitFor();
  await t("#voice-toggle").click(); await select.waitFor();
  assert.equal(await select.inputValue(), "duplex");
  assert.equal(await t("#pace").inputValue(), "high");
  await page.waitForTimeout(800); await shot("9-profile"); await t("#voice-close").click();
});
await test("voice: tap, microphone, card, sound, end", async () => {
  await t("#voice-toggle").click();
  const f = page.frameLocator("#hud iframe");
  await page.waitForTimeout(1500); await shot("9-voice");
  const frame = page.frames().find((x) => x.url().includes("/hud/"));
  assert.ok(frame, "no hud frame");
  await frame.evaluate(() => { window.levels = []; const s = window.setLevel; window.setLevel = (v) => { levels.push(v); s?.(v); }; });
  const btn = f.locator(".talk-button").first();
  const box = await btn.boundingBox(); assert.ok(box, "no talk button");
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  await page.waitForTimeout(2600); await shot("10-card");
  await page.waitForTimeout(1600);
  const levels = await frame.evaluate(() => levels);
  assert.ok(levels.filter((v) => v > 0.2).length >= 15, "sound levels " + JSON.stringify(levels));
  await t("#voice-close").click();
});
await test("phone", async () => {
  await page.setViewportSize({ width: 390, height: 780 });
  await t("#chats button").first().evaluate((b) => b.click()); await page.waitForTimeout(400); await shot("11-phone");
  const wide = await page.evaluate(() => document.documentElement.scrollWidth > innerWidth); assert.ok(!wide, "scrolls sideways");
  await t("#menu").click(); await page.waitForTimeout(400); await shot("12-menu"); await page.keyboard.press("Escape");
  await t("#voice-toggle").click(); await page.waitForTimeout(1200); await shot("13-phone-voice"); await t("#voice-close").click();
});
await test("devices; removing this one signs out", async () => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await t("#show-devices").click(); await t("#devices li").first().waitFor(); await shot("14-devices");
  await t("#devices li button").click(); await t("#devices li button").click();
  await t("#gate-login .primary").waitFor();
});
await test("nothing from outside, no errors", async () => {
  assert.deepEqual(outside, []);
  assert.deepEqual(problems.filter((p) => !p.includes("403")), []); // the wrong code
});
console.log("screenshots: " + dir);
await browser.close();
process.exit(failed ? 1 : 0);
