// Talking in the browser: microphone, loudspeaker and the HUD with its button in a frame (the
// Android apps' page, devices/android/shared/src/main/assets). The button follows the phone's
// rules (AudioBridge.java): a tap starts a conversation hands free and ends it, held it is push to
// talk. The browser takes the assistant's voice off the microphone (echoCancellation).

const TAP_MS = 350;
const MIC_REST_MS = 1500; // the microphone closes so long after it was last wanted
const CONSOLE = { kind: "status", console: true, state: "idle" };

export class Voice {
  // send(line): a line of the button; sendMic(buffer): the microphone's samples; note(text, link):
  // something to tell the user.
  constructor({ hud, send, sendMic, note, name }) {
    Object.assign(this, { hudBox: hud, send, sendMic, note, name });
    this.frame = null;
    this.ready = false;      // the HUD has loaded
    this.waiting = [];       // cards until then
    this.down = false;
    this.holdTalk = false;   // started by holding: the microphone follows the button
    this.coreMic = false;    // a conversation is open
    this.awaitUntil = 0;     // tapped: open until the assistant says so itself
    this.heardAt = 0;        // when its voice was last audible
    this.mic = null;
  }

  get open() { return !!this.frame; }

  wanted() { return this.down || this.coreMic && !this.holdTalk || Date.now() < this.awaitUntil; }

  // --- The HUD ---

  show() {
    if (this.frame) return;
    const f = document.createElement("iframe");
    f.title = "Sprechen";
    f.src = "/hud/card.html?mode=fullscreen&talk=1";
    f.addEventListener("load", () => {
      const w = f.contentWindow;
      w.Card = { press: () => this.press(), release: () => this.release(), listening: () => !!this.mic?.sending,
        resize() {}, width: () => 0, web: (url) => this.note("Die Seite öffnet sich in einem eigenen Tab: ", url) };
      const brand = w.document.querySelector(".brand span");
      if (brand && this.name()) brand.textContent = this.name();
      const clock = w.document.querySelector(".clock"); // the close button is there
      if (clock) clock.style.visibility = "hidden";
      this.ready = true;
      w.render(CONSOLE);
      this.waiting.splice(0).forEach((c) => w.render(c));
    });
    this.hudBox.replaceChildren(f);
    this.frame = f;
  }

  // hide ends the conversation and stops the hologram.
  hide() {
    this.end();
    this.hudBox.replaceChildren();
    this.frame = null;
    this.ready = false;
    this.waiting = [];
  }

  card(card) {
    if (!this.frame) return;
    if (this.ready) this.frame.contentWindow.render(card || CONSOLE);
    else this.waiting.push(card || CONSOLE);
  }

  // --- The button ---

  async press() {
    this.note("");
    this.pressedAt = Date.now();
    this.pressedFree = this.coreMic && !this.holdTalk;
    this.pressedStart = !this.coreMic;
    if (this.pressedFree) return; // the microphone is open anyway; the release decides
    if (this.pressedStart) this.card(CONSOLE); // a new question: the last card gives way
    this.down = true;
    this.holdTalk = true;
    this.send("hold 1");
    try {
      await this.output();
      await this.openMic();
    } catch (e) {
      this.end();
      this.note(e.name === "NotAllowedError" ? "Der Browser gibt das Mikrofon nicht frei. Erlaube es in den Einstellungen dieser Seite."
        : e.name === "NotFoundError" ? "Kein Mikrofon gefunden." : "Das Mikrofon lässt sich nicht öffnen: " + e.message);
    }
  }

  release() {
    const tap = Date.now() - this.pressedAt < TAP_MS;
    if (this.pressedFree) {
      if (!tap) return;
      if (Date.now() - this.heardAt < 300) {
        this.silence();
        this.send("barge"); // it stops speaking and listens
      } else this.send("tap"); // ends the conversation
      return;
    }
    if (!this.down) return; // ended meanwhile (no microphone)
    this.down = false;
    this.send("hold 0");
    if (!tap) return;
    if (this.pressedStart) {
      this.send("free");
      this.holdTalk = false;
      this.awaitUntil = Date.now() + 5000;
    } else this.send("tap");
  }

