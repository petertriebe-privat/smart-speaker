package dev.jarvis.wear;

import android.content.Context;
import android.util.Log;

import com.google.android.gms.wearable.Node;
import com.google.android.gms.wearable.Wearable;

// The phone app over the Wearable Data Layer. The protocol is the phone's (phone:
// watch/WatchLink.java, the same paths): the watch says start and end, the phone sends the
// conversation's state and, when it is heard on the watch, opens the audio channel.
final class Phone {
    static final String TAG = "JarvisWatch";
    static final String START = "/jarvis/start", END = "/jarvis/end", STATE = "/jarvis/state", AUDIO = "/jarvis/audio";

    private Phone() {
    }

    // send: a message without payload to the phone (the connected node nearby, else any);
    // failed runs when no phone is reached.
    static void send(Context ctx, String path, Runnable failed) {
        Context app = ctx.getApplicationContext();
        Wearable.getNodeClient(app).getConnectedNodes().addOnSuccessListener(nodes -> {
            Node pick = null;
            for (Node n : nodes) {
                if (pick == null || n.isNearby() && !pick.isNearby()) pick = n;
            }
            if (pick == null) {
                Log.w(TAG, path + ": no phone connected");
                if (failed != null) failed.run();
                return;
            }
            Wearable.getMessageClient(app).sendMessage(pick.getId(), path, new byte[0]).addOnFailureListener(e -> {
                Log.w(TAG, path + ": " + e);
                if (failed != null) failed.run();
            });
        }).addOnFailureListener(e -> {
            Log.w(TAG, path + ": " + e);
            if (failed != null) failed.run();
        });
    }
}
