package dev.jarvis.wear;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.SystemClock;

import androidx.wear.tiles.TileService;

import org.json.JSONObject;

import java.util.concurrent.CopyOnWriteArrayList;

// The assistant's state as the phone last told it (Phone.STATE), for the activity and the tile.
// Kept in the preferences too: the tile is drawn in a process that may have just started.
final class Assistant {
    static final String IDLE = "idle", STARTING = "starting", LISTENING = "listening", THINKING = "thinking",
            SPEAKING = "speaking", ERROR = "error";
    // a conversation the phone stopped reporting on (out of reach) counts as over after this
    private static final long STALE_MS = 3 * 60 * 1000;

    static volatile String state = IDLE, route = "", user = "", jarvis = "", error = "";
    private static volatile String name = "";
    private static volatile long at; // elapsedRealtime of the last change
    private static volatile boolean loaded;
    private static final CopyOnWriteArrayList<Runnable> listeners = new CopyOnWriteArrayList<>();

    private Assistant() {
    }

    private static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences("assistant", Context.MODE_PRIVATE);
    }

    private static void load(Context ctx) {
        if (loaded) return;
        SharedPreferences p = prefs(ctx);
        name = p.getString("name", "");
        // a state from before a reboot (elapsedRealtime went back) is stale
        long then = p.getLong("at", 0);
        if (then <= SystemClock.elapsedRealtime()) {
            state = p.getString("state", IDLE);
            route = p.getString("route", "");
            at = then;
        }
        loaded = true;
    }

    // update: a state message from the phone.
    static void update(Context ctx, JSONObject j) {
        load(ctx);
        String n = j.optString("name", "");
        if (!n.isEmpty()) name = n;
        route = j.optString("route", route);
        user = j.optString("user", "");
        jarvis = j.optString("jarvis", "");
        error = j.optString("error", "");
        set(ctx, j.optString("state", IDLE));
    }

    // set: the state as the watch itself knows it (starting, idle after "end", an error).
    static void set(Context ctx, String s) {
        load(ctx);
        boolean changed = !s.equals(state);
        state = s;
        at = SystemClock.elapsedRealtime();
        if (s.equals(STARTING) || s.equals(IDLE)) error = "";
        prefs(ctx).edit().putString("state", s).putString("route", route).putString("name", name).putLong("at", at).apply();
        for (Runnable r : listeners) r.run();
        if (changed) TileService.getUpdater(ctx.getApplicationContext()).requestUpdate(JarvisTile.class);
    }

    // fail: an error the watch found itself (no phone, no answer, no microphone).
    static void fail(Context ctx, String code) {
        error = code;
        set(ctx, ERROR);
    }

    static String state(Context ctx) {
        load(ctx);
        return active(ctx) || ERROR.equals(state) ? state : IDLE;
    }

    // active: a conversation runs (or is starting): a tap ends it.
    static boolean active(Context ctx) {
        load(ctx);
        String s = state;
        return !IDLE.equals(s) && !ERROR.equals(s) && SystemClock.elapsedRealtime() - at < STALE_MS;
    }

    // name: the assistant's name as the phone's core says it (prompts.Name()), else the default.
    static String name(Context ctx) {
        load(ctx);
        return name.isEmpty() ? ctx.getString(R.string.assistant_default) : name;
    }

    static void listen(Runnable r) {
        listeners.add(r);
    }

    static void unlisten(Runnable r) {
        listeners.remove(r);
    }
}