  end() {
    if (this.coreMic || this.down || Date.now() < this.awaitUntil) this.send("end");
    this.down = false;
    this.awaitUntil = 0;
    this.silence();
    this.closeMic();
  }

  // --- From the gateway ---

  setMic(on) {
    this.coreMic = on;
    this.awaitUntil = 0;
    if (!on) this.holdTalk = false; // the next conversation decides anew
    // it goes on here, taken over from another page
    if (on && !this.mic && !this.holdTalk && this.frame) this.openMic().catch(() => {});
  }

  // taken: another page has the conversation now.
  taken() {
    this.coreMic = this.down = false;
    this.awaitUntil = 0;
    this.silence();
    this.closeMic();
    this.card({ kind: "status", state: "idle", user: "", jarvis: "" });
    this.note("Das Gespräch läuft jetzt auf einem anderen Gerät.");
  }

  gone() { // the connection broke: the gateway has ended the conversation
    this.coreMic = this.down = false;
    this.awaitUntil = 0;
    this.silence();
    this.closeMic();
  }

  play({ id, rate, channels }) { this.player?.port.postMessage({ start: id, rate, channels }); }
  stop({ id }) { this.player?.port.postMessage({ stop: id }); }
  silence() { this.player?.port.postMessage({ clear: true }); }

  // sound: a binary message, the stream's id and its samples.
  sound(buffer) {
    if (!this.player) return;
    const pcm = buffer.slice(1);
    this.player.port.postMessage({ id: new Uint8Array(buffer, 0, 1)[0], pcm }, [pcm]);
  }

  // --- Sound ---

  // output: the audio context, made in a press (browsers allow sound only then).
  async output() {
    if (!this.audio) {
      this.audio = new AudioContext({ latencyHint: "interactive" });
      this.loading = this.audio.audioWorklet.addModule("/worklet.js").then(() => {
        this.player = new AudioWorkletNode(this.audio, "playback", { numberOfInputs: 0, outputChannelCount: [2] });
        this.player.port.onmessage = ({ data: level }) => {
          if (level > 0) this.heardAt = Date.now();
          if (this.ready) this.frame.contentWindow.setLevel?.(level);
        };
        this.player.connect(this.audio.destination);
      });
    }
    if (this.audio.state !== "running") await this.audio.resume();
    await this.loading;
  }

  async openMic() {
    if (this.mic) return;
    if (!navigator.mediaDevices) throw new Error("nur über https");
    const mic = this.mic = { sending: false };
    try {
      mic.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true,
        noiseSuppression: true, autoGainControl: true } });
    } catch (e) {
      if (this.mic === mic) this.mic = null;
      throw e;
    }
    if (this.mic !== mic) { // closed while the browser asked
      mic.stream.getTracks().forEach((t) => t.stop());
      return;
    }
    await this.output();
    mic.source = this.audio.createMediaStreamSource(mic.stream);
    mic.node = new AudioWorkletNode(this.audio, "capture", { numberOfOutputs: 0, channelCount: 1, channelCountMode: "explicit" });
    mic.wantedAt = Date.now();
    mic.node.port.onmessage = ({ data }) => {
      mic.sending = this.wanted();
      if (mic.sending) {
        mic.wantedAt = Date.now();
        this.sendMic(data);
      } else if (Date.now() - mic.wantedAt > MIC_REST_MS && !this.coreMic) this.closeMic();
    };
    mic.source.connect(mic.node);
  }

  closeMic() {
    const mic = this.mic;
    this.mic = null;
    if (!mic) return;
    mic.sending = false;
    mic.stream?.getTracks().forEach((t) => t.stop());
    mic.source?.disconnect();
    if (mic.node) mic.node.port.onmessage = null;
  }
}
