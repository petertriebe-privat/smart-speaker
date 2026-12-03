package dev.jarvis.phone.watch;

import android.annotation.SuppressLint;
import android.content.Context;
import android.content.Intent;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Log;

import com.google.android.gms.tasks.Tasks;
import com.google.android.gms.wearable.Node;
import com.google.android.gms.wearable.Wearable;

import dev.jarvis.phone.PhoneCore;
import dev.jarvis.phone.PhoneService;
import dev.jarvis.shared.AudioBridge;
import dev.jarvis.shared.Hud;

import org.json.JSONException;
import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.TimeUnit;

// The watch as the phone's remote (devices/android/wear). The watch says "start" and "end"; the
// phone runs the conversation as its own button or Android Auto's "Sprechen" do (AudioBridge.talk,
// end); the conversation is heard where the phone's own would be, which the watch shows:
//   car      Android Auto is connected: the car's microphone and speakers
//   headset  earbuds or a headset on the phone
//   phone    otherwise the phone itself
// The watch carries no audio: streamed over the Data Layer (Opus both ways, a jitter buffer) a
// conversation on the watch started seconds late, stuttered and lost the user's words
// (30.11.-01.12.2026), and the watch is meant as the remote. The protocol (the watch's
// Phone.java has the same paths):
//   /jarvis/start, /jarvis/end  watch -> phone, messages without payload
//   /jarvis/state               phone -> watch, {"state": starting|listening|thinking|speaking|
//                               idle|error, "route", "name", "user", "jarvis", "error"}
public final class WatchLink {
    static final String START = "/jarvis/start", END = "/jarvis/end", STATE = "/jarvis/state";
    private static final long CORE_WAIT_MS = 6000, START_TIMEOUT_MS = 10000, TEXT_EVERY_MS = 800;

    @SuppressLint("StaticFieldLeak") // it holds the application's context, which lives as long
    private static WatchLink link;

    public static synchronized WatchLink get(Context ctx) {
        if (link == null) link = new WatchLink(ctx.getApplicationContext());
        return link;
    }

    private final Context ctx;
    private final AudioBridge audio;
    private final Handler main = new Handler(Looper.getMainLooper());

    // node: the watch of this conversation; active: a conversation the watch started runs;
    // began: the core said it is up; endWanted: "end" came before the conversation was up
    private volatile String node, route = "", name = "";
    private volatile boolean active, began, endWanted;
    private volatile int session;

    private WatchLink(Context ctx) {
        this.ctx = ctx;
        audio = PhoneCore.audio(ctx);
        audio.onConversationEnd = () -> main.post(() -> finished("idle", ""));
    }

    void message(String path, String from) {
        if (START.equals(path)) start(from);
        else if (END.equals(path)) main.post(this::end);
    }

    // start: on the listener's thread, which may wait for the Data Layer and the core.
    private synchronized void start(String from) {
        if (!PhoneService.running()) {
            try {
                ctx.startForegroundService(new Intent(ctx, PhoneService.class));
            } catch (Exception e) {
                // Android lets a service in the background start no foreground service
                Log.w(Hud.TAG, "watch: the service cannot start from the background: " + e);
                send(from, state("error", "", "", "app"));
                return;
            }
        }
        for (long until = SystemClock.uptimeMillis() + CORE_WAIT_MS; !audio.connected() && SystemClock.uptimeMillis() < until; ) {
            SystemClock.sleep(100);
        }
        if (!audio.connected()) {
            Log.w(Hud.TAG, "watch: the core is not connected");
            send(from, state("error", "", "", "core"));
            return;
        }
        node = from;
        int s = ++session;
        active = true;
        began = false;
        endWanted = false;
        route = audio.inCar() ? "car" : audio.headsetBesides(watchNames()) ? "headset" : "phone";
        Log.i(Hud.TAG, "watch: a conversation, heard " + (route.equals("car") ? "in the car"
                : route.equals("headset") ? "on the headset" : "on the phone"));
        send(from, state("starting", "", "", ""));
        if (audio.inConversation()) began = true; // one runs already (the phone's button): it moves
        else audio.talk();
        main.postDelayed(() -> {
            if (session == s && active && !began && !audio.inConversation()) finished("error", "core");
        }, START_TIMEOUT_MS);
    }

    // end: the watch ends the conversation (a tap on it again).
    private void end() {
        if (!active) {
            send(node, state("idle", "", "", ""));
            return;
        }
        if (audio.inConversation()) {
            audio.end();
        } else if (began) {
            finished("idle", "");
        } else {
            endWanted = true; // still starting: ended once it is up
        }
    }

    private void finished(String state, String error) {
        if (!active) return;
        active = false;
        send(node, state(state, "", "", error));
        Log.i(Hud.TAG, "watch: the conversation is over");
    }

    // status: Jarvis' state and words (the core's status card, PhoneService) to the watch while
    // its conversation runs: each change of state, the words at most every TEXT_EVERY_MS.
    private String lastState = "", lastUser = "", lastJarvis = "";
    private long lastSent;
    private boolean pending;

    public void status(JSONObject card) {
        if (!active) return;
        String s = card.optString("state", "idle");
        name = card.optString("name", name);
        if (!"idle".equals(s) || audio.inConversation()) began = true;
        if (endWanted && audio.inConversation()) {
            endWanted = false;
            audio.end();
        }
        String user = card.optString("user", ""), jarvis = card.optString("jarvis", "");
        if (s.equals(lastState) && user.equals(lastUser) && jarvis.equals(lastJarvis)) return;
        boolean newState = !s.equals(lastState);
        lastState = s;
        lastUser = user;
        lastJarvis = jarvis;
        long now = SystemClock.uptimeMillis();
        if (newState || now - lastSent >= TEXT_EVERY_MS) {
            sendStatus();
        } else if (!pending) {
            pending = true;
            main.postDelayed(this::sendStatus, TEXT_EVERY_MS - (now - lastSent));
        }
    }

    private void sendStatus() {
        pending = false;
        if (!active) return;
        lastSent = SystemClock.uptimeMillis();
        send(node, state(lastState, lastUser, lastJarvis, ""));
    }

    private JSONObject state(String state, String user, String jarvis, String error) {
        JSONObject j = new JSONObject();
        try {
            j.put("state", state);
            j.put("route", route);
            j.put("name", name);
            j.put("user", user);
            j.put("jarvis", jarvis);
            if (!error.isEmpty()) j.put("error", error);
        } catch (JSONException ignored) {
        }
        return j;
    }

    private void send(String to, JSONObject state) {
        if (to == null) return;
        Wearable.getMessageClient(ctx).sendMessage(to, STATE, state.toString().getBytes(StandardCharsets.UTF_8))
                .addOnFailureListener(e -> Log.w(Hud.TAG, "watch: state not sent: " + e));
    }

    // watchNames: the connected watches' names: a watch may offer itself to the phone as a
    // Bluetooth headset for calls, which is not the user's headset.
    private List<String> watchNames() {
        List<String> names = new ArrayList<>();
        try {
            for (Node n : Tasks.await(Wearable.getNodeClient(ctx).getConnectedNodes(), 3, TimeUnit.SECONDS)) {
                names.add(n.getDisplayName());
            }
        } catch (Exception e) {
            Log.w(Hud.TAG, "watch: nodes: " + e);
        }
        return names;
    }
}
