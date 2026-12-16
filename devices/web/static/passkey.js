// Signing in with a passkey (core/internal/webgate/auth.go).

const bytes = (text) => Uint8Array.from(atob(text.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));
const text = (buffer) => btoa(String.fromCharCode(...new Uint8Array(buffer)))
  .replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");

export async function api(method, path, body) {
  let r;
  try {
    r = await fetch("/api/" + path, { method, headers: body ? { "Content-Type": "application/json" } : {},
      body: body && JSON.stringify(body) });
  } catch {
    throw new Error("Keine Verbindung zum Server.");
  }
  const out = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(out.error || "Das hat nicht geklappt (" + r.status + ").");
  return out;
}

function explained(e) {
  if (e.name === "NotAllowedError") return new Error("Abgebrochen, oder auf diesem Gerät ist kein passender Passkey.");
  if (e.name === "InvalidStateError") return new Error("Dieses Gerät hat schon einen Passkey. Melde dich damit an.");
  return e;
}

function result(c, response) {
  return { id: c.id, rawId: text(c.rawId), type: c.type, response, clientExtensionResults: c.getClientExtensionResults(),
    authenticatorAttachment: c.authenticatorAttachment || undefined };
}

export async function login() {
  const { publicKey } = await api("POST", "login/begin");
  publicKey.challenge = bytes(publicKey.challenge);
  (publicKey.allowCredentials || []).forEach((c) => { c.id = bytes(c.id); });
  const c = await navigator.credentials.get({ publicKey }).catch((e) => { throw explained(e); });
  const r = c.response;
  await api("POST", "login/finish", result(c, { clientDataJSON: text(r.clientDataJSON),
    authenticatorData: text(r.authenticatorData), signature: text(r.signature),
    userHandle: r.userHandle ? text(r.userHandle) : undefined }));
}

export const requestCode = () => api("POST", "enrol/code");

export async function enrol(code) {
  const { publicKey } = await api("POST", "enrol/begin", { code });
  publicKey.challenge = bytes(publicKey.challenge);
  publicKey.user.id = bytes(publicKey.user.id);
  (publicKey.excludeCredentials || []).forEach((c) => { c.id = bytes(c.id); });
  const c = await navigator.credentials.create({ publicKey }).catch((e) => { throw explained(e); });
  const r = c.response;
  await api("POST", "enrol/finish", result(c, { clientDataJSON: text(r.clientDataJSON),
    attestationObject: text(r.attestationObject), transports: r.getTransports ? r.getTransports() : [] }));
}
